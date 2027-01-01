package api

import (
	"bytes"
	"database/sql"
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
		// Mirror ArticleRepository.GetAll which omits TOASTed Content and SummaryDetailed.
		projected := a
		projected.Content = ""
		projected.SummaryDetailed = ""
		out = append(out, projected)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *stubEinkArticleStore) GetByID(id, userID int) (*model.Article, error) {
	for _, a := range s.articlesByUser[userID] {
		if a.ID == id {
			copyA := a
			return &copyA, nil
		}
	}
	return nil, sql.ErrNoRows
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

func TestEinkHandlerUnit_SelectionAndSummaryView(t *testing.T) {
	now := time.Date(2027, 1, 1, 9, 15, 0, 0, time.UTC)
	t1 := now.Add(-15 * time.Minute)
	t2 := now.Add(-2 * time.Hour)
	t3 := now.Add(-5 * time.Hour)
	store := &stubEinkArticleStore{
		unreadByUser: map[int]int{1: 3, 2: 0},
		articlesByUser: map[int][]model.Article{
			1: {
				{
					ID:           101,
					Title:        "Go 1.25 性能实测",
					FeedTitle:    "Go 博客",
					PublishedAt:  &t1,
					SummaryBrief: "• Go 1.25 显著降低 GC 停顿时间。\n• 容器场景下默认 GOMAXPROCS 自动感知 cgroup 配额。",
				},
				{
					ID:              102,
					Title:           "ESP32-C3 E-Ink Desk Calendar",
					FeedTitle:       "Hackaday",
					PublishedAt:     &t2,
					SummaryDetailed: "Detailed summary explaining how ESP32-C3 fetches 1-bit monochrome bitmaps over Wi-Fi.",
				},
				{
					ID:          103,
					Title:       "无摘要文章正文节选回退",
					FeedTitle:   "技术周刊",
					PublishedAt: &t3,
					Content:     "<p>这篇文章还没有生成 AI 摘要，应当回退展示清洗后的正文节选内容。</p>",
				},
			},
		},
	}
	const secret = "unit-test-eink-summary-secret"
	tokens := map[string]int{"tok_user": 1, "tok_empty": 2}
	r := newUnitEinkRouter(t, store, tokens, secret, now)

	get := func(path string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// Default omitted sel equals ?sel=0 (backward compatible).
	wDefault := get("/api/eink/rss.bin?token=tok_user", nil)
	wSel0 := get("/api/eink/rss.bin?token=tok_user&sel=0", nil)
	wSelNeg := get("/api/eink/rss.bin?token=tok_user&sel=-4", nil)
	wSelBad := get("/api/eink/rss.bin?token=tok_user&sel=abc", nil)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"default": wDefault, "sel=0": wSel0, "sel=-4": wSelNeg, "sel=abc": wSelBad,
	} {
		if w.Code != http.StatusOK || w.Body.Len() != eink.BufferSize || w.Header().Get("Content-Encoding") != "" {
			t.Fatalf("%s: status=%d len=%d enc=%q", name, w.Code, w.Body.Len(), w.Header().Get("Content-Encoding"))
		}
		if w.Header().Get("X-Eink-View") != "list" || w.Header().Get("X-Eink-Selected") != "0" {
			t.Fatalf("%s: view=%q sel=%q", name, w.Header().Get("X-Eink-View"), w.Header().Get("X-Eink-Selected"))
		}
		if !bytes.Equal(w.Body.Bytes(), wDefault.Body.Bytes()) {
			t.Fatalf("%s body differed from default sel=0", name)
		}
	}

	// ?sel=1 highlights second article and changes bitmap + ETag.
	wSel1 := get("/api/eink/rss.bin?token=tok_user&sel=1", nil)
	if wSel1.Code != http.StatusOK || wSel1.Body.Len() != eink.BufferSize {
		t.Fatalf("sel=1 status=%d len=%d", wSel1.Code, wSel1.Body.Len())
	}
	if wSel1.Header().Get("X-Eink-Selected") != "1" {
		t.Fatalf("sel=1 X-Eink-Selected=%q want 1", wSel1.Header().Get("X-Eink-Selected"))
	}
	if bytes.Equal(wSel1.Body.Bytes(), wDefault.Body.Bytes()) || wSel1.Header().Get("ETag") == wDefault.Header().Get("ETag") {
		t.Fatalf("expected sel=1 bitmap and ETag to differ from sel=0")
	}

	// ?sel=99 clamps to len-1 (index 2).
	wSel2 := get("/api/eink/rss.bin?token=tok_user&sel=2", nil)
	wSel99 := get("/api/eink/rss.bin?token=tok_user&sel=99", nil)
	if wSel99.Header().Get("X-Eink-Selected") != "2" || !bytes.Equal(wSel99.Body.Bytes(), wSel2.Body.Bytes()) {
		t.Fatalf("sel=99 did not clamp to sel=2: header=%q", wSel99.Header().Get("X-Eink-Selected"))
	}

	// ?view=summary&sel=0 renders AI summary detail bitmap (12,480 bytes, uncompressed).
	wSum0 := get("/api/eink/rss.bin?token=tok_user&view=summary&sel=0", nil)
	if wSum0.Code != http.StatusOK || wSum0.Body.Len() != eink.BufferSize || wSum0.Header().Get("Content-Encoding") != "" {
		t.Fatalf("summary sel=0: status=%d len=%d enc=%q", wSum0.Code, wSum0.Body.Len(), wSum0.Header().Get("Content-Encoding"))
	}
	if wSum0.Header().Get("X-Eink-View") != "summary" || wSum0.Header().Get("X-Eink-Selected") != "0" {
		t.Fatalf("summary sel=0 headers: view=%q sel=%q", wSum0.Header().Get("X-Eink-View"), wSum0.Header().Get("X-Eink-Selected"))
	}
	if bytes.Equal(wSum0.Body.Bytes(), wDefault.Body.Bytes()) {
		t.Fatalf("summary view bitmap must differ from list view")
	}

	// Conditional GET on summary view ETag returns 304 Not Modified.
	wSum0NotMod := get("/api/eink/rss.bin?token=tok_user&view=summary&sel=0", map[string]string{
		"If-None-Match": wSum0.Header().Get("ETag"),
	})
	if wSum0NotMod.Code != http.StatusNotModified || wSum0NotMod.Body.Len() != 0 {
		t.Fatalf("summary If-None-Match status=%d len=%d want 304/0", wSum0NotMod.Code, wSum0NotMod.Body.Len())
	}

	// ?view=summary&sel=1 (detailed summary via GetByID) and ?view=summary&sel=2 (content excerpt via GetByID)
	// must all render distinct 12,480-byte bitmaps, and ?sel=50 clamps to sel=2.
	wSum1 := get("/api/eink/rss.bin?token=tok_user&view=summary&sel=1", nil)
	wSum2 := get("/api/eink/rss.bin?token=tok_user&view=summary&sel=2", nil)
	wSumClamped := get("/api/eink/rss.bin?token=tok_user&view=summary&sel=50", nil)
	for name, w := range map[string]*httptest.ResponseRecorder{"sum1": wSum1, "sum2": wSum2, "sum50": wSumClamped} {
		if w.Code != http.StatusOK || w.Body.Len() != eink.BufferSize {
			t.Fatalf("%s status=%d len=%d", name, w.Code, w.Body.Len())
		}
	}
	if bytes.Equal(wSum0.Body.Bytes(), wSum1.Body.Bytes()) || bytes.Equal(wSum1.Body.Bytes(), wSum2.Body.Bytes()) {
		t.Fatalf("expected distinct summary bitmaps for sel=0, sel=1, sel=2")
	}
	if wSumClamped.Header().Get("X-Eink-Selected") != "2" || !bytes.Equal(wSumClamped.Body.Bytes(), wSum2.Body.Bytes()) {
		t.Fatalf("summary sel=50 did not clamp to sel=2")
	}

	// Empty user in summary view still returns valid 12,480-byte bitmap.
	wEmptySum := get("/api/eink/rss.bin?token=tok_empty&view=summary&sel=2", nil)
	if wEmptySum.Code != http.StatusOK || wEmptySum.Body.Len() != eink.BufferSize || wEmptySum.Header().Get("X-Eink-Selected") != "0" {
		t.Fatalf("empty summary: status=%d len=%d sel=%q", wEmptySum.Code, wEmptySum.Body.Len(), wEmptySum.Header().Get("X-Eink-Selected"))
	}

	// Unauthenticated summary request still returns 401.
	wUnauth := get("/api/eink/rss.bin?view=summary&sel=0", nil)
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth summary status=%d want 401", wUnauth.Code)
	}
}
