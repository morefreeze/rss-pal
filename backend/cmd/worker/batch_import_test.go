package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/rss"
)

func TestWorkerBatchImportDoesNotBackfillOnSecondPoll(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	old := workerBudgets
	workerBudgets = nil
	defer func() { workerBudgets = old }()
	now := time.Now().UTC()
	var next atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, `<rss version="2.0"><channel><title>Batch</title><link>https://example.org</link><description>Feed</description>`)
		item := func(id string, date time.Time) {
			fmt.Fprintf(w, `<item><guid isPermaLink="false">%s</guid><title>%s</title><link>https://example.org/%s</link>`, id, id, id)
			if !date.IsZero() {
				fmt.Fprintf(w, `<pubDate>%s</pubDate>`, date.Format(time.RFC1123Z))
			}
			fmt.Fprint(w, `</item>`)
		}
		if next.Load() {
			item("new-undated", time.Time{})
			item("new-dated", now.Add(time.Minute))
		}
		item("old-undated", time.Time{})
		item("old-dated", now.Add(-8*24*time.Hour))
		item("over-budget", now.Add(-2*time.Hour))
		item("first", now.Add(-time.Hour))
		fmt.Fprint(w, `</channel></rss>`)
	}))
	defer server.Close()
	feeds := repository.NewFeedRepository(db)
	articles := repository.NewArticleRepository(db)
	feed := model.Feed{URL: server.URL, FeedType: "podcast", FetchIntervalMin: 60}
	if created, err := feeds.CreateImportFeed(&feed); err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	if err := feeds.AssignImportShares([]int{feed.ID}, []int{1}); err != nil {
		t.Fatal(err)
	}
	fetch := func() {
		current, err := feeds.GetByID(feed.ID)
		if err != nil {
			t.Fatal(err)
		}
		processFeed(context.Background(), feeds, articles, rss.NewFetcher(""), nil, nil, *current)
	}
	fetch()
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM articles WHERE feed_id=$1`, feed.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("initial count %d: %v", count, err)
	}
	next.Store(true)
	if _, err := db.Exec(`UPDATE feeds SET last_fetched_at=NOW()-interval '2 hours' WHERE id=$1`, feed.ID); err != nil {
		t.Fatal(err)
	}
	fetch()
	if err := db.QueryRow(`SELECT count(*) FROM articles WHERE feed_id=$1 AND title IN ('first','new-undated','new-dated')`, feed.ID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("incremental count %d: %v", count, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM articles WHERE feed_id=$1`, feed.ID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("backlog leaked: count %d, %v", count, err)
	}
}
