package repository

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestBatchArticleBudgetSurvivesDuplicatesAndConcurrentInserts(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	var feedID int
	if err := db.QueryRow(`INSERT INTO feeds(url,batch_initial_remaining) VALUES ('https://example.test/batch',6) RETURNING id`).Scan(&feedID); err != nil {
		t.Fatal(err)
	}
	repo := NewArticleRepository(db)
	now := time.Now().UTC().Truncate(time.Second)
	recent, old, future := now.Add(-time.Hour), now.Add(-8*24*time.Hour), now.Add(time.Hour)
	create := func(url string, date *time.Time) bool {
		ok, err := repo.CreateSubscriptionArticle(&model.Article{FeedID: feedID, URL: url, Title: url, PublishedAt: date}, "")
		if err != nil {
			t.Error(err)
		}
		return ok
	}
	if create("old", &old) || create("undated", nil) || create("future", &future) || !create("first", &recent) || create("first", &recent) {
		t.Fatal("invalid initial admission")
	}
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Go(func() { create(fmt.Sprint(i), &recent) })
	}
	wg.Wait()
	feed := model.Feed{ID: feedID}
	feeds := NewFeedRepository(db)
	if err := feeds.LoadBatchImport(&feed); err != nil || feed.BatchInitialRemaining == nil || *feed.BatchInitialRemaining != 0 {
		t.Fatalf("budget: %+v %v", feed, err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM articles WHERE feed_id=$1`, feedID).Scan(&count); err != nil || count != 6 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	if err := feeds.CompleteBatchInitialFetch(feedID, "etag", "", now, []string{"test-key"}); err != nil {
		t.Fatal(err)
	}
	if create("backlog", &recent) || !create("new", &future) {
		t.Fatal("historical backlog or new article admission failed")
	}
	if err := feeds.LoadBatchImport(&feed); err != nil || feed.BatchObservedAt == nil || !feed.BatchObservedAt.Equal(now) || len(feed.BatchUndatedKeys) != 1 {
		t.Fatalf("snapshot: %+v %v", feed, err)
	}
}
