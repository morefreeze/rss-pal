package opsmonitor

import (
	"context"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/taskbudget"
)

func TestLivePolicyResolverClearsExhaustedAlert(t *testing.T) {
	db, done := testdb.New(t)
	defer done()

	base := taskbudget.Policies{
		"ai_auto": {
			Daily:            100,
			GlobalDaily:      1000,
			Concurrent:       2,
			GlobalConcurrent: 4,
			Lease:            15 * time.Minute,
			PublicOverflow:   true,
		},
	}
	overrides := taskbudget.NewOverrideStore(db, base)
	svc := newTestService(db, DefaultConfig(), base).WithPolicyResolver(overrides.ObservedPolicies)

	if _, err := db.Exec(`INSERT INTO task_budget_daily(owner_id,bucket,day,used) VALUES(0,'ai_auto',(clock_timestamp() AT TIME ZONE 'UTC')::date,1000)`); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	snap1, err := svc.Snapshot(ctx, 1, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundExhausted := false
	for _, a := range snap1.Alerts {
		if a.Code == "quota_ai_auto" && a.Message == "ai_auto 今日 UTC 全局额度已耗尽" {
			foundExhausted = true
		}
	}
	if !foundExhausted {
		t.Fatalf("expected quota_ai_auto exhausted alert, got alerts=%+v", snap1.Alerts)
	}
	if len(snap1.QuotaExhaustions) != 1 || snap1.QuotaExhaustions[0].TaskType != "ai_auto" || snap1.QuotaExhaustions[0].Limit != 1000 {
		t.Fatalf("expected ai_auto exhaustion at 1000, got %+v", snap1.QuotaExhaustions)
	}

	// Raise ai_auto global_daily to 2000; alert and exhaustion must clear immediately on next Snapshot.
	if _, err := overrides.Save(ctx, 0, map[string]*taskbudget.BucketLimits{
		"ai_auto": {
			GlobalDaily:      2000,
			Daily:            100,
			GlobalConcurrent: 4,
			Concurrent:       2,
		},
	}); err != nil {
		t.Fatal(err)
	}

	snap2, err := svc.Snapshot(ctx, 1, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range snap2.Alerts {
		if a.Code == "quota_ai_auto" {
			t.Fatalf("expected quota_ai_auto alert to clear after raising limit, still got %+v", a)
		}
	}
	if len(snap2.QuotaExhaustions) != 0 {
		t.Fatalf("expected QuotaExhaustions to clear, got %+v", snap2.QuotaExhaustions)
	}
	var gotLimit int
	for _, tc := range snap2.Cost.ByTask {
		if tc.TaskType == "ai_auto" {
			gotLimit = tc.GlobalDailyLimit
		}
	}
	if gotLimit != 2000 {
		t.Fatalf("expected Cost.ByTask ai_auto GlobalDailyLimit=2000, got %d", gotLimit)
	}
}

func TestQuotaOverrideReadFailureDoesNotClearActiveAlert(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	base := taskbudget.Policies{"ai_auto": {Daily: 100, GlobalDaily: 1000, Concurrent: 2, GlobalConcurrent: 4}}
	overrides := taskbudget.NewOverrideStore(db, base)
	cfg := DefaultConfig()
	svc := newTestService(db, cfg, base).WithPolicyResolver(overrides.ObservedPolicies)
	ctx := t.Context()
	if _, err := db.Exec(`INSERT INTO task_budget_daily(owner_id,bucket,day,used) VALUES(0,'ai_auto',(clock_timestamp() AT TIME ZONE 'UTC')::date,90)`); err != nil {
		t.Fatal(err)
	}
	if _, err := overrides.Save(ctx, 0, map[string]*taskbudget.BucketLimits{"ai_auto": {Daily: 100, GlobalDaily: 100, Concurrent: 2, GlobalConcurrent: 4}}); err != nil {
		t.Fatal(err)
	}
	ch := &recordingChannel{}
	d := Dispatcher{Channels: map[string]AlertChannel{"test": ch}, Cooldown: time.Minute}
	now := time.Now()
	sample := func(want evaluationState) {
		t.Helper()
		snap, err := svc.Snapshot(ctx, 1, 0, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got := snap.evaluations["quota_ai_auto"].state; got != want {
			t.Fatalf("quota state=%v, want %v", got, want)
		}
		d.Dispatch(ctx, "api", snap.evaluations, now)
		now = now.Add(time.Minute)
	}
	sample(firing)
	if _, err := db.Exec(`ALTER TABLE task_budget_overrides RENAME TO test_unreadable_overrides`); err != nil {
		t.Fatal(err)
	}
	svc.WithPolicyResolver(taskbudget.NewOverrideStore(db, base).ObservedPolicies) // Uncached read really fails.
	sample(unknown)
	if len(ch.notices) != 2 || ch.notices[1].Alert.Code != "quota_metrics_unavailable" || ch.notices[1].Recovered {
		t.Fatalf("failed override lookup must only raise a telemetry alert: %+v", ch.notices)
	}
	if _, err := db.Exec(`ALTER TABLE test_unreadable_overrides RENAME TO task_budget_overrides; UPDATE task_budget_overrides SET overrides='{}'`); err != nil {
		t.Fatal(err)
	}
	sample(healthy)
	var quotaRecoveries int
	for _, notice := range ch.notices {
		if notice.Alert.Code == "quota_ai_auto" && notice.Recovered && notice.current.value == .09 {
			quotaRecoveries++
		}
	}
	if len(ch.notices) != 4 || quotaRecoveries != 1 {
		t.Fatalf("recovery ignored live override: %+v", ch.notices)
	}
}
