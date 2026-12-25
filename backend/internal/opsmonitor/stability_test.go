package opsmonitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestResourceCollection(t *testing.T) {
	db, err := sql.Open("postgres", "postgres://unused")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(12)
	m := collectResources("test", t.TempDir(), map[string]*sql.DB{"test": db})
	if m.Pools["test"].MaxOpen != 12 || m.DiskFreeRatio == nil || *m.DiskFreeRatio <= 0 || *m.DiskFreeRatio > 1 || m.HeapAlloc == 0 || m.RuntimeSys == 0 {
		t.Fatalf("metrics %+v", m)
	}
	if collectResources("test", "/nonexistent-ops-data-dir", nil).DiskFreeRatio != nil {
		t.Fatal("invalid path reported as available")
	}
}

func TestAIHealthQueryFailureOnlyFreezesAffectedTask(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	s := NewService(db, DefaultConfig(), nil)
	if _, err := db.Exec(`ALTER TABLE article_summary_jobs RENAME TO test_unreadable_summary_jobs`); err != nil {
		t.Fatal(err)
	}
	m := s.stability(t.Context())
	e := stabilityEvaluations(m)
	if m.AIStatus != "partial" || e["ai_failure_summary"].state != unknown || e["ai_terminal_summary"].state != unknown || e["ai_failure_classification"].state != healthy || e["ai_metrics_unavailable"].state != firing {
		t.Fatalf("wrong evaluation of partial AI telemetry: %+v %+v", m, e)
	}
}

func TestAIHealthQueryPlansAvoidHistoricalSuccesses(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	// The real migration must also be replayable on an existing installation.
	if err := testdb.ExecuteMigrationFile(db, "083_ops_alert_indexes.sql"); err != nil {
		t.Fatal(err)
	}
	_, err := db.Exec(`INSERT INTO feeds(url,title) VALUES('https://ops-plan.test','test');
INSERT INTO articles(feed_id,title,url,classification_attempts,classification_attempted_at,category)
SELECT (SELECT id FROM feeds WHERE url='https://ops-plan.test'),'test','https://ops-plan.test/'||i,
CASE WHEN i > 20006 THEN 3 ELSE 1 END,
CASE WHEN i BETWEEN 20001 AND 20006 THEN now()-interval '10 minutes' ELSE now()-interval '30 days' END,
CASE WHEN i > 20004 THEN NULL ELSE 'tech' END FROM generate_series(1,20008) i;
INSERT INTO article_summary_jobs(article_id,state,lease_token,attempts,updated_at)
SELECT id,CASE WHEN category IS NULL THEN 'failed' ELSE 'done' END,'test',
CASE WHEN category IS NULL THEN classification_attempts ELSE 0 END,classification_attempted_at
FROM articles WHERE url LIKE 'https://ops-plan.test/%';
ANALYZE articles; ANALYZE article_summary_jobs;`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	m, err := collectAI(context.Background(), db, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range m {
		if a.Completed != 6 || a.Failed != 2 || a.TerminalFailed != 2 {
			t.Fatalf("changed aggregation: %+v", a)
		}
	}
	for _, queries := range aiHealthQueries {
		for _, q := range []struct {
			name, sql string
			args      []any
		}{
			{queries.task + " recent", queries.recent, []any{now.Add(-time.Hour), now}},
			{queries.task + " terminal", queries.terminal, []any{now}},
		} {
			var raw []byte
			if err := db.QueryRow("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+q.sql, q.args...).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var plans []struct {
				Plan queryPlan `json:"Plan"`
			}
			if err := json.Unmarshal(raw, &plans); err != nil {
				t.Fatal(err)
			}
			indexes := []string{}
			var inspect func(queryPlan)
			inspect = func(p queryPlan) {
				if p.Relation == "articles" || p.Relation == "article_summary_jobs" {
					if p.Node == "Seq Scan" || p.Rows+p.Removed > 10 {
						t.Errorf("%s scanned historical successes: %s", q.name, raw)
					}
				}
				if p.Index != "" {
					indexes = append(indexes, p.Index)
				}
				for _, child := range p.Plans {
					inspect(child)
				}
			}
			inspect(plans[0].Plan)
			if len(indexes) == 0 || !strings.Contains(strings.Join(indexes, ","), "idx_ops_") {
				t.Errorf("%s did not use monitor indexes: %s", q.name, raw)
			}
			t.Logf("%s: indexes=%v, rows=%v, shared blocks=%v", q.name, indexes, plans[0].Plan.Rows, plans[0].Plan.SharedBlocks)
		}
	}
}

type queryPlan struct {
	Node         string      `json:"Node Type"`
	Relation     string      `json:"Relation Name"`
	Index        string      `json:"Index Name"`
	Rows         float64     `json:"Actual Rows"`
	Removed      float64     `json:"Rows Removed by Filter"`
	SharedBlocks float64     `json:"Shared Hit Blocks"`
	Plans        []queryPlan `json:"Plans"`
}

func TestDBPoolWaitStatistics(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := db.Conn(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expected pool wait", err)
	}
	m := collectResources("api", t.TempDir(), map[string]*sql.DB{"api": db})
	p := m.Pools["api"]
	if p.Open != 1 || p.InUse != 1 || p.Idle != 0 || p.WaitCount < 1 || p.WaitDurationSeconds <= 0 {
		t.Fatalf("pool stats %+v", p)
	}
	conn.Close()
	if p := collectResources("api", t.TempDir(), map[string]*sql.DB{"api": db}).Pools["api"]; p.Idle != 1 || p.InUse != 0 {
		t.Fatalf("released pool %+v", p)
	}
}

func TestCgroupVersionsAndUnlimited(t *testing.T) {
	for _, tc := range []struct {
		files map[string]string
		known bool
	}{
		{map[string]string{"/sys/fs/cgroup/memory.current": "90\n", "/sys/fs/cgroup/memory.max": "100\n"}, true},
		{map[string]string{"/sys/fs/cgroup/memory/memory.usage_in_bytes": "90", "/sys/fs/cgroup/memory/memory.limit_in_bytes": "100"}, true},
		{map[string]string{"/sys/fs/cgroup/memory.current": "90", "/sys/fs/cgroup/memory.max": "max"}, false},
		{map[string]string{}, false},
	} {
		used, limit := readCgroup(func(p string) ([]byte, error) {
			v, ok := tc.files[p]
			if !ok {
				return nil, errors.New("absent")
			}
			return []byte(v), nil
		})
		if (used != nil) != tc.known || (limit != nil) != tc.known {
			t.Fatal("availability", used, limit)
		}
		if tc.known && (*used != 90 || *limit != 100) {
			t.Fatal("values", *used, *limit)
		}
	}
}

func TestStabilityThresholds(t *testing.T) {
	free := .1
	used, limit := uint64(90), uint64(100)
	m := Stability{AIStatus: "available", AI: []AIHealth{{Task: "summary", Completed: 5, Failed: 1, FailureRatio: .2, TerminalFailed: 3}}, Pools: map[string]PoolHealth{"api": {InUse: 9, MaxOpen: 10}}, DiskFreeRatio: &free, CgroupBytes: &used, CgroupLimit: &limit}
	a := stabilityEvaluations(m).firingAlerts()
	if len(a) != 5 {
		t.Fatalf("boundary alerts %+v", a)
	}
	byCode := map[string]Alert{}
	for _, alert := range a {
		byCode[alert.Code] = alert
	}
	if got := byCode["ai_terminal_summary"].Message; !strings.Contains(got, "3 个重试耗尽任务") {
		t.Fatalf("ai_terminal message missing exhausted count: %q", got)
	}
	if byCode["ai_terminal_summary"].Value != 3 {
		t.Fatalf("ai_terminal value = %v, want 3", byCode["ai_terminal_summary"].Value)
	}
	if got := byCode["ai_failure_summary"].Message; !strings.Contains(got, "失败 1 / 完成 5，重试耗尽 3 个") {
		t.Fatalf("ai_failure message missing counts: %q", got)
	}
	free = .11
	used = 89
	m.AI[0].Completed = 4
	m.AI[0].TerminalFailed = 0
	m.Pools["api"] = PoolHealth{InUse: 8, MaxOpen: 10}
	if a := stabilityEvaluations(m).firingAlerts(); len(a) != 0 {
		t.Fatalf("below threshold %+v", a)
	}
	m.DiskFreeRatio = nil
	m.AIStatus = "unavailable"
	if a := stabilityEvaluations(m).firingAlerts(); len(a) != 2 {
		t.Fatalf("missing metrics %+v", a)
	}
}

func TestUnknownResourcesDoNotRecoverAPIOrWorkerIncidents(t *testing.T) {
	for _, process := range []string{"api", "worker"} {
		t.Run(process, func(t *testing.T) {
			ch := &recordingChannel{}
			d := Dispatcher{Channels: map[string]AlertChannel{"test": ch}, Cooldown: time.Hour}
			free, used, limit := .05, uint64(95), uint64(100)
			m := Stability{Process: process, DiskFreeRatio: &free, CgroupBytes: &used, CgroupLimit: &limit}
			now := time.Now()
			d.Dispatch(context.Background(), process, stabilityEvaluations(m), now)
			if len(ch.notices) != 2 {
				t.Fatal("missing initial incidents")
			}
			// Missing files and unlimited/unknown limits are both unknown; neither
			// is evidence that a previous high usage incident recovered.
			m.DiskFreeRatio = nil
			m.CgroupBytes = nil
			m.CgroupLimit = nil
			d.Dispatch(context.Background(), process, stabilityEvaluations(m), now.Add(time.Minute))
			for _, n := range ch.notices {
				if n.Recovered {
					t.Fatalf("false recovery on unavailable sample: %+v", n)
				}
			}
			// Unknown observations persist across more than one sample.
			d.Dispatch(context.Background(), process, stabilityEvaluations(m), now.Add(2*time.Minute))
			for _, n := range ch.notices {
				if n.Recovered {
					t.Fatal("false recovery on repeated unavailable sample")
				}
			}
			free = .5
			used = 20
			m.DiskFreeRatio = &free
			m.CgroupBytes = &used
			m.CgroupLimit = &limit
			d.Dispatch(context.Background(), process, stabilityEvaluations(m), now.Add(3*time.Minute))
			recovered := map[string]int{}
			for _, n := range ch.notices {
				if n.Recovered {
					recovered[n.Alert.Code]++
				}
			}
			if recovered["disk_free"] != 1 || recovered["memory_usage"] != 1 || recovered["disk_unavailable"] != 1 {
				t.Fatalf("healthy sample recoveries: %v", recovered)
			}
		})
	}
}

func TestAIHealthLatestOutcomesAndTerminalBacklog(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	_, err := db.Exec(`INSERT INTO feeds(url,title) VALUES('https://ops-ai.test','test');
INSERT INTO articles(feed_id,title,url,classification_attempts,classification_attempted_at,category)
SELECT (SELECT id FROM feeds LIMIT 1),'test','https://ops-ai.test/'||i,
CASE WHEN i IN (2,4) THEN 3 ELSE 1 END,
CASE WHEN i=4 THEN now()-interval '2 hours' WHEN i=5 THEN now() ELSE now()-interval '10 minutes' END,
CASE WHEN i=1 THEN 'tech' ELSE NULL END FROM generate_series(1,5) i;
INSERT INTO article_summary_jobs(article_id,state,lease_token,attempts,updated_at,lease_expires_at)
SELECT id,CASE WHEN url LIKE '%/1' THEN 'done' WHEN url LIKE '%/5' THEN 'running' ELSE 'failed' END,'test',classification_attempts,classification_attempted_at,now()+interval '10 minutes' FROM articles;`)
	if err != nil {
		t.Fatal(err)
	}
	// Successful summary resets its retry budget; initial admission denial has
	// no provider attempt and must not inflate the failure ratio.
	_, err = db.Exec(`UPDATE article_summary_jobs SET attempts=0 WHERE state='done';
INSERT INTO articles(feed_id,title,url) SELECT id,'denied','https://ops-ai.test/denied' FROM feeds LIMIT 1;
INSERT INTO article_summary_jobs(article_id,state,lease_token,attempts,updated_at)
SELECT id,'failed','denied',0,now() FROM articles WHERE url='https://ops-ai.test/denied'`)
	if err != nil {
		t.Fatal(err)
	}
	metrics, err := collectAI(context.Background(), db, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range metrics {
		if m.Completed != 3 || m.Failed != 2 || m.TerminalFailed != 2 || math.Abs(m.FailureRatio-2.0/3) > 1e-6 {
			t.Fatalf("window, running exclusion or old terminal count %+v", m)
		}
	}
	_, err = db.Exec(`UPDATE article_summary_jobs SET state='done'; UPDATE articles SET category='tech'`)
	if err != nil {
		t.Fatal(err)
	}
	metrics, err = collectAI(context.Background(), db, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range metrics {
		if m.Failed != 0 || m.TerminalFailed != 0 {
			t.Fatal("recovered", m)
		}
	}
}
