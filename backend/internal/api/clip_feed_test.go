package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/gin-gonic/gin"
)

func TestClipFeedSuggestionIsPrivateCachedAndSubscriptionAware(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	var user, other, feed, article int
	for name, id := range map[string]*int{"clip-owner": &user, "other": &other} {
		if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES($1,'x') RETURNING id`, name).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id,feed_type) VALUES('bookmarklet://clip','clip',$1,'clip') RETURNING id`, user).Scan(&feed); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url) VALUES($1,'clip','https://blog.example/post') RETURNING id`, feed).Scan(&article); err != nil {
		t.Fatal(err)
	}
	h := NewClipFeedHandler(repository.NewArticleRepository(db), repository.NewFeedRepository(db), "")
	calls := 0
	h.discover = func(context.Context, string) (*rss.ClipFeedSuggestion, error) {
		calls++
		return &rss.ClipFeedSuggestion{URL: "https://blog.example/feed", Title: "Blog", Scope: "blog.example"}, nil
	}
	currentUser := other
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("userID", currentUser) }, RLSTxMiddleware(db))
	r.GET("/articles/:id/feed-suggestion", h.Get)
	get := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf("/articles/%d/feed-suggestion", article), nil))
		return w
	}
	if w := get(); w.Code != 404 || calls != 0 {
		t.Fatalf("private article leaked: %d calls=%d", w.Code, calls)
	}
	currentUser = user
	for i := 0; i < 2; i++ {
		if w := get(); w.Code != 200 || !strings.Contains(w.Body.String(), "https://blog.example/feed") {
			t.Fatalf("suggestion %d %s", w.Code, w.Body.String())
		}
	}
	if calls != 1 {
		t.Fatalf("cache calls=%d", calls)
	}
	if _, err := db.Exec(`INSERT INTO feeds(url,title,owner_id,feed_type) VALUES('https://BLOG.example/feed/','Blog',$1,'rss')`, user); err != nil {
		t.Fatal(err)
	}
	if w := get(); w.Code != 200 || !strings.Contains(w.Body.String(), `"suggestion":null`) {
		t.Fatalf("already subscribed: %d %s", w.Code, w.Body.String())
	}
	if _, err := db.Exec(`UPDATE feeds SET feed_type='rss' WHERE id=$1`, feed); err != nil {
		t.Fatal(err)
	}
	if w := get(); w.Code != 200 || !strings.Contains(w.Body.String(), `"suggestion":null`) {
		t.Fatalf("ordinary article: %d %s", w.Code, w.Body.String())
	}
	if calls != 1 {
		t.Fatal("non-clip must not discover")
	}
}
