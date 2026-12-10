package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
)

// httpLeakFixture stages two users + a private feed/article owned by userA
// behind a real router (AuthMiddleware + RLSTxMiddleware in front) whose
// DB pool is bound to the rsspal_app role. RLS therefore actually
// enforces — the bypass DSN option used by testdb.New() is NOT inherited
// by NewAsApp.
type httpLeakFixture struct {
	privDB                 *sql.DB
	appDB                  *sql.DB
	router                 *gin.Engine
	cfg                    *config.Config
	userA, userB           int
	privateFeedA, articleA int
}

const httpTestJWTSecret = "test-secret-for-rls-http-leak"

func newHTTPLeakFixture(t *testing.T) (*httpLeakFixture, func()) {
	t.Helper()
	privDB, schema, cleanupSchema := testdb.NewWithSchema(t)
	appDB, cleanupApp := testdb.NewAsApp(t, schema)

	f := &httpLeakFixture{privDB: privDB, appDB: appDB}

	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash) VALUES ('a', 'x') RETURNING id`).Scan(&f.userA); err != nil {
		t.Fatalf("seed userA: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash) VALUES ('b', 'y') RETURNING id`).Scan(&f.userB); err != nil {
		t.Fatalf("seed userB: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO feeds (url, title, owner_id) VALUES ('http://a', 'A', $1) RETURNING id`, f.userA).Scan(&f.privateFeedA); err != nil {
		t.Fatalf("seed feedA: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO articles (feed_id, title, url, published_at) VALUES ($1, 'a1', 'http://a/1', NOW()) RETURNING id`, f.privateFeedA).Scan(&f.articleA); err != nil {
		t.Fatalf("seed articleA: %v", err)
	}

	cfg := &config.Config{JWT: config.JWTConfig{Secret: httpTestJWTSecret}}
	f.cfg = cfg

	// Build the minimal router under test. We wire only the endpoints in
	// scope; everything else would force pulling in summarizer/fetcher
	// machinery unrelated to RLS.
	feedRepo := repository.NewFeedRepository(appDB)
	articleRepo := repository.NewArticleRepository(appDB)
	progressRepo := repository.NewProgressRepository(appDB)
	prefRepo := repository.NewPreferenceRepository(appDB)
	hiddenRepo := repository.NewHiddenArticleRepository(appDB)
	articleUserTagRepo := repository.NewArticleUserTagRepository(appDB)

	feedHandler := api.NewFeedHandler(feedRepo, articleRepo, "")
	articleHandler := api.NewArticleHandler(
		articleRepo, articleUserTagRepo, progressRepo, prefRepo, hiddenRepo,
		nil, // summarizer — unused by GetByID/Hide
		nil, // contentFetcher — unused by GetByID/Hide
	)
	authHandler := api.NewAuthHandler(cfg, repository.NewUserRepository(appDB), repository.NewRefreshTokenRepository(appDB))

	gin.SetMode(gin.TestMode)
	r := gin.New()
	apiGroup := r.Group("/api")
	apiGroup.Use(api.ArticleImageCacheControl())
	apiGroup.Use(authHandler.AuthMiddleware())
	apiGroup.Use(api.RLSTxMiddleware(appDB))
	apiGroup.GET("/feeds/:id", feedHandler.GetByID)
	apiGroup.DELETE("/feeds/:id", feedHandler.Delete)
	apiGroup.GET("/articles/:id", articleHandler.GetByID)
	apiGroup.GET("/articles/:id/summaries", articleHandler.GetSummaries)
	apiGroup.POST("/articles/:id/hide", articleHandler.Hide)
	f.router = r

	return f, func() {
		cleanupApp()
		cleanupSchema()
	}
}

func signTestJWT(t *testing.T, secret string, userID int, isAdmin bool) string {
	t.Helper()
	claims := api.Claims{
		UserID:   userID,
		Username: "u",
		IsAdmin:  isAdmin,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	s, err := tok.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return s
}

func (f *httpLeakFixture) do(t *testing.T, method, path string, userID int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+signTestJWT(t, httpTestJWTSecret, userID, false))
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

// ----------------------------------------------------------------------------
// Each test: userA owns the resource. userB targets it by id and must see
// 404 (the row is invisible under RLS), not 200 + a leaked body nor 403
// (which would suggest the row was found and then access-rejected).
// ----------------------------------------------------------------------------

func TestRLSHTTP_FeedbackAnonymousAndCrossUserIsolation(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()
	dir := t.TempDir()
	h := api.NewFeedbackHandler(repository.NewFeedbackRepository(f.appDB), f.privDB, repository.NewAuthRateLimitRepository(f.appDB), nil, dir, nil)
	auth := api.NewAuthHandler(f.cfg, repository.NewUserRepository(f.appDB), nil)
	r := gin.New()
	g := r.Group("/api", api.ArticleImageCacheControl(), auth.AuthMiddleware())
	admin := g.Group("/admin/feedback", h.RequireAdmin)
	admin.GET("", h.ListAdmin)
	admin.GET("/:id/attachments/:attachment_id", h.GetAdminAttachment)
	u := g.Group("/feedback", api.RLSTxMiddleware(f.appDB))
	u.GET("", h.ListMine)
	u.GET("/:id/attachments/:attachment_id", h.GetAttachment)
	f.router = r
	var ownID int
	for _, owner := range []any{f.userA, f.userB, nil} {
		var id, aid int
		if err := f.privDB.QueryRow(`INSERT INTO user_feedback(user_id,category,content,admin_note) VALUES($1,'bug','body','private-note') RETURNING id`, owner).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if owner == f.userA {
			ownID = id
		}
		key := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png"
		if err := f.privDB.QueryRow(`INSERT INTO user_feedback_attachments(feedback_id,user_id,storage_key,content_type,size_bytes) VALUES($1,$2,$3,'image/png',3) RETURNING id`, id, owner, key).Scan(&aid); err != nil {
			t.Fatal(err)
		}
		parent := filepath.Join(dir, "feedback_attachments", fmt.Sprint(id))
		if err := os.MkdirAll(parent, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(parent, key), []byte("png"), 0600); err != nil {
			t.Fatal(err)
		}
		path := fmt.Sprintf("/api/feedback/%d/attachments/%d", id, aid)
		w := f.do(t, "GET", path, f.userA)
		want := 404
		if owner == f.userA {
			want = 200
		}
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Vary") != "Authorization" {
			t.Fatalf("owner=%v status=%d %s headers=%v", owner, w.Code, w.Body.String(), w.Header())
		}
		for _, p := range []string{path, strings.Replace(path, "/api/feedback/", "/api/admin/feedback/", 1)} {
			w = httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
			if w.Code != 401 || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Vary") != "Authorization" {
				t.Fatalf("preauth %d %v", w.Code, w.Header())
			}
		}
	}
	w := f.do(t, "GET", "/api/feedback", f.userA)
	var list struct {
		Items []struct {
			ID int `json:"id"`
		} `json:"items"`
		Total int `json:"total"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || list.Total != 1 || len(list.Items) != 1 || list.Items[0].ID != ownID {
		t.Fatalf("list %s %v", w.Body.String(), err)
	}
	if strings.Contains(w.Body.String(), "admin_note") || strings.Contains(w.Body.String(), "replied_by") {
		t.Fatal("private fields leaked")
	}
	// A cached admin JWT must not override current database membership.
	req := httptest.NewRequest("GET", "/api/admin/feedback", nil)
	req.Header.Set("Authorization", "Bearer "+signTestJWT(t, httpTestJWTSecret, f.userA, true))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatalf("JWT admin bypass %d", w.Code)
	}
}

func TestRLSHTTP_FeedGetByID_ScopedByOwner(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()

	// userA can see own feed.
	w := f.do(t, http.MethodGet, "/api/feeds/"+itoa(f.privateFeedA), f.userA)
	if w.Code != http.StatusOK {
		t.Fatalf("userA GET own feed: status %d, want 200; body=%s", w.Code, w.Body.String())
	}
	// userB cannot — must be 404.
	w = f.do(t, http.MethodGet, "/api/feeds/"+itoa(f.privateFeedA), f.userB)
	if w.Code != http.StatusNotFound {
		t.Errorf("userB GET userA's feed: status %d, want 404; body=%s", w.Code, w.Body.String())
	}
}

func TestRLSHTTP_FeedDelete_ScopedByOwner(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()

	// userB cannot delete userA's feed: GetByID inside Delete must 404.
	w := f.do(t, http.MethodDelete, "/api/feeds/"+itoa(f.privateFeedA), f.userB)
	if w.Code != http.StatusNotFound {
		t.Errorf("userB DELETE userA's feed: status %d, want 404; body=%s", w.Code, w.Body.String())
	}

	// Confirm the row still exists (priv check — RLS bypassed).
	var n int
	if err := f.privDB.QueryRow(`SELECT COUNT(*) FROM feeds WHERE id = $1`, f.privateFeedA).Scan(&n); err != nil {
		t.Fatalf("post-check count: %v", err)
	}
	if n != 1 {
		t.Errorf("userA feed was deleted despite RLS isolation; remaining count=%d", n)
	}
}

func TestRLSHTTP_ArticleGetByID_ScopedByFeedOwner(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()

	// userA sees own article.
	w := f.do(t, http.MethodGet, "/api/articles/"+itoa(f.articleA), f.userA)
	if w.Code != http.StatusOK {
		t.Fatalf("userA GET own article: status %d, want 200; body=%s", w.Code, w.Body.String())
	}
	// userB cannot see it.
	w = f.do(t, http.MethodGet, "/api/articles/"+itoa(f.articleA), f.userB)
	if w.Code != http.StatusNotFound {
		t.Errorf("userB GET userA's article: status %d, want 404; body=%s", w.Code, w.Body.String())
	}
}

func TestArticleGetByID_HiddenLinkSetChildRemainsFetched(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()

	if _, err := f.privDB.Exec(`UPDATE articles SET links_extendable = TRUE WHERE id = $1`, f.articleA); err != nil {
		t.Fatalf("enable link set: %v", err)
	}
	var childID int
	const childURL = "https://hidden.example/article"
	if err := f.privDB.QueryRow(`
		INSERT INTO articles (feed_id, title, url, published_at, parent_article_id)
		VALUES ($1, 'hidden child', $2, NOW(), $3)
		RETURNING id
	`, f.privateFeedA, childURL, f.articleA).Scan(&childID); err != nil {
		t.Fatalf("seed link-set child: %v", err)
	}
	if _, err := f.privDB.Exec(`INSERT INTO hidden_articles (user_id, article_id) VALUES ($1, $2)`, f.userA, childID); err != nil {
		t.Fatalf("hide link-set child: %v", err)
	}

	w := f.do(t, http.MethodGet, "/api/articles/"+itoa(f.articleA), f.userA)
	if w.Code != http.StatusOK {
		t.Fatalf("GET link-set parent: status %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var response struct {
		Children        []json.RawMessage `json:"children"`
		FetchedLinkURLs []string          `json:"fetched_link_urls"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode article detail: %v", err)
	}
	if len(response.Children) != 0 {
		t.Fatalf("hidden child leaked into visible children: %s", w.Body.String())
	}
	if len(response.FetchedLinkURLs) != 1 || response.FetchedLinkURLs[0] != childURL {
		t.Fatalf("fetched_link_urls = %#v, want [%q]", response.FetchedLinkURLs, childURL)
	}
}

func TestRLSHTTP_ArticleHide_ScopedByFeedOwner(t *testing.T) {
	f, cleanup := newHTTPLeakFixture(t)
	defer cleanup()

	// userB tries to hide userA's article — RLS hides the article from
	// userB's view so Hide's existence check 404s before any hidden_articles
	// row is written.
	w := f.do(t, http.MethodPost, "/api/articles/"+itoa(f.articleA)+"/hide", f.userB)
	if w.Code != http.StatusNotFound {
		t.Errorf("userB POST hide userA's article: status %d, want 404; body=%s", w.Code, w.Body.String())
	}

	// Confirm no hidden_articles row was written for userB.
	ctx := context.Background()
	var n int
	if err := f.privDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM hidden_articles WHERE article_id = $1 AND user_id = $2`, f.articleA, f.userB).Scan(&n); err != nil {
		t.Fatalf("count hidden: %v", err)
	}
	if n != 0 {
		t.Errorf("userB created hidden_articles row for userA's article (count=%d)", n)
	}
}

// itoa is a tiny local helper so we don't pull strconv just for two callsites.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
