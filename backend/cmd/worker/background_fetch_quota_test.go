package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/bytedance/rss-pal/internal/taskbudget"
)

func TestInitialSubscriptionCapsAtTenOrNinetyDaysAndNeverBackfillsTail(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	old := workerBudgets
	workerBudgets = nil
	defer func() { workerBudgets = old }()

	now := time.Now().UTC()
	var publishNew atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		if publishNew.Load() {
			w.Header().Set("ETag", `"v2"`)
		} else {
			w.Header().Set("ETag", `"v1"`)
		}
		fmt.Fprint(w, `<rss version="2.0"><channel><title>BigArchive</title><link>https://example.org</link><description>Feed</description>`)
		if publishNew.Load() {
			fmt.Fprintf(w, `<item><title>Brand New</title><link>https://example.org/new</link><pubDate>%s</pubDate><description>Fresh content</description></item>`,
				now.Add(5*time.Minute).Format(time.RFC1123Z))
		}
		// 18 recent items (2..19 days ago) + 5 ancient items (>120 days ago)
		for i := 2; i <= 19; i++ {
			fmt.Fprintf(w, `<item><title>Recent %d</title><link>https://example.org/recent/%d</link><pubDate>%s</pubDate><description>Body %d</description></item>`,
				i, i, now.AddDate(0, 0, -i).Format(time.RFC1123Z), i)
		}
		for i := 120; i < 125; i++ {
			fmt.Fprintf(w, `<item><title>Old %d</title><link>https://example.org/old/%d</link><pubDate>%s</pubDate><description>Old %d</description></item>`,
				i, i, now.AddDate(0, 0, -i).Format(time.RFC1123Z), i)
		}
		fmt.Fprint(w, `</channel></rss>`)
	}))
	defer server.Close()

	feeds := repository.NewFeedRepository(db)
	articles := repository.NewArticleRepository(db)
	feed := model.Feed{URL: server.URL, FeedType: "podcast", FetchIntervalMin: 60}
	if err := feeds.Create(&feed); err != nil {
		t.Fatal(err)
	}

	// Fetch #1: initial fetch should ingest only newest 10 and cache validators immediately.
	processFeed(context.Background(), feeds, articles, rss.NewFetcher(""), nil, nil, feed)
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM articles WHERE feed_id=$1`, feed.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 10 {
		t.Fatalf("initial fetch ingested %d articles, want 10", count)
	}
	afterFirst, err := feeds.GetByID(feed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterFirst.ETag != `"v1"` || afterFirst.NextAttemptAt != nil {
		t.Fatalf("initial fetch did not complete cleanly: etag=%q next=%v", afterFirst.ETag, afterFirst.NextAttemptAt)
	}

	// Fetch #2: feed publishes 1 brand-new item -> must ingest ONLY that 1 item,
	// never trickling in the 8 skipped recent items or 5 ancient items.
	publishNew.Store(true)
	if _, err := db.Exec(`UPDATE feeds SET last_fetched_at=NOW()-interval '2 hours' WHERE id=$1`, feed.ID); err != nil {
		t.Fatal(err)
	}
	beforeSecond, err := feeds.GetByID(feed.ID)
	if err != nil {
		t.Fatal(err)
	}
	processFeed(context.Background(), feeds, articles, rss.NewFetcher(""), nil, nil, *beforeSecond)
	if err := db.QueryRow(`SELECT count(*) FROM articles WHERE feed_id=$1`, feed.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 11 {
		t.Fatalf("subsequent fetch ingested total %d articles, want 11 (10 initial + 1 new)", count)
	}
}

func TestInitialSubscriptionCapsAtNinetyDaysWhenFewerThanTen(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	old := workerBudgets
	workerBudgets = nil
	defer func() { workerBudgets = old }()

	now := time.Now().UTC()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, `<rss version="2.0"><channel><title>SlowBlog</title><link>https://example.org</link><description>Slow</description>`)
		for _, days := range []int{3, 40, 88, 95, 200, 500} {
			fmt.Fprintf(w, `<item><title>Post %d</title><link>https://example.org/p/%d</link><pubDate>%s</pubDate><description>Body</description></item>`,
				days, days, now.AddDate(0, 0, -days).Format(time.RFC1123Z))
		}
		fmt.Fprint(w, `</channel></rss>`)
	}))
	defer server.Close()

	feeds := repository.NewFeedRepository(db)
	articles := repository.NewArticleRepository(db)
	feed := model.Feed{URL: server.URL, FeedType: "podcast", FetchIntervalMin: 60}
	if err := feeds.Create(&feed); err != nil {
		t.Fatal(err)
	}
	processFeed(context.Background(), feeds, articles, rss.NewFetcher(""), nil, nil, feed)

	var count int
	if err := db.QueryRow(`SELECT count(*) FROM articles WHERE feed_id=$1`, feed.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Fatalf("initial fetch ingested %d articles, want 3 (within 90d)", count)
	}
}

func TestPublicCatalogReusesContentAndLinkSuggestionWithoutSpendingBudget(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	oldStore, oldPolicies := workerBudgets, workerPolicies
	defer func() { workerBudgets, workerPolicies = oldStore, oldPolicies }()
	workerBudgets = taskbudget.New(db)
	workerPolicies = taskbudget.Policies{
		"background_fetch": {Daily: 10, GlobalDaily: 10, Concurrent: 2, GlobalConcurrent: 5, Lease: time.Minute, PublicOverflow: false},
	}

	var ownerA, ownerB int
	for _, u := range []struct {
		name string
		id   *int
	}{{"pub-a", &ownerA}, {"pub-b", &ownerB}} {
		if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES($1,'x') RETURNING id`, u.name).Scan(u.id); err != nil {
			t.Fatal(err)
		}
	}

	const feedURL = "https://public.example.org/rss.xml"
	const articleURL = "https://public.example.org/posts/hello"
	if _, err := db.Exec(`INSERT INTO public_feed_catalog(title,url,category,published) VALUES('Public Feed',$1,'AI',true)`, feedURL); err != nil {
		t.Fatal(err)
	}

	var feedA, feedB int
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id,feed_type) VALUES($1,'Pub A',$2,'rss') RETURNING id`, feedURL, ownerA).Scan(&feedA); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id,feed_type) VALUES($1,'Pub B',$2,'rss') RETURNING id`, feedURL, ownerB).Scan(&feedB); err != nil {
		t.Fatal(err)
	}

	longBody := strings.Repeat("Full clean article content without HTML tags. ", 20)
	if _, err := db.Exec(`INSERT INTO articles(feed_id,title,url,content,published_at,link_set_suggested) VALUES($1,'Hello',$2,$3,NOW()-interval '1 day',false)`, feedA, articleURL, longBody); err != nil {
		t.Fatal(err)
	}
	var artB int
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,published_at) VALUES($1,'Hello',$2,'short',NOW()-interval '1 day') RETURNING id`, feedB, articleURL).Scan(&artB); err != nil {
		t.Fatal(err)
	}

	repo := repository.NewArticleRepository(db)
	// Reuse content in refetchShortContent without touching ContentFetcher or background_fetch budget.
	refetchShortContent(context.Background(), repo, nil, nil)
	var gotContent string
	if err := db.QueryRow(`SELECT content FROM articles WHERE id=$1`, artB).Scan(&gotContent); err != nil {
		t.Fatal(err)
	}
	if gotContent != longBody {
		t.Fatalf("expected public content reuse, got %q", gotContent)
	}

	// Reuse link_set_suggested=false in detectLinkSetSuggestions without fetching HTML or spending budget.
	f := &budgetLinkFetcher{}
	detectLinkSetSuggestions(context.Background(), repo, f)
	if len(f.owners) != 0 {
		t.Fatalf("expected zero outbound HTML fetches on public suggestion reuse, got %d", len(f.owners))
	}
	var suggested bool
	if err := db.QueryRow(`SELECT link_set_suggested FROM articles WHERE id=$1`, artB).Scan(&suggested); err != nil {
		t.Fatal(err)
	}
	if suggested {
		t.Fatal("expected reused link_set_suggested=false")
	}

	var used int
	if err := db.QueryRow(`SELECT COALESCE(SUM(used),0) FROM task_budget_daily WHERE bucket='background_fetch'`).Scan(&used); err != nil {
		t.Fatal(err)
	}
	if used != 0 {
		t.Fatalf("expected 0 background_fetch budget spent on public reuse, got %d", used)
	}

	// Private feed (not in public_feed_catalog) must NOT reuse content from public_feed_catalog.
	var privateFeed int
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id,feed_type) VALUES('https://private.example.org/rss.xml','Private',$1,'rss') RETURNING id`, ownerB).Scan(&privateFeed); err != nil {
		t.Fatal(err)
	}
	var privateArt int
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,published_at) VALUES($1,'Priv',$2,'short',NOW()-interval '1 day') RETURNING id`, privateFeed, articleURL).Scan(&privateArt); err != nil {
		t.Fatal(err)
	}
	if reused, err := repo.FindReusablePublicContentForArticle(context.Background(), privateArt, 300); err != nil || reused != "" {
		t.Fatalf("private feed must not reuse public content: reused=%q err=%v", reused, err)
	}
}

func TestShortContentAndLinkSuggestionRecencyAndFairness(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()

	var ownerA, ownerB int
	for _, u := range []struct {
		name string
		id   *int
	}{{"fair-a", &ownerA}, {"fair-b", &ownerB}} {
		if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES($1,'x') RETURNING id`, u.name).Scan(u.id); err != nil {
			t.Fatal(err)
		}
	}
	var feedA, feedB, clipFeed, twitterFeed int
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id,feed_type) VALUES('https://a.example/rss','A',$1,'rss') RETURNING id`, ownerA).Scan(&feedA); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id,feed_type) VALUES('https://b.example/rss','B',$1,'rss') RETURNING id`, ownerB).Scan(&feedB); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id,feed_type) VALUES('https://clip.example','Clip',$1,'clip') RETURNING id`, ownerB).Scan(&clipFeed); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id,feed_type) VALUES('https://tw.example','TW',$1,'twitter:user') RETURNING id`, ownerB).Scan(&twitterFeed); err != nil {
		t.Fatal(err)
	}

	// Ancient RSS article imported today (>30d published_at) must be excluded from both queues.
	var oldRSS int
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,published_at) VALUES($1,'Old','https://a.example/old','short',NOW()-interval '60 days') RETURNING id`, feedA).Scan(&oldRSS); err != nil {
		t.Fatal(err)
	}
	// Old clip saved today MUST remain eligible for short-content refetch.
	var oldClip int
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,published_at,is_clip) VALUES($1,'OldClip','https://clip.example/old','short',NOW()-interval '60 days',true) RETURNING id`, clipFeed).Scan(&oldClip); err != nil {
		t.Fatal(err)
	}
	// Twitter feed article must be excluded from short-content refetch query.
	if _, err := db.Exec(`INSERT INTO articles(feed_id,title,url,content,published_at) VALUES($1,'Tweet','https://x.com/u/status/1','short',NOW()-interval '1 hour')`, twitterFeed); err != nil {
		t.Fatal(err)
	}
	// Owner A floods 12 recent articles; owner B has 1 older-fetched recent article.
	for i := 0; i < 12; i++ {
		if _, err := db.Exec(`INSERT INTO articles(feed_id,title,url,content,published_at,fetched_at) VALUES($1,$2,$3,'short',NOW()-interval '1 day',NOW())`,
			feedA, fmt.Sprintf("A-%d", i), fmt.Sprintf("https://a.example/%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	var recentB int
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,published_at,fetched_at) VALUES($1,'B-1','https://b.example/1','short',NOW()-interval '2 days',NOW()-interval '1 hour') RETURNING id`, feedB).Scan(&recentB); err != nil {
		t.Fatal(err)
	}

	repo := repository.NewArticleRepository(db)
	shortArts, err := repo.GetArticlesWithShortContent(300)
	if err != nil {
		t.Fatal(err)
	}
	hasOldRSS, hasOldClip, hasRecentB := false, false, false
	for _, a := range shortArts {
		if a.ID == oldRSS {
			hasOldRSS = true
		}
		if a.ID == oldClip {
			hasOldClip = true
		}
		if a.ID == recentB {
			hasRecentB = true
		}
		if strings.Contains(a.URL, "x.com") {
			t.Fatalf("twitter feed article leaked into GetArticlesWithShortContent: %s", a.URL)
		}
	}
	if hasOldRSS {
		t.Fatal("ancient RSS article (>30d) should not be in GetArticlesWithShortContent")
	}
	if !hasOldClip {
		t.Fatal("recently clipped old article should remain eligible in GetArticlesWithShortContent")
	}
	if !hasRecentB {
		t.Fatal("owner B article should appear in GetArticlesWithShortContent")
	}
	if due, err := repo.ContentRefetchDue(context.Background(), oldRSS, "short"); err != nil || due {
		t.Fatalf("ancient RSS article should not be ContentRefetchDue: due=%v err=%v", due, err)
	}

	// Fairness: with limit=4, owner B must appear in FindArticlesNeedingSuggestionCheck
	// even though owner A has 12 newer articles.
	suggArts, err := repo.FindArticlesNeedingSuggestionCheck(4)
	if err != nil {
		t.Fatal(err)
	}
	foundB := false
	for _, a := range suggArts {
		if a.ID == oldRSS {
			t.Fatal("ancient RSS article (>30d) should not be in FindArticlesNeedingSuggestionCheck")
		}
		if a.ID == recentB {
			foundB = true
		}
	}
	if !foundB {
		t.Fatalf("owner B was starved out of FindArticlesNeedingSuggestionCheck(4): got %+v", suggArts)
	}
	if pending, err := repo.LinkCheckPending(context.Background(), oldRSS, true); err != nil || pending {
		t.Fatalf("ancient RSS article should not be LinkCheckPending(suggestion=true): pending=%v err=%v", pending, err)
	}
}
