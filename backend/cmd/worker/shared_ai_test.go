package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/rss"
)

func sharedTestExec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

func seedSharedArticle(t *testing.T, db *sql.DB, owner int, source string) *model.Article {
	t.Helper()
	sharedTestExec(t, db, `INSERT INTO users(id,username,password_hash) VALUES($1,$2,'x')`, owner, fmt.Sprint("reader-", owner))
	var feed int
	if err := db.QueryRow(`INSERT INTO feeds(owner_id,url,title,feed_type) VALUES($1,$2,'public','rss') RETURNING id`, owner, source).Scan(&feed); err != nil {
		t.Fatal(err)
	}
	a := &model.Article{FeedID: feed, Title: "Public title", URL: "https://example.com/post", Content: "A public article about database indexing and engineering."}
	if err := repository.NewArticleRepository(db).Create(a); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestSharedFetchDistributesTo100Owners(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	old := workerBudgets
	workerBudgets = nil
	defer func() { workerBudgets = old }()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("If-None-Match") != "" {
			t.Error("shared fetch used tenant validator")
		}
		w.Header().Set("ETag", `"new"`)
		fmt.Fprint(w, `<rss version="2.0"><channel><title>public</title><item><title>Original</title><link>https://weibo.com/12345/ABCdef</link><description>Public content</description></item></channel></rss>`)
	}))
	defer server.Close()
	sharedTestExec(t, db, `INSERT INTO public_feed_catalog(title,url,category,published) VALUES('test',$1,'blog',true)`, server.URL)
	for i := 1; i <= 100; i++ {
		sharedTestExec(t, db, `INSERT INTO users(id,username,password_hash) VALUES($1,$2,'x')`, i, fmt.Sprint("reader-", i))
		sharedTestExec(t, db, `INSERT INTO feeds(url,title,owner_id,feed_type,etag) VALUES($1,'public',$2,'rss','old')`, server.URL+fmt.Sprintf("#%d", i), i)
	}
	feedRepo := repository.NewFeedRepository(db)
	fetchAllFeeds(context.Background(), feedRepo, repository.NewArticleRepository(db), rss.NewFetcher(""), nil, nil)
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d, want 1", calls.Load())
	}
	var owners int
	if err := db.QueryRow(`SELECT count(DISTINCT f.owner_id) FROM articles a JOIN feeds f ON f.id=a.feed_id WHERE a.title='Original' AND a.content='Public content'`).Scan(&owners); err != nil {
		t.Fatal(err)
	}
	if owners != 100 {
		t.Fatalf("only %d owners received article", owners)
	}
	var checked int
	if err := db.QueryRow(`SELECT count(*) FROM feeds WHERE etag='"new"' AND last_fetched_at IS NOT NULL`).Scan(&checked); err != nil || checked != 100 {
		t.Fatalf("fetch state %d %v", checked, err)
	}
	// Noncatalog sources and credential-bearing URLs must never opt in.
	for _, url := range []string{server.URL + "/unknown", server.URL + "?token=secret", "https://user:pass@example.com/rss"} {
		if feedRepo.CanShareFetch(context.Background(), model.Feed{URL: url, FeedType: "rss"}) {
			t.Fatalf("shared private/unknown source %s", url)
		}
	}
}

func TestSharedDefaultAIAndCustomIsolation(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	const source = "https://public.example.com/feed"
	sharedTestExec(t, db, `INSERT INTO public_feed_catalog(title,url,category,published) VALUES('test',$1,'blog',true)`, source)
	first := seedSharedArticle(t, db, 1, source)
	second := seedSharedArticle(t, db, 2, source)
	custom := seedSharedArticle(t, db, 3, source)
	var calls, customCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "PRIVATE ENGLISH STYLE") {
			customCalls.Add(1)
		}
		if strings.Contains(string(body), "json_object") {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"topic\":\"数据库\",\"tags\":[\"索引\"],\"category\":\"blog\"}"}}]}`)
		} else {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"A valid summary."}}]}`)
		}
	}))
	defer server.Close()
	s := ai.NewSummarizerWithModel("test", server.URL, "test-model")
	repo := repository.NewArticleRepository(db)
	summarize := func(a *model.Article) (*ai.SummaryResult, error) {
		return summarizeBackground(context.Background(), s, repo, a.ID, a.Title, a.Content, false, func() (*ai.SummaryResult, error) { return s.Summarize(context.Background(), a.Title, a.Content) })
	}
	// Simultaneous first readers also coalesce; results still go through each
	// article's own lease/CAS rather than copying tenant state.
	var wg sync.WaitGroup
	for _, a := range []*model.Article{first, second} {
		wg.Add(1)
		go func(a *model.Article) {
			defer wg.Done()
			r, err := summarize(a)
			if err != nil {
				t.Error(err)
				return
			}
			token, err := repo.ClaimSummary(context.Background(), a.ID, false)
			if err != nil {
				t.Error(err)
				return
			}
			if ok, err := repo.CompleteSummary(a.ID, token, a.Content, r.Brief, r.Detailed, r.Generation); err != nil || !ok {
				t.Errorf("complete %v %v", ok, err)
			}
		}(a)
	}
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatalf("default summaries made %d calls, want 2 stages", calls.Load())
	}
	for _, a := range []*model.Article{first, second} {
		c, err := classifyBackground(context.Background(), s, repo, a, seedTopics)
		if err != nil {
			t.Fatal(err)
		}
		token, err := repo.ClaimClassification(context.Background(), a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := repo.CompleteClassification(a.ID, token, c.Topic, c.Tags, c.Category); err != nil || !ok {
			t.Fatalf("complete classification %v %v", ok, err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("classification not reused: %d", calls.Load())
	}
	var stored int
	if err := db.QueryRow(`SELECT count(*) FROM articles WHERE summary_brief='A valid summary.' AND category='blog'`).Scan(&stored); err != nil || stored != 2 {
		t.Fatalf("tenant writes %d %v", stored, err)
	}
	var templateID int
	if err := db.QueryRow(`INSERT INTO summary_templates(user_id,name,style,brief_prompt,detailed_prompt) VALUES(3,'custom','english','PRIVATE ENGLISH STYLE {content}','PRIVATE ENGLISH STYLE {title} {content}') RETURNING id`).Scan(&templateID); err != nil {
		t.Fatal(err)
	}
	sharedTestExec(t, db, `UPDATE users SET default_template_id=$1 WHERE id=3`, templateID)
	for i := 0; i < 2; i++ {
		r, err := summarize(custom)
		if err != nil {
			t.Fatal(err)
		}
		if r.Generation.TemplateKind != "custom" {
			t.Fatal("custom summary lost provenance")
		}
		if _, err := classifyBackground(context.Background(), s, repo, custom, seedTopics); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 9 || customCalls.Load() != 4 {
		t.Fatalf("custom calls total=%d custom=%d", calls.Load(), customCalls.Load())
	}
	if _, err := summarize(second); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 9 {
		t.Fatal("custom generation polluted default cache")
	}
	var pool int
	if err := db.QueryRow(`SELECT count(*) FROM shared_default_ai_results`).Scan(&pool); err != nil || pool != 2 {
		t.Fatalf("pool %d %v", pool, err)
	}
	// Personal model configuration must opt out even without a template.
	sharedTestExec(t, db, `INSERT INTO user_ai_configs(user_id,api_key,base_url,model) VALUES(2,'','https://personal.example','personal')`)
	if _, err := summarize(second); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 11 {
		t.Fatal("personal configuration reused public result")
	}
	// Content changes, title changes, and vocabulary changes invalidate identity.
	sharedTestExec(t, db, `DELETE FROM user_ai_configs WHERE user_id=2`)
	second.Content = "Different article content."
	sharedTestExec(t, db, `UPDATE articles SET content=$1 WHERE id=$2`, second.Content, second.ID)
	if _, err := summarize(second); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 13 {
		t.Fatal("changed content reused stale summary")
	}
	if _, err := classifyBackground(context.Background(), s, repo, first, []string{"New vocabulary"}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 14 {
		t.Fatal("changed vocabulary reused classification")
	}
}
