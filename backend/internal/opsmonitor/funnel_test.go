package opsmonitor

import (
	"os"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestFunnelMigrationRLSAndAggregation(t *testing.T) {
	db, schema, cleanup := testdb.NewWithSchema(t)
	defer cleanup()
	var since time.Time
	if err := db.QueryRow(`SELECT started_at FROM funnel_collection`).Scan(&since); err != nil {
		t.Fatal(err)
	}
	sql, err := os.ReadFile("../../migrations/081_funnel_events.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(sql)); err != nil {
		t.Fatal(err)
	}
	var after time.Time
	if err := db.QueryRow(`SELECT started_at FROM funnel_collection`).Scan(&after); err != nil || !since.Equal(after) {
		t.Fatalf("migration reset timestamp: %v", err)
	}
	for _, table := range []string{"funnel_events", "funnel_collection"} {
		var enabled, forced bool
		if err := db.QueryRow(`SELECT relrowsecurity,relforcerowsecurity FROM pg_class WHERE oid=$1::regclass`, table).Scan(&enabled, &forced); err != nil || !enabled || !forced {
			t.Fatalf("RLS %s: %v", table, err)
		}
	}
	now := time.Now().UTC()
	if _, err := db.Exec(`INSERT INTO funnel_events(event_id,visitor_id,at,step,entry) VALUES
		(gen_random_uuid(),'12345678-1234-4234-a234-123456789010',$1,'public_view','share'),
		(gen_random_uuid(),'12345678-1234-4234-a234-123456789010',$1,'public_view','share'),
		(gen_random_uuid(),'12345678-1234-4234-a234-123456789010',$1,'public_view','landing'),
		(gen_random_uuid(),'12345678-1234-4234-a234-123456789011',$1,'cta_click','landing'),
		(gen_random_uuid(),'12345678-1234-4234-a234-123456789012',$2,'public_view','direct')`, now.Add(-time.Minute), now); err != nil {
		t.Fatal(err)
	}
	r, err := funnelSnapshot(t.Context(), db, now.Add(-time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Steps[0].Events != 3 || r.Steps[0].Visitors != 1 || r.ByEntry[0].Steps[0].Visitors != 1 || r.ByEntry[1].Steps[0].Visitors != 1 || r.ByEntry[2].Steps[0].Visitors != 0 {
		t.Fatalf("window/dedup: %+v", r)
	}
	app, closeApp := testdb.NewAsApp(t, schema)
	defer closeApp()
	for _, table := range []string{"funnel_events", "funnel_collection"} {
		var n int
		if err := app.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Fatalf("RLS leak %s: %d %v", table, n, err)
		}
	}
	if _, err := app.Exec(`INSERT INTO funnel_events(event_id,visitor_id,step,entry) VALUES(gen_random_uuid(),gen_random_uuid(),'public_view','share')`); err == nil {
		t.Fatal("RLS allowed insert")
	}
	if _, err := db.Exec(`INSERT INTO funnel_events(event_id,visitor_id,at,step,entry) VALUES(gen_random_uuid(),gen_random_uuid(),now()-interval '31 days','public_view','other')`); err != nil {
		t.Fatal(err)
	}
	(&Recorder{db: db}).cleanup()
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM funnel_events`).Scan(&count); err != nil || count != 5 {
		t.Fatalf("retention count=%d err=%v", count, err)
	}
}

func TestFunnelBeforeMigrationKeepsMonitoringAvailable(t *testing.T) {
	db, cleanup := testdb.NewThroughMigration(t, "080_explore_article_extraction_version.sql")
	defer cleanup()
	r, err := NewService(db, DefaultConfig(), nil).Snapshot(t.Context(), 3, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if r.Funnel != nil || r.Traffic == nil {
		t.Fatalf("pre-migration snapshot: %+v", r)
	}
}
