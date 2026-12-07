package opsmonitor

import (
	"context"
	"database/sql"
	"errors"
	"math"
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
	m := Stability{AI: []AIHealth{{Task: "summary", Completed: 5, Failed: 1, FailureRatio: .2, TerminalFailed: 1}}, Pools: map[string]PoolHealth{"api": {InUse: 9, MaxOpen: 10}}, DiskFreeRatio: &free, CgroupBytes: &used, CgroupLimit: &limit}
	if a := stabilityAlerts(m); len(a) != 5 {
		t.Fatalf("boundary alerts %+v", a)
	}
	free = .11
	used = 89
	m.AI[0].Completed = 4
	m.AI[0].TerminalFailed = 0
	m.Pools["api"] = PoolHealth{InUse: 8, MaxOpen: 10}
	if a := stabilityAlerts(m); len(a) != 0 {
		t.Fatalf("below threshold %+v", a)
	}
	m.DiskFreeRatio = nil
	m.AIStatus = "unavailable"
	if a := stabilityAlerts(m); len(a) != 2 {
		t.Fatalf("missing metrics %+v", a)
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
