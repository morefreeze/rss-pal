package api_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/eink"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
)

const einkTestSecret = "test-secret-for-eink-endpoint"

func newEinkTestFixture(t *testing.T) (*gin.Engine, int, int, string, string, func()) {
	t.Helper()
	privDB, schema, cleanupSchema := testdb.NewWithSchema(t)
	appDB, cleanupApp := testdb.NewAsApp(t, schema)

	var userA, userB int
	const tokenA = "eink-static-token-user-a-0123456789abcdef"
	const tokenB = "eink-static-token-user-b-fedcba9876543210"
	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash, bookmarklet_token) VALUES ('eink_a', 'x', $1) RETURNING id`, tokenA).Scan(&userA); err != nil {
		t.Fatalf("seed userA: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash, bookmarklet_token) VALUES ('eink_b', 'y', $1) RETURNING id`, tokenB).Scan(&userB); err != nil {
		t.Fatalf("seed userB: %v", err)
	}

	var feedA int
	if err := privDB.QueryRow(`INSERT INTO feeds (url, title, owner_id) VALUES ('https://example.com/a.xml', '阮一峰的网络日志', $1) RETURNING id`, userA).Scan(&feedA); err != nil {
		t.Fatalf("seed feedA: %v", err)
	}

	baseTime := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	titles := []string{
		"Go 1.25 性能优化实战",
		"ESP32-C3 E-Ink Desk Calendar Design",
		"科技爱好者周刊第 399 期",
	}
	for i, title := range titles {
		if _, err := privDB.Exec(
			`INSERT INTO articles (feed_id, title, url, published_at, fetched_at) VALUES ($1, $2, $3, $4, $4)`,
			feedA, title, "https://example.com/a/"+string(rune('1'+i)), baseTime.Add(-time.Duration(i+1)*time.Hour),
		); err != nil {
			t.Fatalf("seed article %d: %v", i, err)
		}
	}

	articleRepo := repository.NewArticleRepository(appDB)
	handler := api.NewEinkHandler(articleRepo, einkTestSecret)
	handler.SetNow(func() time.Time { return baseTime })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(api.ResponseCompression())
	r.GET("/api/eink/rss.bin",
		api.PublicTokenMiddleware(appDB, handler.ResolveOwner),
		handler.GetRSSBitmap)

	cleanup := func() {
		cleanupApp()
		cleanupSchema()
	}
	return r, userA, userB, tokenA, tokenB, cleanup
}

func signEinkJWT(t *testing.T, secret string, userID int, ttl time.Duration) string {
	t.Helper()
	claims := api.Claims{
		UserID:   userID,
		Username: "eink_user",
		IsAdmin:  false,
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

func TestEinkRSSBitmap_AuthModesAndOutput(t *testing.T) {
	r, userA, _, tokenA, _, cleanup := newEinkTestFixture(t)
	defer cleanup()

	// 1. Static token via ?token=...
	req := httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin?token="+tokenA, nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("query token status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("Content-Type = %q, want application/octet-stream", ct)
	}
	if ce := w.Header().Get("Content-Encoding"); ce != "" {
		t.Fatalf("Content-Encoding = %q, want empty (raw uncompressed bitmap)", ce)
	}
	if got := w.Body.Len(); got != eink.BufferSize {
		t.Fatalf("body length = %d, want %d", got, eink.BufferSize)
	}
	if unread := w.Header().Get("X-Unread-Count"); unread != "3" {
		t.Fatalf("X-Unread-Count = %q, want 3", unread)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected non-empty ETag header")
	}
	queryBody := append([]byte(nil), w.Body.Bytes()...)

	// 2. Static token via Authorization: Bearer <static_token>
	req2 := httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin", nil)
	req2.Header.Set("Authorization", "Bearer "+tokenA)
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("bearer static token status = %d, want 200", w2.Code)
	}
	if !bytes.Equal(w2.Body.Bytes(), queryBody) {
		t.Fatalf("bearer static token body differed from query token body")
	}

	// 3. Standard JWT via Authorization: Bearer <jwt> (near expiry triggers X-New-Token)
	jwtNearExpiry := signEinkJWT(t, einkTestSecret, userA, 24*time.Hour)
	req3 := httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin", nil)
	req3.Header.Set("Authorization", "Bearer "+jwtNearExpiry)
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK {
		t.Fatalf("JWT status = %d, want 200", w3.Code)
	}
	if !bytes.Equal(w3.Body.Bytes(), queryBody) {
		t.Fatalf("JWT body differed from static token body")
	}
	if w3.Header().Get("X-New-Token") == "" {
		t.Fatalf("expected X-New-Token sliding renewal header for <3d JWT")
	}

	// 4. Conditional GET with ETag -> 304 Not Modified
	req4 := httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin?token="+tokenA, nil)
	req4.Header.Set("If-None-Match", etag)
	w4 := httptest.NewRecorder()
	r.ServeHTTP(w4, req4)
	if w4.Code != http.StatusNotModified {
		t.Fatalf("If-None-Match status = %d, want 304", w4.Code)
	}
	if w4.Body.Len() != 0 {
		t.Fatalf("304 body length = %d, want 0", w4.Body.Len())
	}
}

func TestEinkRSSBitmap_AuthFailures(t *testing.T) {
	r, userA, _, _, _, cleanup := newEinkTestFixture(t)
	defer cleanup()

	expiredJWT := signEinkJWT(t, einkTestSecret, userA, -time.Hour)
	wrongSecretJWT := signEinkJWT(t, "wrong-secret", userA, 24*time.Hour)

	cases := []struct {
		name   string
		target string
		auth   string
	}{
		{"missing credentials", "/api/eink/rss.bin", ""},
		{"invalid query token", "/api/eink/rss.bin?token=bogus", ""},
		{"invalid bearer token", "/api/eink/rss.bin", "Bearer bogus"},
		{"expired jwt", "/api/eink/rss.bin", "Bearer " + expiredJWT},
		{"wrong secret jwt", "/api/eink/rss.bin", "Bearer " + wrongSecretJWT},
		{"invalid query overrides valid header", "/api/eink/rss.bin?token=bogus", "Bearer " + signEinkJWT(t, einkTestSecret, userA, 5*24*time.Hour)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401", w.Code)
			}
		})
	}
}

func TestEinkRSSBitmap_RLSIsolationAndReadFallback(t *testing.T) {
	privDB, schema, cleanupSchema := testdb.NewWithSchema(t)
	defer cleanupSchema()
	appDB, cleanupApp := testdb.NewAsApp(t, schema)
	defer cleanupApp()

	var userA, userB int
	const tokenA = "rls-eink-token-a"
	const tokenB = "rls-eink-token-b"
	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash, bookmarklet_token) VALUES ('rls_a', 'x', $1) RETURNING id`, tokenA).Scan(&userA); err != nil {
		t.Fatalf("seed userA: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash, bookmarklet_token) VALUES ('rls_b', 'y', $1) RETURNING id`, tokenB).Scan(&userB); err != nil {
		t.Fatalf("seed userB: %v", err)
	}

	var feedA, articleA int
	if err := privDB.QueryRow(`INSERT INTO feeds (url, title, owner_id) VALUES ('https://a.example/rss', 'A Feed', $1) RETURNING id`, userA).Scan(&feedA); err != nil {
		t.Fatalf("seed feedA: %v", err)
	}
	baseTime := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	if err := privDB.QueryRow(`INSERT INTO articles (feed_id, title, url, published_at, fetched_at) VALUES ($1, 'Private Article A', 'https://a.example/1', $2, $2) RETURNING id`, feedA, baseTime.Add(-time.Hour)).Scan(&articleA); err != nil {
		t.Fatalf("seed articleA: %v", err)
	}

	handler := api.NewEinkHandler(repository.NewArticleRepository(appDB), einkTestSecret)
	handler.SetNow(func() time.Time { return baseTime })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/eink/rss.bin",
		api.PublicTokenMiddleware(appDB, handler.ResolveOwner),
		handler.GetRSSBitmap)

	// User B must NOT see User A's article under RLS.
	wB := httptest.NewRecorder()
	r.ServeHTTP(wB, httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin?token="+tokenB, nil))
	if wB.Code != http.StatusOK || wB.Body.Len() != eink.BufferSize {
		t.Fatalf("userB status=%d len=%d", wB.Code, wB.Body.Len())
	}
	if got := wB.Header().Get("X-Unread-Count"); got != "0" {
		t.Fatalf("userB X-Unread-Count = %q, want 0", got)
	}

	// Mark User A's sole article as read -> unread count drops to 0, but
	// fallback renders the latest read article (so bitmap differs from User B's empty screen).
	if _, err := privDB.Exec(`INSERT INTO reading_progress (user_id, article_id, scroll_position, is_completed) VALUES ($1, $2, 1.0, true)`, userA, articleA); err != nil {
		t.Fatalf("mark read: %v", err)
	}

	wA := httptest.NewRecorder()
	r.ServeHTTP(wA, httptest.NewRequest(http.MethodGet, "/api/eink/rss.bin?token="+tokenA, nil))
	if wA.Code != http.StatusOK || wA.Body.Len() != eink.BufferSize {
		t.Fatalf("userA fallback status=%d len=%d", wA.Code, wA.Body.Len())
	}
	if got := wA.Header().Get("X-Unread-Count"); got != "0" {
		t.Fatalf("userA fallback X-Unread-Count = %q, want 0", got)
	}
	if bytes.Equal(wA.Body.Bytes(), wB.Body.Bytes()) {
		t.Fatalf("expected userA fallback bitmap (with read article) to differ from userB empty screen")
	}
}
