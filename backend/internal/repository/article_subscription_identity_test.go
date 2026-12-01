package repository

import (
	"fmt"
	"os"
	"sync"
	"testing"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestSubscriptionIdentityIsScopedAndConcurrentSafe(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	if _, err := db.Exec(`INSERT INTO feeds(id,url) VALUES (1,'https://one.example/feed'),(2,'https://two.example/feed')`); err != nil {
		t.Fatal(err)
	}
	repo := NewArticleRepository(db)
	const guid = "  issue42  "
	results := make(chan bool, 4)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			article := &model.Article{FeedID: 1, Title: "Issue 42", URL: fmt.Sprintf("https://example.com/%d", i), Content: "Body"}
			created, err := repo.CreateSubscriptionArticle(article, guid)
			if err != nil {
				t.Error(err)
			}
			results <- created
		}()
	}
	wg.Wait()
	close(results)
	createdCount := 0
	for created := range results {
		if created {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("inserted %d copies of one GUID, want one", createdCount)
	}
	for _, tc := range []struct {
		feed      int
		url, guid string
		want      bool
	}{
		{2, "https://example.com/0", "issue42", true},
		{1, "https://example.com/previous", "", true},
		{1, "https://example.com/previous", "", false},
		{1, "https://example.com/distinct", "", true},
		{1, "https://example.com/previous", "issue41", false},
		{1, "https://example.com/replacement", "issue41", false},
	} {
		if tc.guid == "issue41" && tc.url == "https://example.com/previous" {
			if _, err := db.Exec(`
				INSERT INTO articles (feed_id, title, url, parent_article_id)
				SELECT feed_id, 'Linked preview', url, id FROM articles WHERE feed_id=$1 AND url=$2
			`, tc.feed, tc.url); err != nil {
				t.Fatal(err)
			}
			if err := repo.RememberSubscriptionGUID(tc.feed, tc.url, tc.guid); err != nil {
				t.Fatal(err)
			}
		}
		article := &model.Article{FeedID: tc.feed, Title: "Issue", URL: tc.url}
		if created, err := repo.CreateSubscriptionArticle(article, tc.guid); err != nil || created != tc.want {
			t.Errorf("feed=%d url=%s guid=%s: created=%t, err=%v, want %t", tc.feed, tc.url, tc.guid, created, err, tc.want)
		}
	}
}

func TestBestBlogsSubscriptionIdentityBackfillsOriginalIssue(t *testing.T) {
	db, cleanup := testdb.NewThroughMigration(t, "078_mobile_push_windows.sql")
	defer cleanup()
	if _, err := db.Exec(`
		INSERT INTO feeds(id,url) VALUES
		(1,'https://www.bestblogs.dev/zh/feeds/rss/newsletter'),
		(2,'https://unrelated.example/feed');
		INSERT INTO articles(id,feed_id,title,url) VALUES
		(10,1,'Original','https://www.bestblogs.dev/newsletter/issue120?utm_source=rss'),
		(11,1,'Later alias','https://www.bestblogs.dev/en/newsletter/issue120'),
		(12,1,'New URL','https://dujian.net/columns/ai-featured-weekly/issues/2026-W45'),
		(13,2,'An unrelated feed','https://www.bestblogs.dev/newsletter/issue120');
		INSERT INTO articles(id,feed_id,title,url,parent_article_id) VALUES
		(9,1,'Earlier child','https://www.bestblogs.dev/newsletter/issue120?entry=child',10);
	`); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/079_subscription_item_identity.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := db.Exec(string(migration)); err != nil {
			t.Fatal(err)
		}
	}
	repo := NewArticleRepository(db)
	const movedURL = "https://dujian.net/columns/ai-featured-weekly/issues/2026-W45"
	if got, err := repo.SubscriptionArticleURL(1, movedURL, "issue120"); err != nil || got != "https://www.bestblogs.dev/newsletter/issue120?utm_source=rss" {
		t.Fatalf("found %q (%v), want original article URL", got, err)
	}
	if got, err := repo.SubscriptionArticleURL(2, movedURL, "issue120"); err != nil || got != "" {
		t.Fatalf("matched unrelated feed: %q (%v)", got, err)
	}
}
