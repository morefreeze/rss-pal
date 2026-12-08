package api_test

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/gin-gonic/gin"
)

func TestReadCacheRealHandlersRLSAndCommittedWrites(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()
	cache := api.NewReadCache()
	r := gin.New()
	group := r.Group("/api", api.NewAuthHandler(f.cfg, nil, nil).AuthMiddleware(), cache.Middleware())
	transactions := 0
	group.Use(func(c *gin.Context) { transactions++; c.Next() }, api.RLSTxMiddleware(f.appDB))
	feeds := api.NewFeedHandler(repository.NewFeedRepository(f.appDB), repository.NewArticleRepository(f.appDB), "")
	articles := api.NewArticleHandler(repository.NewArticleRepository(f.appDB), repository.NewArticleUserTagRepository(f.appDB),
		repository.NewProgressRepository(f.appDB), repository.NewPreferenceRepository(f.appDB), repository.NewHiddenArticleRepository(f.appDB), nil, nil)
	group.GET("/feeds", feeds.GetAll)
	group.DELETE("/feeds/:id", feeds.Delete)
	group.GET("/articles/unread-count", articles.GetUnreadCount)
	group.GET("/articles/:id", articles.GetByID)
	group.POST("/articles/mark-all-read", articles.MarkAllRead)
	// Real token-authenticated transaction exercises the second auth path.
	r.POST("/api/extension/ingest", api.PublicTokenMiddleware(f.appDB, func(_ *gin.Context, _ *sql.Tx) (int, error) {
		return f.userA, nil
	}, cache), func(c *gin.Context) {
		tx := c.MustGet(api.CtxKeyTx).(*sql.Tx)
		if _, err := tx.Exec("UPDATE feeds SET title = 'captured title' WHERE id = $1", f.privateFeedA); err != nil {
			t.Fatal(err)
		}
		c.Status(204)
	})
	f.router = r
	paths := []string{"/api/feeds", "/api/articles/unread-count", "/api/articles/" + itoa(f.articleA)}
	for _, path := range paths {
		first := f.do(t, "GET", path, f.userA)
		if first.Code != 200 || first.Header().Get("ETag") == "" {
			t.Fatalf("%s: %d %s", path, first.Code, first.Body.String())
		}
		before := transactions
		hit := f.do(t, "GET", path, f.userA)
		if transactions != before || first.Body.String() != hit.Body.String() {
			t.Fatalf("%s hit performed DB transaction", path)
		}
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+signTestJWT(t, httpTestJWTSecret, f.userA, false))
		req.Header.Set("If-None-Match", first.Header().Get("ETag"))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 304 || w.Body.Len() != 0 || transactions != before {
			t.Fatalf("%s conditional request queried DB", path)
		}
	}
	if w := f.do(t, "GET", paths[2], f.userB); w.Code != http.StatusNotFound {
		t.Fatal("private article leaked across users", w.Body.String())
	}
	if w := f.do(t, "POST", "/api/articles/mark-all-read", f.userA); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := f.do(t, "GET", paths[1], f.userA); w.Body.String() != `{"count":0}` {
		t.Fatal("unread count stale after committed mutation", w.Body.String())
	}
	if w := f.do(t, "POST", "/api/extension/ingest", f.userA); w.Code != 204 {
		t.Fatal(w.Body.String())
	}
	if w := f.do(t, "GET", paths[0], f.userA); !strings.Contains(w.Body.String(), "captured title") {
		t.Fatal("token-authenticated write did not invalidate", w.Body.String())
	}
	if w := f.do(t, "DELETE", "/api/feeds/"+itoa(f.privateFeedA), f.userA); w.Code >= 300 {
		t.Fatal(w.Body.String())
	}
	if w := f.do(t, "GET", paths[2], f.userA); w.Code != 404 {
		t.Fatal("deleted article remained cached", w.Body.String())
	}
}
