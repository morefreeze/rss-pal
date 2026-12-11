package taskbudget_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/taskbudget"
)

func TestOverrideStoreValidationAndAllBuckets(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()

	base, err := taskbudget.LoadPolicies()
	if err != nil {
		t.Fatal(err)
	}
	if len(taskbudget.EditableBuckets) != 11 {
		t.Fatalf("expected 11 editable buckets, got %d", len(taskbudget.EditableBuckets))
	}
	for _, meta := range taskbudget.EditableBuckets {
		if _, ok := base[meta.Bucket]; !ok {
			t.Fatalf("editable bucket %q missing from LoadPolicies()", meta.Bucket)
		}
	}

	store := taskbudget.NewOverrideStore(db, base)
	ctx := context.Background()

	cases := []struct {
		name      string
		overrides map[string]*taskbudget.BucketLimits
	}{
		{
			name: "unknown bucket",
			overrides: map[string]*taskbudget.BucketLimits{
				"not_a_bucket": {GlobalDaily: 100, Daily: 10, GlobalConcurrent: 4, Concurrent: 2},
			},
		},
		{
			name: "zero global_daily",
			overrides: map[string]*taskbudget.BucketLimits{
				"ai_auto": {GlobalDaily: 0, Daily: 10, GlobalConcurrent: 4, Concurrent: 2},
			},
		},
		{
			name: "exceeds max limit",
			overrides: map[string]*taskbudget.BucketLimits{
				"ai_auto": {GlobalDaily: 1000001, Daily: 10, GlobalConcurrent: 4, Concurrent: 2},
			},
		},
		{
			name: "daily greater than global_daily",
			overrides: map[string]*taskbudget.BucketLimits{
				"ai_auto": {GlobalDaily: 100, Daily: 101, GlobalConcurrent: 4, Concurrent: 2},
			},
		},
		{
			name: "concurrent greater than global_concurrent",
			overrides: map[string]*taskbudget.BucketLimits{
				"subscription_fetch": {GlobalDaily: 5000, Daily: 500, GlobalConcurrent: 3, Concurrent: 4},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := store.Save(ctx, 0, tc.overrides)
			var valErr *taskbudget.ValidationError
			if !errors.As(err, &valErr) {
				t.Fatalf("expected ValidationError, got %v", err)
			}
		})
	}
}

func TestOverrideStoreEffectiveMergeCacheAndConflict(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()

	base, err := taskbudget.LoadPolicies()
	if err != nil {
		t.Fatal(err)
	}
	store := taskbudget.NewOverrideStore(db, base)
	ctx := context.Background()

	// Warm cache with default values.
	p0, ok := store.EffectivePolicy(ctx, "subscription_fetch")
	if !ok || p0.GlobalDaily != base["subscription_fetch"].GlobalDaily {
		t.Fatalf("unexpected initial policy: %+v ok=%v", p0, ok)
	}

	// Save override for both an AI bucket and a system bucket with AdminDaily.
	rec, err := store.Save(ctx, 0, map[string]*taskbudget.BucketLimits{
		"ai_auto": {
			GlobalDaily:      2500,
			Daily:            200,
			GlobalConcurrent: 8,
			Concurrent:       3,
		},
		"subscription_fetch": {
			GlobalDaily:      8000,
			Daily:            600,
			GlobalConcurrent: 10,
			Concurrent:       4,
		},
		"ai_manual": nil,
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if rec.Revision != 1 {
		t.Fatalf("revision=%d, want 1", rec.Revision)
	}
	if _, exists := rec.Overrides["ai_manual"]; exists {
		t.Fatalf("nil entry was not stripped from overrides: %+v", rec.Overrides)
	}

	// Cache was invalidated immediately on Save: EffectivePolicy sees new values right away.
	pSub, ok := store.EffectivePolicy(ctx, "subscription_fetch")
	if !ok {
		t.Fatal("subscription_fetch not found")
	}
	if pSub.GlobalDaily != 8000 || pSub.Daily != 600 || pSub.GlobalConcurrent != 10 || pSub.Concurrent != 4 {
		t.Fatalf("override not applied: %+v", pSub)
	}
	// Lease, PublicOverflow, and AdminDaily must be preserved from base.
	if pSub.Lease != base["subscription_fetch"].Lease ||
		pSub.PublicOverflow != base["subscription_fetch"].PublicOverflow ||
		pSub.AdminDaily != base["subscription_fetch"].AdminDaily {
		t.Fatalf("non-overridden fields changed: got %+v want base %+v", pSub, base["subscription_fetch"])
	}

	// Stale revision must fail with ErrRevisionConflict.
	if _, err := store.Save(ctx, 0, map[string]*taskbudget.BucketLimits{}); !errors.Is(err, taskbudget.ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict, got %v", err)
	}

	// Clearing overrides via nil reverts to base defaults.
	rec2, err := store.Save(ctx, 1, map[string]*taskbudget.BucketLimits{
		"ai_auto":            nil,
		"subscription_fetch": nil,
	})
	if err != nil {
		t.Fatalf("clear save: %v", err)
	}
	if rec2.Revision != 2 || len(rec2.Overrides) != 0 {
		t.Fatalf("unexpected cleared record: %+v", rec2)
	}
	pAuto, _ := store.EffectivePolicy(ctx, "ai_auto")
	if pAuto.GlobalDaily != base["ai_auto"].GlobalDaily {
		t.Fatalf("ai_auto not reverted: got %d want %d", pAuto.GlobalDaily, base["ai_auto"].GlobalDaily)
	}
}

func TestOverrideStoreFallbackOnDBError(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()

	base := taskbudget.Policies{
		"ai_auto": {Daily: 100, GlobalDaily: 1000, Concurrent: 2, GlobalConcurrent: 4, Lease: 15 * time.Minute, PublicOverflow: true},
	}
	store := taskbudget.NewOverrideStore(db, base)
	if _, err := db.Exec(`DROP TABLE task_budget_overrides`); err != nil {
		t.Fatal(err)
	}
	eff := store.EffectivePolicies(context.Background())
	if eff["ai_auto"].GlobalDaily != 1000 {
		t.Fatalf("expected base fallback 1000, got %+v", eff["ai_auto"])
	}
}

func TestStoreAcquireUsesLivePolicyResolver(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()

	base := taskbudget.Policies{
		"ai_auto": {Daily: 1, GlobalDaily: 1, Concurrent: 1, GlobalConcurrent: 1, Lease: time.Minute, PublicOverflow: true},
	}
	overrides := taskbudget.NewOverrideStore(db, base)
	store := taskbudget.New(db)
	store.SetPolicyResolver(overrides.EffectivePolicy)
	ctx := context.Background()

	// First acquire consumes the 1/1 daily global limit.
	rel, err := store.Acquire(ctx, 0, "ai_auto", 1, base["ai_auto"])
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	rel()

	// Second acquire is blocked by GlobalDaily=1.
	if _, err := store.Acquire(ctx, 0, "ai_auto", 1, base["ai_auto"]); !errors.Is(err, taskbudget.ErrExceeded) {
		t.Fatalf("expected ErrExceeded, got %v", err)
	}

	// Admin raises GlobalDaily to 2 in DB; Store immediately unblocks using the live resolver.
	if _, err := overrides.Save(ctx, 0, map[string]*taskbudget.BucketLimits{
		"ai_auto": {GlobalDaily: 2, Daily: 2, GlobalConcurrent: 2, Concurrent: 1},
	}); err != nil {
		t.Fatalf("save override: %v", err)
	}

	rel2, err := store.Acquire(ctx, 0, "ai_auto", 1, base["ai_auto"])
	if err != nil {
		t.Fatalf("expected acquire to succeed after live override, got %v", err)
	}
	rel2()
}

func TestTaskBudgetOverridesRLSEnforced(t *testing.T) {
	db, schema, done := testdb.NewWithSchema(t)
	defer done()
	app, closeApp := testdb.NewAsApp(t, schema)
	defer closeApp()

	var n int
	if err := app.QueryRow(`SELECT count(*) FROM task_budget_overrides`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("app role without bypass should see 0 rows: n=%d err=%v", n, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM task_budget_overrides`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("admin role should see 1 row: n=%d err=%v", n, err)
	}
}
