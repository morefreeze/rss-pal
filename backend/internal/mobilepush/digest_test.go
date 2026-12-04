package mobilepush

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestDigestWaitsForWindowAndUsesAccountUnreadCount(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	ctx := t.Context()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users(id,username,password_hash) VALUES (700,'push-owner','x'), (701,'push-other','x')`)
	exec(`INSERT INTO feeds(id,owner_id,url) VALUES
		(700,700,'https://example.org/own'), (701,701,'https://example.org/other')`)
	exec(`INSERT INTO articles(id,feed_id,title,url) VALUES (710,700,'existing','https://example.org/710')`)
	sub := webpush.Subscription{Endpoint: "https://web.push.apple.com/test-digest"}
	if err := Enroll(ctx, db, 700, sub, Preferences{Frequency: "every_3h"}); err != nil {
		t.Fatal(err)
	}
	slot := enrolledSlot(t, db, sub.Endpoint)
	now := slot.Add(-time.Minute)
	if err := Enroll(ctx, db, 701, sub, DefaultPreferences()); !errors.Is(err, ErrEndpointOwned) {
		t.Fatalf("another account registered the device: %v", err)
	}
	exec(`INSERT INTO articles(id,feed_id,title,url) VALUES
		(711,700,'new','https://example.org/711'),
		(712,700,'read','https://example.org/712'),
		(713,700,'hidden','https://example.org/713'),
		(714,701,'other','https://example.org/714'),
		(716,700,'earlier fetch','https://example.org/716')`)
	exec(`UPDATE articles SET fetched_at = fetched_at - INTERVAL '1 minute' WHERE id = 716`)
	exec(`INSERT INTO reading_progress(user_id,article_id,is_completed) VALUES (700,712,true)`)
	exec(`INSERT INTO hidden_articles(user_id,article_id) VALUES (700,713)`)
	late, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer late.Rollback()
	if _, err := late.ExecContext(ctx, `INSERT INTO articles(id,feed_id,title,url) VALUES (715,700,'late','https://example.org/715')`); err != nil {
		t.Fatal(err)
	}

	deliveries := 0
	var send deliverDigest
	send = func(_ context.Context, actual webpush.Subscription, recent, total int, title string, articleID int) (int, error) {
		deliveries++
		want, err := repository.NewArticleRepository(db).GetUnreadCount(700)
		if err != nil {
			t.Fatal(err)
		}
		expectedRecent, expectedTitle := 2, "new"
		if deliveries == 2 {
			expectedRecent, expectedTitle = 1, "late"
		}
		if actual.Endpoint != sub.Endpoint || recent != expectedRecent || total != deliveries+2 || total != want || title != expectedTitle || (deliveries == 1 && articleID != 711) || (deliveries == 2 && articleID != 715) {
			t.Fatalf("delivery has recent=%d total=%d title=%q, want %d recent, %d total and %q", recent, total, title, expectedRecent, want, expectedTitle)
		}
		if handled, err := processNext(ctx, db, send, now); err != nil || handled {
			t.Fatalf("locked device processed again: handled=%v err=%v", handled, err)
		}
		return http.StatusCreated, nil
	}
	check := func(want bool) {
		t.Helper()
		if handled, err := processNext(ctx, db, send, now); err != nil || handled != want {
			t.Fatalf("processed=%v err=%v want processed=%v", handled, err, want)
		}
	}

	check(false)
	now = slot
	check(true)
	check(false)
	if err := late.Commit(); err != nil {
		t.Fatal(err)
	}
	now = slot.Add(3 * time.Hour)
	check(true)
	now = slot.Add(6 * time.Hour)
	check(true)
	if deliveries != 2 {
		t.Fatalf("sent %d digests; the late commit should send and the empty window should stay quiet", deliveries)
	}
	if err := Remove(ctx, db, 701, sub.Endpoint); err != nil {
		t.Fatal(err)
	}
	if active, err := Enrolled(ctx, db, 700, sub.Endpoint); err != nil || !active {
		t.Fatalf("another account removed the device: active=%v err=%v", active, err)
	}
	if err := Remove(ctx, db, 700, sub.Endpoint); err != nil {
		t.Fatal(err)
	}
	if active, err := Enrolled(ctx, db, 700, sub.Endpoint); err != nil || active {
		t.Fatalf("device still active after opt-out: active=%v err=%v", active, err)
	}
}

func TestDigestDoesNotRetryWithinWindowAfterFailure(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	ctx := t.Context()
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES (700,'push-owner','x');
		INSERT INTO feeds(id,owner_id,url) VALUES (700,700,'https://example.org/own')`); err != nil {
		t.Fatal(err)
	}
	const endpoint = "https://web.push.apple.com/retry"
	if err := Enroll(ctx, db, 700, webpush.Subscription{Endpoint: endpoint}, Preferences{Frequency: "every_3h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO articles(id,feed_id,title,url) VALUES (710,700,'new','https://example.org/710')`); err != nil {
		t.Fatal(err)
	}
	calls := 0
	send := func(_ context.Context, _ webpush.Subscription, _, _ int, _ string, _ int) (int, error) {
		calls++
		return 0, errors.New("provider outcome unknown")
	}
	window := enrolledSlot(t, db, endpoint)
	for _, at := range []time.Time{window, window.Add(time.Minute), window.Add(15 * time.Minute)} {
		if _, err := processNext(ctx, db, send, at); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatalf("sent %d times in one window", calls)
	}
	if _, err := processNext(ctx, db, send, window.Add(3*time.Hour+30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("backfilled a missed window outside its delivery period: %d sends", calls)
	}
	if _, err := processNext(ctx, db, send, window.Add(6*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("pending articles were not retried in the next available window: %d sends", calls)
	}
}

func enrolledSlot(t *testing.T, db *sql.DB, endpoint string) time.Time {
	t.Helper()
	var due time.Time
	if err := db.QueryRowContext(t.Context(), `SELECT due_at FROM mobile_push_subscriptions WHERE endpoint = $1`, endpoint).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if !eligibleWindow(due, Preferences{Frequency: "every_3h"}) {
		t.Fatalf("device scheduled outside a Beijing boundary: %s", due)
	}
	return due
}

func TestDigestQuietLegacyWindowPreservesPendingArticles(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	ctx := t.Context()
	if _, err := db.Exec("INSERT INTO users(id,username,password_hash) VALUES (700,'quiet-owner','x'); INSERT INTO feeds(id,owner_id,url) VALUES (700,700,'https://example.org/quiet')"); err != nil {
		t.Fatal(err)
	}
	sub := webpush.Subscription{Endpoint: "https://web.push.apple.com/quiet"}
	if err := Enroll(ctx, db, 700, sub, DefaultPreferences()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO articles(id,feed_id,title,url) VALUES (710,700,'new','https://example.org/710')"); err != nil {
		t.Fatal(err)
	}
	midnight := time.Date(2026, 12, 1, 0, 0, 0, 0, beijingTime)
	if _, err := db.Exec("UPDATE mobile_push_subscriptions SET due_at=$1", midnight); err != nil {
		t.Fatal(err)
	}
	calls := 0
	send := func(_ context.Context, _ webpush.Subscription, recent, total int, title string, articleID int) (int, error) {
		calls++
		if recent != 1 || total != 1 || articleID != 710 {
			t.Fatalf("lost pending article: %d %d %d", recent, total, articleID)
		}
		return http.StatusCreated, nil
	}
	if handled, err := processNext(ctx, db, send, midnight); err != nil || !handled || calls != 0 {
		t.Fatalf("quiet delivery: %v %v %d", handled, err, calls)
	}
	morning := midnight.Add(9 * time.Hour)
	var due time.Time
	if err := db.QueryRow("SELECT due_at FROM mobile_push_subscriptions").Scan(&due); err != nil || !due.Equal(morning) {
		t.Fatalf("next morning: %v %v", due, err)
	}
	if handled, err := processNext(ctx, db, send, morning); err != nil || !handled || calls != 1 {
		t.Fatalf("morning delivery: %v %v %d", handled, err, calls)
	}
	evening := midnight.Add(20 * time.Hour)
	if err := db.QueryRow("SELECT due_at FROM mobile_push_subscriptions").Scan(&due); err != nil || !due.Equal(evening) {
		t.Fatalf("next evening: %v %v", due, err)
	}
}

func TestDigestEveningSurvivesMigrationReplay(t *testing.T) {
	db, cleanup := testdb.NewThroughMigration(t, "082_mobile_push_preferences.sql")
	defer cleanup()
	ctx := t.Context()
	if _, err := db.Exec(`INSERT INTO users(id,username,password_hash) VALUES (700,'replay-owner','x');
		INSERT INTO feeds(id,owner_id,url) VALUES (700,700,'https://example.org/replay')`); err != nil {
		t.Fatal(err)
	}
	sub := webpush.Subscription{Endpoint: "https://web.push.apple.com/replay"}
	if err := Enroll(ctx, db, 700, sub, DefaultPreferences()); err != nil {
		t.Fatal(err)
	}
	evening := time.Date(2026, 12, 4, 20, 0, 0, 0, beijingTime)
	if _, err := db.Exec(`UPDATE mobile_push_subscriptions SET due_at=$1`, evening); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO articles(id,feed_id,title,url) VALUES (710,700,'evening article','https://example.org/710')`); err != nil {
		t.Fatal(err)
	}
	var defaultBefore string
	if err := db.QueryRow(`SELECT column_default FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='mobile_push_subscriptions' AND column_name='due_at'`).Scan(&defaultBefore); err != nil {
		t.Fatal(err)
	}
	for _, migration := range []string{"078_mobile_push_windows.sql", "082_mobile_push_preferences.sql"} {
		if err := testdb.ExecuteMigrationFile(db, migration); err != nil {
			t.Fatal(err)
		}
		var due time.Time
		var defaultAfter string
		if err := db.QueryRow(`SELECT due_at FROM mobile_push_subscriptions`).Scan(&due); err != nil || !due.Equal(evening) {
			t.Fatalf("%s changed evening due_at: %v, %v", migration, due, err)
		}
		if err := db.QueryRow(`SELECT column_default FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='mobile_push_subscriptions' AND column_name='due_at'`).Scan(&defaultAfter); err != nil || defaultAfter != defaultBefore {
			t.Fatalf("%s changed preference default: %q, %v", migration, defaultAfter, err)
		}
	}
	calls := 0
	send := func(_ context.Context, actual webpush.Subscription, recent, total int, title string, articleID int) (int, error) {
		calls++
		if actual.Endpoint != sub.Endpoint || recent != 1 || total != 1 || title != "evening article" || articleID != 710 {
			t.Fatalf("unexpected digest: %v %d %d %q %d", actual, recent, total, title, articleID)
		}
		return http.StatusCreated, nil
	}
	if handled, err := processNext(ctx, db, send, evening.Add(2*time.Minute)); err != nil || !handled || calls != 1 {
		t.Fatalf("evening delivery after replay: handled=%v calls=%d err=%v", handled, calls, err)
	}
}
