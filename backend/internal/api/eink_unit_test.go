package api

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/eink"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
)

type stubEinkArticleStore struct {
	unreadByUser   map[int]int
	articlesByUser map[int][]model.Article
}

func (s *stubEinkArticleStore) GetUnreadCount(userID int) (int, error) {
	return s.unreadByUser[userID], nil
}

func (s *stubEinkArticleStore) GetAll(limit, offset int, feedID *int, unreadOnly bool, savedOnly bool, userID int, tagID *int, untagged bool, sort repository.SortMode, dir repository.SortDir) ([]model.Article, error) {
	var out []model.Article
	for _, a := range s.articlesByUser[userID] {
		if unreadOnly && a.IsRead {
			continue
		}
		out = append(out, a)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *stubEinkArticleStore) WithCtx(c ctxkey.CtxGetter) einkArticleStore {
	return s
}

func newUnitEinkRouter(t *testing.T, store *stubEinkArticleStore, tokens map[string]int, secret string, now time.Time) *gin.Engine {
	t.Helper()
	h := &EinkHandler{
		articleRepo: store,
		jwtSecret:   secret,
		renderer:    eink.NewRenderer(),
		now:         func() time.Time { return now },
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(ResponseCompression())
	r.GET("/api/eink/rss.bin", func(c *gin.Context) {
		uid, err := h.resolveOwnerWithLookup(c, func(tok string) (int, error) {
			if id, ok := tokens[tok]; ok {
				return id, nil
			}
			return 0, ErrPublicTokenInvalid
		})
		if err != nil {
			if errors.Is(err, ErrPublicTokenInvalid) {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
				return
			}
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "resolve"})
			return
		}
		c.Set("userID", uid)
		c.Next()
	}, h.GetRSSBitmap)
	return r
}

func signUnitJWT(t *testing.T, secret string, uid int, ttl time.Duration) string {
	t.Helper()
	claims := Claims{
		UserID:   uid,
		Username: "fred",
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(ttl)),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return tok
}

func TestEinkHandlerUnit_AuthBitmapETagAndFallback(t *testing.T) {
	now := time.Date(2027, 1, 1, 9, 15, 0, 0, time.UTC)
	t1 := now.Add(-15 * time.Minute)
	t2 := now.Add(-2 * time.Hour)
	store := &stubEinkArticleStore{
		unreadByUser: map[int]int{1: 2, 2: 0},
		articlesByUser: map[int][]model.Article{
			1: {
				{ID: 1, Title: "Go 1.25 性能实测", FeedTitle: "Go 博客", PublishedAt: &t1, IsRead: false},
				{ID: 2, Title: "ESP32-C3 E-Ink Desk Calendar", FeedTitle: "Hackaday", PublishedAt: &t2, IsRead: false},
			},
			2: {
				{ID: 3, Title: "已读历史文章回退测试", FeedTitle: "测试源", PublishedAt: &t1, IsRead: true},
			},
		},
	}
	const secret = "unit-test-jwt-secret"
	tokens := map[string]int{"tok_fred_static": 1, "tok_fallback_user": 2, "tok_empty_user": 3}
	r := newUnitEinkRouter(t, store, tokens, secret, now)

	// 1. Query ?token= with Accept-Encoding: gzip (must stay raw uncompressed 12,480 bytes)
	req := httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin?token=tok_fred_static", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("?token= status=%d want 200", w.Code)
	}
	if w.Header().Get("Content-Type") != "application/octet-stream" {
		t.Fatalf("Content-Type=%q want application/octet-stream", w.Header().Get("Content-Type"))
	}
	if w.Header().Get("Content-Encoding") != "" {
		t.Fatalf("Content-Encoding=%q want empty", w.Header().Get("Content-Encoding"))
	}
	if w.Body.Len() != eink.BufferSize {
		t.Fatalf("len=%d want %d", w.Body.Len(), eink.BufferSize)
	}
	if w.Header().Get("X-Unread-Count") != "2" {
		t.Fatalf("X-Unread-Count=%q want 2", w.Header().Get("X-Unread-Count"))
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("missing ETag")
	}
	baseline := append([]byte(nil), w.Body.Bytes()...)

	// 2. Static token via Authorization: Bearer
	req2 := httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin", nil)
	req2.Header.Set("Authorization", "Bearer tok_fred_static")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK || !bytes.Equal(w2.Body.Bytes(), baseline) {
		t.Fatalf("bearer static token mismatch: status=%d len=%d", w2.Code, w2.Body.Len())
	}

	// 3. Standard JWT via Authorization: Bearer (with sliding X-New-Token renewal)
	jwtTok := signUnitJWT(t, secret, 1, 24*time.Hour)
	req3 := httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin", nil)
	req3.Header.Set("Authorization", "Bearer "+jwtTok)
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK || !bytes.Equal(w3.Body.Bytes(), baseline) {
		t.Fatalf("JWT mismatch: status=%d len=%d", w3.Code, w3.Body.Len())
	}
	if w3.Header().Get("X-New-Token") == "" {
		t.Fatalf("expected X-New-Token header for near-expiry JWT")
	}

	// 4. Conditional GET with ETag -> 304 Not Modified
	req4 := httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin?token=tok_fred_static", nil)
	req4.Header.Set("If-None-Match", etag)
	w4 := httptest.NewRecorder()
	r.ServeHTTP(w4, req4)
	if w4.Code != http.StatusNotModified || w4.Body.Len() != 0 {
		t.Fatalf("If-None-Match status=%d len=%d want 304/0", w4.Code, w4.Body.Len())
	}

	// 5. Fallback to latest read articles when unread == 0 (differs from empty user 3)
	wFallback := httptest.NewRecorder()
	r.ServeHTTP(wFallback, httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin?token=tok_fallback_user", nil))
	wEmpty := httptest.NewRecorder()
	r.ServeHTTP(wEmpty, httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin?token=tok_empty_user", nil))
	if wFallback.Code != http.StatusOK || wFallback.Body.Len() != eink.BufferSize {
		t.Fatalf("fallback status=%d len=%d", wFallback.Code, wFallback.Body.Len())
	}
	if wEmpty.Code != http.StatusOK || wEmpty.Body.Len() != eink.BufferSize {
		t.Fatalf("empty status=%d len=%d", wEmpty.Code, wEmpty.Body.Len())
	}
	if bytes.Equal(wFallback.Body.Bytes(), wEmpty.Body.Bytes()) {
		t.Fatalf("expected fallback read-article bitmap to differ from empty screen")
	}

	// 6. Invalid / missing / expired auth -> 401
	badCases := []struct {
		name   string
		target string
		auth   string
	}{
		{"missing", "/api/eink/rss.bin", ""},
		{"bad query", "/api/eink/rss.bin?token=nope", ""},
		{"bad bearer", "/api/eink/rss.bin", "Bearer nope"},
		{"expired jwt", "/api/eink/rss.bin", "Bearer " + signUnitJWT(t, secret, 1, -time.Hour)},
		{"wrong secret jwt", "/api/eink/rss.bin", "Bearer " + signUnitJWT(t, "other", 1, 24*time.Hour)},
		{"bad query beats valid header", "/api/eink/rss.bin?token=nope", "Bearer " + jwtTok},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status=%d want 401", w.Code)
			}
		})
	}
}
