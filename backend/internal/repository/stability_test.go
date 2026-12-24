package repository

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestConfigurePoolEnforcesCapacityAndLifetimes(t *testing.T) {
	fixture, cleanup := testdb.New(t)
	defer cleanup()
	// Reuse the isolated schema's connection parameters without opening a new DB.
	db := fixture
	configurePool(db, config.PoolConfig{MaxOpenConns: 1, MaxIdleConns: 0, ConnMaxLifetime: time.Minute, ConnMaxIdleTime: time.Minute})
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := db.Conn(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("pool not bounded: %v", err)
	}
	_ = conn.Close()
	if db.Stats().MaxOpenConnections != 1 || db.Stats().Idle != 0 {
		t.Fatalf("pool stats: %+v", db.Stats())
	}
	configurePool(db, config.PoolConfig{MaxOpenConns: 1, MaxIdleConns: 1, ConnMaxLifetime: time.Millisecond, ConnMaxIdleTime: time.Minute})
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	if db.Stats().MaxLifetimeClosed == 0 {
		t.Fatal("lifetime not enforced")
	}
	configurePool(db, config.PoolConfig{MaxOpenConns: 1, MaxIdleConns: 1, ConnMaxLifetime: time.Minute, ConnMaxIdleTime: time.Millisecond})
	if err := db.Ping(); err != nil {
		t.Fatal(err)
	}
	// database/sql's idle reaper has a one-second minimum cadence.
	deadline := time.Now().Add(3 * time.Second)
	for db.Stats().MaxIdleTimeClosed == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if db.Stats().MaxIdleTimeClosed == 0 {
		t.Fatal("idle lifetime not enforced")
	}
}

func TestArticleListQueryTrimsHeavyFieldsAndBoundsLimit(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	seedStabilityArticles(t, db)
	repo := NewArticleRepository(db)
	for _, tc := range []struct{ limit, want int }{{1000, 100}, {0, 20}, {-1, 20}, {1, 1}, {100, 100}} {
		articles, err := repo.GetAll(tc.limit, -1, nil, false, false, 1, nil, false, SortPublished, SortDesc)
		if err != nil {
			t.Fatal(err)
		}
		if len(articles) != tc.want {
			t.Fatalf("limit %d: got %d", tc.limit, len(articles))
		}
		for _, a := range articles {
			if a.Content != "" || a.SummaryDetailed != "" || a.SummaryBrief != "brief" {
				t.Fatalf("unexpected projection: %+v", a)
			}
		}
	}
	a, err := repo.GetByID(1, 1)
	if err != nil || a.Content != "body" || a.SummaryDetailed != "detail" {
		t.Fatalf("detail changed: %+v %v", a, err)
	}
}

func seedStabilityArticles(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES (1,'stability','x'),(2,'other','x');
	INSERT INTO feeds(id,url,title,owner_id) VALUES (1,'https://stability.example/feed','test',1);
	INSERT INTO articles(id,feed_id,url,title,content,summary_brief,summary_detailed)
	SELECT n,1,'https://stability.example/'||n,'article','body','brief','detail' FROM generate_series(1,105) n`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestEventCleanupBoundaryBatchRLSAndMigration(t *testing.T) {
	db, schema, cleanup := testdb.NewWithSchema(t)
	defer cleanup()
	seedStabilityArticles(t, db)
	ddl, err := os.ReadFile("../../migrations/046_stability_indexes.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := db.Exec(string(ddl)); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	cutoff := now.Add(-ArticleEventRetention)
	_, err = db.Exec(`INSERT INTO article_events(user_id,article_id,event_type,occurred_at) VALUES
	(1,1,'click',$1::timestamp - INTERVAL '1 second'),(1,1,'click',$1::timestamp - INTERVAL '2 seconds'),
	(2,1,'click',$1::timestamp - INTERVAL '3 seconds'),(1,1,'click',$1),(1,1,'click',$2)`, cutoff, now)
	if err != nil {
		t.Fatal(err)
	}
	app, closeApp := testdb.NewAsApp(t, schema)
	defer closeApp()
	tx, err := app.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SELECT set_config('app.user_id','1',true)`); err != nil {
		t.Fatal(err)
	}
	r := &EventRepository{db: tx}
	for _, want := range []int64{1, 1, 0} {
		n, err := r.DeleteExpired(t.Context(), now, 1)
		if err != nil || n != want {
			t.Fatalf("cleanup got %d %v; want %d", n, err, want)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	n, err := NewEventRepository(db).DeleteExpired(t.Context(), now, 100)
	if err != nil || n != 1 {
		t.Fatalf("cross-user event not preserved for bypass: %d %v", n, err)
	}
	var remaining int
	if err := db.QueryRow(`SELECT count(*) FROM article_events`).Scan(&remaining); err != nil || remaining != 2 {
		t.Fatalf("boundary/recent lost: %d %v", remaining, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NewEventRepository(db).DeleteExpired(ctx, now, 100); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestEventCleanupRejectsUnsafeArguments(t *testing.T) {
	r := &EventRepository{}
	for _, batch := range []int{0, -1, 10001} {
		if _, err := r.DeleteExpired(t.Context(), time.Now(), batch); err == nil {
			t.Fatal("invalid batch accepted")
		}
	}
	if _, err := r.DeleteExpired(t.Context(), time.Time{}, 100); err == nil {
		t.Fatal("zero time accepted")
	}
}

func TestEventCleanupSkipsConcurrentTransactionLocks(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	seedStabilityArticles(t, db)
	now := time.Now().UTC()
	_, err := db.Exec(`INSERT INTO article_events(user_id,article_id,event_type,occurred_at)
	SELECT 1,1,'click',$1::timestamp - n*INTERVAL '1 second' FROM generate_series(1,4) n
	UNION ALL SELECT 1,1,'click',NOW()`, now.Add(-ArticleEventRetention))
	if err != nil {
		t.Fatal(err)
	}
	tx1, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx1.Rollback()
	if n, err := (&EventRepository{db: tx1}).DeleteExpired(t.Context(), now, 2); err != nil || n != 2 {
		t.Fatalf("first cleaner: %d %v", n, err)
	}
	// tx1 deliberately keeps its DELETE row locks until tx2 finishes.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	tx2, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx2.Rollback()
	if n, err := (&EventRepository{db: tx2}).DeleteExpired(ctx, now, 2); err != nil || n != 2 {
		t.Fatalf("second cleaner blocked or duplicated work: %d %v", n, err)
	}
	if n, err := (&EventRepository{db: tx2}).DeleteExpired(ctx, now, 2); err != nil || n != 0 {
		t.Fatalf("locked rows must remain skipped: %d %v", n, err)
	}
	if err := tx2.Commit(); err != nil {
		t.Fatal(err)
	}
	// Rolling back tx1 makes its two rows eligible for the next batch.
	if err := tx1.Rollback(); err != nil {
		t.Fatal(err)
	}
	if n, err := NewEventRepository(db).DeleteExpired(t.Context(), now, 10); err != nil || n != 2 {
		t.Fatalf("rolled-back rows were lost: %d %v", n, err)
	}
	var recent int
	if err := db.QueryRow(`SELECT count(*) FROM article_events WHERE occurred_at >= $1`, now.Add(-ArticleEventRetention)).Scan(&recent); err != nil || recent != 1 {
		t.Fatalf("recent event was affected: %d %v", recent, err)
	}
}
