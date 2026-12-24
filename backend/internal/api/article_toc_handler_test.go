package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/ai"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/service"
	"github.com/bytedance/rss-pal/internal/taskbudget"
	"github.com/gin-gonic/gin"
)

const (
	tocTestUserID  = 1
	tocTestFeedURL = "http://toc-handler"
)

func tocHandlerArticle(t *testing.T, db *sql.DB, content string) int {
	t.Helper()
	var feedID int
	if err := db.QueryRow(`INSERT INTO feeds (url, title) VALUES ($1, 'TOC') RETURNING id`, tocTestFeedURL).
		Scan(&feedID); err != nil {
		t.Fatalf("seed feed: %v", err)
	}
	var articleID int
	if err := db.QueryRow(`
		INSERT INTO articles (feed_id, title, url, content, published_at)
		VALUES ($1, '长文章标题', $2, $3, NOW()) RETURNING id`,
		feedID, fmt.Sprintf("%s/article", tocTestFeedURL), content).Scan(&articleID); err != nil {
		t.Fatalf("seed article: %v", err)
	}
	return articleID
}

// tocHandlerLLM serves an OpenAI-compatible reply and counts calls.
func tocHandlerLLM(t *testing.T, reply string, status int, hits *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"upstream down"}}`))
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
}

func tocHandlerCall(t *testing.T, h *ArticleHandler, articleID int) (int, tocResponse) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/articles/%d/toc", articleID), nil)
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(articleID)}}
	c.Set("userID", tocTestUserID)
	h.GetArticleTOC(c)

	var body tocResponse
	if recorder.Code == http.StatusOK {
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %q: %v", recorder.Body.String(), err)
		}
	}
	return recorder.Code, body
}

func tocHandlerLongContent() string {
	var b strings.Builder
	for i := 1; i <= 3; i++ {
		fmt.Fprintf(&b, "## 第 %d 章\n\n", i)
		for j := 0; j < 4; j++ {
			fmt.Fprintf(&b, "第 %d 章的第 %d 段正文，用来把这一节的叙述展开到足够长，使可跳转的正文块数量超过硬性阈值，并且整体非空白字符数稳定超过八百个字符，从而让硬性规则不再短路，真正走到小模型这一步来判断是否需要目录。\n\n", i, j)
		}
	}
	return b.String()
}

func TestArticleTOCInteractiveBudgetOnlyChargesModelGeneration(t *testing.T) {
	db, schema, cleanup := testdb.NewWithSchema(t)
	defer cleanup()
	app, appCleanup := testdb.NewAsApp(t, schema)
	defer appCleanup()
	// Generation must release the RLS read transaction before it takes an
	// autonomous lease; one app connection is enough when ordered correctly.
	app.SetMaxOpenConns(1)
	long := tocHandlerArticle(t, db, tocHandlerLongContent())
	var owner int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES('toc-reader','unused') RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE feeds SET owner_id=$1 WHERE url=$2`, owner, tocTestFeedURL); err != nil {
		t.Fatal(err)
	}
	var missing, short, leased, fresh int
	for _, seed := range []struct {
		name, content string
		id            *int
	}{
		{"missing", "", &missing}, {"short", "太短", &short},
		{"leased", tocHandlerLongContent(), &leased}, {"fresh", tocHandlerLongContent(), &fresh},
	} {
		if err := db.QueryRow(`INSERT INTO articles (feed_id, title, url, content)
			SELECT feed_id, $2::text, url || $2::text, $3 FROM articles WHERE id = $1 RETURNING id`,
			long, seed.name, seed.content).Scan(seed.id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE articles SET toc_lease_until = now() + interval '2 minutes' WHERE id = $1`, leased); err != nil {
		t.Fatal(err)
	}
	var hits int32
	server := tocHandlerLLM(t, `{"needs_toc":true,"entries":[{"anchor":"article-section-001","title":"一"},{"anchor":"article-section-006","title":"二"},{"anchor":"article-section-011","title":"三"}]}`, http.StatusOK, &hits)
	defer server.Close()
	policies := taskbudget.Policies{"interactive": {Daily: 2, GlobalDaily: 2, Concurrent: 1, GlobalConcurrent: 1, Lease: time.Minute}}
	store := taskbudget.New(db)
	h := (&ArticleHandler{
		articleRepo: repository.NewArticleRepository(app),
		summarizer:  service.NewSummarizerService(ai.NewSummarizerWithModel("k", server.URL, "glm-5.3")),
	}).WithTOCBudget(store, policies["interactive"])
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("userID", owner); c.Next() }, TaskBudgetMiddleware(store, policies), RLSTxMiddleware(app))
	r.POST("/api/articles/:id/toc", h.GetArticleTOC)
	call := func(id, status int, stateOrCode string) {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/articles/%d/toc", id), nil))
		if w.Code != status || !strings.Contains(w.Body.String(), `"`+stateOrCode+`"`) {
			t.Fatalf("article %d: want %d %s, got %d %s", id, status, stateOrCode, w.Code, w.Body.String())
		}
	}
	assertUsage := func(want int) {
		t.Helper()
		var global, personal int
		if err := db.QueryRow(`SELECT COALESCE(SUM(used) FILTER(WHERE owner_id=0),0),
			COALESCE(SUM(used) FILTER(WHERE owner_id=$1),0) FROM task_budget_daily WHERE bucket='interactive'`, owner).Scan(&global, &personal); err != nil {
			t.Fatal(err)
		}
		if global != want || personal != want {
			t.Fatalf("global=%d personal=%d; both should be %d", global, personal, want)
		}
	}
	call(missing, http.StatusOK, "pending")
	call(leased, http.StatusOK, "pending")
	call(short, http.StatusOK, "none")
	assertUsage(0)
	call(long, http.StatusOK, "ready")
	assertUsage(1)

	// A real competing request uses the same concurrency and daily budget.
	release, err := store.Acquire(context.Background(), owner, "interactive", 1, policies["interactive"])
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	call(fresh, http.StatusTooManyRequests, "task_global_concurrency")
	call(long, http.StatusOK, "ready")
	call(short, http.StatusOK, "none")
	release()
	if _, err := db.Exec(`UPDATE articles SET toc_attempted_at = NULL WHERE id = $1`, fresh); err != nil {
		t.Fatal(err)
	}
	call(fresh, http.StatusTooManyRequests, "task_global_daily")
	call(long, http.StatusOK, "ready")
	call(missing, http.StatusOK, "pending")
	assertUsage(2)
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("provider hits=%d, want 1", got)
	}
}

func TestGetArticleTOCRejectsUnknownArticle(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	h := &ArticleHandler{
		articleRepo: repository.NewArticleRepository(db),
		summarizer:  service.NewSummarizerService(ai.NewSummarizer("k", "http://127.0.0.1:1")),
	}
	if code, _ := tocHandlerCall(t, h, 987654); code != http.StatusNotFound {
		t.Fatalf("code=%d", code)
	}
	if code, _ := tocHandlerCall(t, h, 0); code != http.StatusBadRequest {
		t.Fatalf("code=%d", code)
	}
}

func TestGetArticleTOCServesHardRuleVerdictWithoutModel(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	articleID := tocHandlerArticle(t, db, "太短的文章。")
	var hits int32
	server := tocHandlerLLM(t, `{"needs_toc": true, "entries": []}`, http.StatusOK, &hits)
	defer server.Close()
	h := &ArticleHandler{
		articleRepo: repository.NewArticleRepository(db),
		summarizer:  service.NewSummarizerService(ai.NewSummarizerWithModel("k", server.URL, "glm-5.3")),
	}

	code, body := tocHandlerCall(t, h, articleID)
	if code != http.StatusOK || body.State != "none" {
		t.Fatalf("code=%d body=%+v", code, body)
	}
	if body.Reason == "" {
		t.Fatal("a no-TOC verdict must explain itself")
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Fatalf("short article must not call the model, hits=%d", got)
	}

	// The verdict is cached: a reload is served from the row, still free.
	code, body = tocHandlerCall(t, h, articleID)
	if code != http.StatusOK || body.State != "none" {
		t.Fatalf("cached code=%d body=%+v", code, body)
	}
	var state sql.NullString
	if err := db.QueryRow(`SELECT toc_state FROM articles WHERE id = $1`, articleID).Scan(&state); err != nil {
		t.Fatalf("read state: %v", err)
	}
	if state.String != "none" {
		t.Fatalf("state=%q", state.String)
	}
}

func TestGetArticleTOCReturnsAndCachesEntries(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	articleID := tocHandlerArticle(t, db, tocHandlerLongContent())
	var hits int32
	reply := `{"needs_toc": true, "entries": [{"anchor": "article-section-001", "title": "第一章", "level": 1}, {"anchor": "article-section-006", "title": "第二章", "level": 1}, {"anchor": "article-section-011", "title": "第三章", "level": 1}]}`
	server := tocHandlerLLM(t, reply, http.StatusOK, &hits)
	defer server.Close()
	h := &ArticleHandler{
		articleRepo: repository.NewArticleRepository(db),
		summarizer:  service.NewSummarizerService(ai.NewSummarizerWithModel("k", server.URL, "glm-5.3")),
	}

	policies, err := taskbudget.LoadPolicies()
	if err != nil {
		t.Fatal(err)
	}
	h.WithTOCBudget(taskbudget.New(db), policies["interactive"])
	code, body := tocHandlerCall(t, h, articleID)
	if code != http.StatusOK || body.State != "ready" || len(body.Entries) != 3 {
		t.Fatalf("code=%d body=%+v", code, body)
	}
	if body.Entries[0].Anchor != "article-section-001" || body.Entries[2].Title != "第三章" {
		t.Fatalf("entries=%+v", body.Entries)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("hits=%d", got)
	}

	code, body = tocHandlerCall(t, h, articleID)
	if code != http.StatusOK || len(body.Entries) != 3 {
		t.Fatalf("cached code=%d body=%+v", code, body)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("cached read must not call the model again, hits=%d", got)
	}
}

func TestGetArticleTOCTransientFailureIsNotCached(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	articleID := tocHandlerArticle(t, db, tocHandlerLongContent())
	var hits int32
	server := tocHandlerLLM(t, "", http.StatusInternalServerError, &hits)
	defer server.Close()
	h := &ArticleHandler{
		articleRepo: repository.NewArticleRepository(db),
		summarizer:  service.NewSummarizerService(ai.NewSummarizerWithModel("k", server.URL, "glm-5.3")),
	}

	policies, err := taskbudget.LoadPolicies()
	if err != nil {
		t.Fatal(err)
	}
	h.WithTOCBudget(taskbudget.New(db), policies["interactive"])
	code, _ := tocHandlerCall(t, h, articleID)
	if code != http.StatusBadGateway {
		t.Fatalf("code=%d", code)
	}
	var state sql.NullString
	var lease sql.NullTime
	if err := db.QueryRow(`SELECT toc_state, toc_lease_until FROM articles WHERE id = $1`, articleID).
		Scan(&state, &lease); err != nil {
		t.Fatalf("read state: %v", err)
	}
	if state.Valid {
		t.Fatalf("a failure must not settle a verdict, state=%q", state.String)
	}
	if lease.Valid {
		t.Fatal("a failure must release the lease so a later reader can retry")
	}
}

func TestGetArticleTOCReportsPendingWhileLeased(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	articleID := tocHandlerArticle(t, db, tocHandlerLongContent())
	var hits int32
	server := tocHandlerLLM(t, `{"needs_toc": true, "entries": []}`, http.StatusOK, &hits)
	defer server.Close()
	repo := repository.NewArticleRepository(db)
	h := &ArticleHandler{
		articleRepo: repo,
		summarizer:  service.NewSummarizerService(ai.NewSummarizerWithModel("k", server.URL, "glm-5.3")),
	}

	// Another reader already holds the derivation lease.
	if _, err := db.Exec(`UPDATE articles SET toc_lease_until = now() + interval '2 minutes' WHERE id = $1`, articleID); err != nil {
		t.Fatalf("seed lease: %v", err)
	}
	code, body := tocHandlerCall(t, h, articleID)
	if code != http.StatusOK || body.State != "pending" {
		t.Fatalf("code=%d body=%+v", code, body)
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Fatalf("a leased article must not spend a model call, hits=%d", got)
	}
}

func TestGetArticleTOCWithoutContentStaysPending(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	articleID := tocHandlerArticle(t, db, "")
	var hits int32
	server := tocHandlerLLM(t, `{"needs_toc": true, "entries": []}`, http.StatusOK, &hits)
	defer server.Close()
	h := &ArticleHandler{
		articleRepo: repository.NewArticleRepository(db),
		summarizer:  service.NewSummarizerService(ai.NewSummarizerWithModel("k", server.URL, "glm-5.3")),
	}
	code, body := tocHandlerCall(t, h, articleID)
	if code != http.StatusOK || body.State != "pending" {
		t.Fatalf("code=%d body=%+v", code, body)
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Fatalf("empty body must not call the model, hits=%d", got)
	}
}
