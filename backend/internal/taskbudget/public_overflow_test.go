package taskbudget_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/taskbudget"
)

func TestPublicOverflowSharesPlatformCaps(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	p := taskbudget.Policy{Daily: 2, GlobalDaily: 4, Concurrent: 1, GlobalConcurrent: 2, Lease: time.Minute, PublicOverflow: true}
	a, b := taskbudget.New(db), taskbudget.New(db)
	var personal, public atomic.Int32
	for _, store := range []*taskbudget.Store{a, b} {
		store.SetAdmissionObserver(func(_ string, outcome string) {
			switch outcome {
			case "public":
				public.Add(1)
			case "personal":
				personal.Add(1)
			}
		})
	}
	const bucket = "background_fetch"
	first, err := a.Acquire(t.Context(), 7, bucket, 1, p)
	if err != nil {
		t.Fatal(err)
	}
	defer first()
	var wg sync.WaitGroup
	releases := make(chan func(), 8)
	for range 8 {
		wg.Go(func() {
			release, err := b.Acquire(t.Context(), 7, bucket, 1, p)
			var limit *taskbudget.LimitError
			if err == nil {
				releases <- release
			} else if !errors.As(err, &limit) || limit.Reason != "global_concurrency" {
				t.Errorf("unexpected admission result: %v", err)
			}
		})
	}
	wg.Wait()
	close(releases)
	for release := range releases {
		release()
	}
	first()
	if personal.Load() != 1 || public.Load() != 1 {
		t.Fatalf("concurrency outcomes personal=%d public=%d", personal.Load(), public.Load())
	}

	for range 2 {
		release, err := a.Acquire(t.Context(), 7, bucket, 1, p)
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
	_, err = a.Acquire(t.Context(), 8, bucket, 1, p)
	var limit *taskbudget.LimitError
	if !errors.As(err, &limit) || limit.Reason != "global_daily" {
		t.Fatalf("want platform daily rejection, got %v", err)
	}
	var owner, platform int
	if err := db.QueryRow(`SELECT sum(used) FILTER(WHERE owner_id=7),sum(used) FILTER(WHERE owner_id=0)
		FROM task_budget_daily WHERE bucket=$1`, bucket).Scan(&owner, &platform); err != nil {
		t.Fatal(err)
	}
	if owner != 2 || platform != 4 || personal.Load() != 2 || public.Load() != 2 {
		t.Fatalf("owner=%d platform=%d personal=%d public=%d", owner, platform, personal.Load(), public.Load())
	}
	release, err := b.Acquire(t.Context(), 7, "subscription_fetch", 1, p)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestPublicOverflowMaxRatioProtectsGlobalReserve(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	store := taskbudget.New(db)
	p := taskbudget.Policy{
		Daily:                  2,
		GlobalDaily:            10,
		Concurrent:             2,
		GlobalConcurrent:       4,
		Lease:                  time.Minute,
		PublicOverflow:         true,
		PublicOverflowMaxRatio: 0.7,
	}
	// User 1 uses 2 personal + 5 overflow = 7 (reaches 70% cap).
	for i := 0; i < 7; i++ {
		rel, err := store.Acquire(t.Context(), 1, "ai_auto", 1, p)
		if err != nil {
			t.Fatalf("user 1 call %d: %v", i+1, err)
		}
		rel()
	}
	// 8th call for user 1 would cross 70% (8/10) via overflow -> denied as user_daily.
	if _, err := store.Acquire(t.Context(), 1, "ai_auto", 1, p); err == nil {
		t.Fatal("user 1 overflow crossed 70% cap")
	} else {
		var limit *taskbudget.LimitError
		if !errors.As(err, &limit) || limit.Reason != "user_daily" {
			t.Fatalf("want user_daily denial, got %v", err)
		}
	}
	// User 2 still has personal quota and can use the reserved 30% (calls 8 & 9).
	for i := 0; i < 2; i++ {
		rel, err := store.Acquire(t.Context(), 2, "ai_auto", 1, p)
		if err != nil {
			t.Fatalf("user 2 personal call %d rejected: %v", i+1, err)
		}
		rel()
	}
}

func TestLoadPoliciesBriefingAndAIAutoDefaults(t *testing.T) {
	policies, err := taskbudget.LoadPolicies()
	if err != nil {
		t.Fatal(err)
	}
	if policies["ai_auto"].AdminDaily != 500 || policies["ai_auto"].PublicOverflowMaxRatio != 0.7 {
		t.Fatalf("unexpected ai_auto defaults: %+v", policies["ai_auto"])
	}
	if policies["ai_briefing"].Daily != 10 || policies["ai_briefing"].GlobalDaily != 200 {
		t.Fatalf("unexpected ai_briefing defaults: %+v", policies["ai_briefing"])
	}
}
