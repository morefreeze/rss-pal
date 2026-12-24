package api_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/api"
	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/sharetoken"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v4"
)

var shareAPINow = time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC)

const shareAPIShortOrigin = "https://short.example.test"

type shareAPIFixture struct {
	privDB   *sql.DB
	appDB    *sql.DB
	router   *gin.Engine
	signer   *sharetoken.Signer
	now      time.Time
	article  int
	userA    int
	userB    int
	imageDir string
}

func newShareAPIFixture(t *testing.T) *shareAPIFixture {
	return newShareAPIFixtureWithOptions(t, api.ShareHandlerOptions{})
}

func newShareAPIFixtureWithOptions(t *testing.T, options api.ShareHandlerOptions) *shareAPIFixture {
	t.Helper()
	privDB, schema, cleanupSchema := testdb.NewWithSchema(t)
	appDB, cleanupApp := testdb.NewAsApp(t, schema)
	t.Cleanup(func() {
		cleanupApp()
		cleanupSchema()
	})

	f := &shareAPIFixture{privDB: privDB, appDB: appDB, now: shareAPINow}
	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash) VALUES ('share-a', 'x') RETURNING id`).Scan(&f.userA); err != nil {
		t.Fatalf("seed user A: %v", err)
	}
	if err := privDB.QueryRow(`INSERT INTO users (username, password_hash) VALUES ('share-b', 'x') RETURNING id`).Scan(&f.userB); err != nil {
		t.Fatalf("seed user B: %v", err)
	}
	var feedID int
	if err := privDB.QueryRow(`INSERT INTO feeds (url, title, owner_id) VALUES ('https://feed.example/rss?token=feed-secret', 'Share Feed', $1) RETURNING id`, f.userA).Scan(&feedID); err != nil {
		t.Fatalf("seed feed: %v", err)
	}
	if err := privDB.QueryRow(`
		INSERT INTO articles (feed_id, title, url, content, published_at, processing_state, editor_note)
		VALUES ($1, 'Ready Article', 'https://article.example/public-post', 'shareable body', $2, 'ready', 'editor-note-secret')
		RETURNING id`, feedID, shareAPINow.Add(-time.Hour)).Scan(&f.article); err != nil {
		t.Fatalf("seed article: %v", err)
	}

	cfg := &config.Config{JWT: config.JWTConfig{Secret: "share-api-jwt-secret"}}
	auth := api.NewAuthHandler(cfg, repository.NewUserRepository(appDB), repository.NewRefreshTokenRepository(appDB))
	signer, err := sharetoken.NewSigner("0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	f.signer = signer
	f.imageDir = t.TempDir()
	images := api.NewArticleImageHandler(f.imageDir, func(*gin.Context, int) (bool, error) { return true, nil })
	options.Now = func() time.Time { return f.now }
	options.ShortOrigin = shareAPIShortOrigin
	handler := api.NewShareHandler(repository.NewShareRepository(appDB), repository.NewArticleRepository(appDB), signer, images, &options)

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/internal/share-page/long/:token", handler.GetLongHTML)
	router.GET("/internal/share-page/short/:shortCode", handler.GetShortHTML)
	router.GET("/api/share/:token", handler.GetPublic)
	router.GET("/api/share/:token/assets/:asset", handler.GetAsset)
	router.GET("/api/s/:short_code", handler.GetShortPublic)
	router.GET("/api/s/:short_code/assets/:asset", handler.GetShortAsset)
	group := router.Group("/api")
	group.Use(auth.AuthMiddleware())
	group.Use(api.RLSTxMiddleware(appDB))
	group.POST("/articles/:id/shares", handler.Create)
	group.GET("/articles/:id/shares", handler.List)
	group.DELETE("/articles/:id/shares/:share_id", handler.Revoke)
	f.router = router
	return f
}

func (f *shareAPIFixture) publicRequest(method, path string) *httptest.ResponseRecorder {
	return f.publicRequestWithHeaders(method, path, nil)
}

func (f *shareAPIFixture) publicRequestWithHeaders(method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

func (f *shareAPIFixture) request(t *testing.T, method, path string, userID int, body string) *httptest.ResponseRecorder {
	t.Helper()
	claims := api.Claims{
		UserID: userID,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			IssuedAt:  jwt.NewNumericDate(time.Now().Add(-time.Minute)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte("share-api-jwt-secret"))
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+signed)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	return w
}

type shareAPIResponse struct {
	ID        string     `json:"id"`
	URL       string     `json:"url"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Status    string     `json:"status"`
	Legacy    bool       `json:"legacy"`
}

func (f *shareAPIFixture) articlePath(suffix string) string {
	return "/api/articles/" + strconv.Itoa(f.article) + suffix
}

func (f *shareAPIFixture) setArticleState(t *testing.T, state, content string) {
	t.Helper()
	if _, err := f.privDB.Exec(`UPDATE articles SET processing_state = $1, content = $2 WHERE id = $3`, state, content, f.article); err != nil {
		t.Fatalf("set article state: %v", err)
	}
}

func (f *shareAPIFixture) createShare(t *testing.T, userID int, body string) shareAPIResponse {
	t.Helper()
	w := f.request(t, http.MethodPost, f.articlePath("/shares"), userID, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("create share status=%d body=%s", w.Code, w.Body.String())
	}
	assertShareResponseKeys(t, w.Body.Bytes())
	var response shareAPIResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode share: %v", err)
	}
	if response.ID == "" || response.URL == "" || response.Status != "active" || response.CreatedAt.IsZero() {
		t.Fatalf("invalid create response: %+v", response)
	}
	shortCode := strings.TrimPrefix(response.URL, shareAPIShortOrigin+"/")
	if response.URL != shareAPIShortOrigin+"/"+shortCode || !sharetoken.IsValidShortCode(shortCode) {
		t.Fatalf("short URL mismatch: id=%q url=%q code=%q", response.ID, response.URL, shortCode)
	}
	return response
}

func (f *shareAPIFixture) longToken(share shareAPIResponse) string {
	return f.signer.Sign(share.ID)
}

func (f *shareAPIFixture) shortCode(t *testing.T, share shareAPIResponse) string {
	t.Helper()
	code := strings.TrimPrefix(share.URL, shareAPIShortOrigin+"/")
	if share.URL != shareAPIShortOrigin+"/"+code || !sharetoken.IsValidShortCode(code) {
		t.Fatalf("invalid short share URL %q", share.URL)
	}
	return code
}

func assertShareResponseKeys(t *testing.T, raw []byte) {
	t.Helper()
	var got map[string]json.RawMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode response keys: %v", err)
	}
	want := map[string]bool{
		"id": true, "url": true, "created_at": true, "expires_at": true,
		"status": true, "legacy": true,
	}
	if len(got) != len(want) {
		t.Fatalf("response keys=%v, want exactly id,url,created_at,expires_at,status,legacy", got)
	}
	for key := range got {
		if !want[key] {
			t.Fatalf("response exposes forbidden key %q: %s", key, raw)
		}
	}
}

func assertNoPrivateJSONKeys(t *testing.T, raw []byte) {
	t.Helper()
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode public JSON: %v", err)
	}
	forbidden := map[string]struct{}{}
	for _, key := range []string{
		"created_by", "user_id", "feed_id", "editor_note", "processing_error", "is_read", "manual_tags",
		"toc_state", "toc_generation", "toc_attempts", "toc_attempted_at", "toc_lease_until",
		"source_chars", "block_count", "generated_at", "schema",
	} {
		forbidden[key] = struct{}{}
	}
	var walk func(any, string)
	walk = func(value any, path string) {
		switch value := value.(type) {
		case map[string]any:
			for key, child := range value {
				if _, private := forbidden[key]; private {
					t.Errorf("public JSON exposes private key %q at %s", key, path)
				}
				walk(child, path+"."+key)
			}
		case []any:
			for i, child := range value {
				walk(child, fmt.Sprintf("%s[%d]", path, i))
			}
		}
	}
	walk(decoded, "$")
}

func assertPublicSecurityHeaders(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	for key, want := range map[string]string{
		"Cache-Control":          "no-store",
		"Referrer-Policy":        "no-referrer",
		"X-Content-Type-Options": "nosniff",
	} {
		if got := w.Header().Get(key); got != want {
			t.Errorf("%s=%q, want %q", key, got, want)
		}
	}
}

func assertShareUnavailable(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusNotFound || w.Body.String() != `{"error":"share unavailable"}` {
		t.Fatalf("status=%d body=%q, want generic 404", w.Code, w.Body.String())
	}
	assertPublicSecurityHeaders(t, w)
}

func assertShareInternalError(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusInternalServerError || w.Body.String() != `{"error":"internal server error"}` {
		t.Fatalf("status=%d body=%q, want generic 500", w.Code, w.Body.String())
	}
	assertPublicSecurityHeaders(t, w)
}

func (f *shareAPIFixture) seedShortCode(t *testing.T, publicID, shortCode string) {
	t.Helper()
	snapshot := fmt.Sprintf(
		`{"title":"seed","url":"https://article.example/seed","content":"seed","snapshotted_at":%q}`,
		f.now.Format(time.RFC3339Nano),
	)
	if _, err := f.privDB.Exec(`
		INSERT INTO article_shares (
			public_id, short_code, article_id, created_by, snapshot_version, snapshot, created_at
		) VALUES ($1, $2, $3, $4, 1, $5, $6)`, publicID, shortCode, f.article, f.userA, snapshot, f.now); err != nil {
		t.Fatalf("seed short code %q: %v", shortCode, err)
	}
}

func TestShortShareCreateReturnsAbsoluteURL(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	code := f.shortCode(t, share)
	if share.URL != shareAPIShortOrigin+"/"+code || len(code) != sharetoken.ShortCodeLength {
		t.Fatalf("share URL=%q code=%q", share.URL, code)
	}
}

func TestShortShareReturnsSnapshotAndAssetWithoutRedirect(t *testing.T) {
	f := newShareAPIFixture(t)
	local := fmt.Sprintf("/api/articles/%d/images/0.png", f.article)
	attack := "https://attacker.example/collect?next=" + local
	f.setArticleState(t, "ready", `<img src="`+local+`"><img src="`+attack+`">`)
	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	code := f.shortCode(t, share)
	f.setArticleState(t, "ready", "mutated article body")

	dir := filepath.Join(f.imageDir, "article_images", strconv.Itoa(f.article))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	wantAsset := []byte("short-shared-png")
	if err := os.WriteFile(filepath.Join(dir, "0.png"), wantAsset, 0o644); err != nil {
		t.Fatal(err)
	}

	page := f.publicRequest(http.MethodGet, "/api/s/"+code)
	if page.Code != http.StatusOK || page.Header().Get("Location") != "" {
		t.Fatalf("page status=%d Location=%q body=%s", page.Code, page.Header().Get("Location"), page.Body.String())
	}
	assertPublicSecurityHeaders(t, page)
	var snapshot struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(page.Body.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	wantRewritten := "/api/s/" + code + "/assets/0.png"
	if !strings.Contains(snapshot.Content, wantRewritten) || strings.Contains(snapshot.Content, "mutated article body") {
		t.Fatalf("short page did not return rewritten snapshot: %s", snapshot.Content)
	}
	if !strings.Contains(snapshot.Content, attack) || strings.Contains(snapshot.Content, "https://attacker.example/api/s/") {
		t.Fatalf("external URL was rewritten with short code: %s", snapshot.Content)
	}

	asset := f.publicRequest(http.MethodGet, "/api/s/"+code+"/assets/0.png")
	if asset.Code != http.StatusOK || asset.Header().Get("Location") != "" || !bytes.Equal(asset.Body.Bytes(), wantAsset) {
		t.Fatalf("asset status=%d Location=%q body=%q", asset.Code, asset.Header().Get("Location"), asset.Body.Bytes())
	}
	assertPublicSecurityHeaders(t, asset)
}

func TestShortShareRejectsInvalidCodesBeforeDatabaseAccess(t *testing.T) {
	f := newShareAPIFixture(t)
	if _, err := f.privDB.Exec(`DROP TABLE article_shares`); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"short", "Invalid_Code", "1234567890123"} {
		t.Run(code, func(t *testing.T) {
			assertShareUnavailable(t, f.publicRequest(http.MethodGet, "/api/s/"+code))
			assertShareUnavailable(t, f.publicRequest(http.MethodGet, "/api/s/"+code+"/assets/0.png"))
		})
	}
}

func TestShortShareDatabaseFailureIsInternalError(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	code := f.shortCode(t, share)
	if _, err := f.privDB.Exec(`DROP TABLE article_shares`); err != nil {
		t.Fatal(err)
	}
	assertShareInternalError(t, f.publicRequest(http.MethodGet, "/api/s/"+code))
	assertShareInternalError(t, f.publicRequest(http.MethodGet, "/api/s/"+code+"/assets/0.png"))
}

func TestShortShareUnavailableIsUniform(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*testing.T, *shareAPIFixture) string
	}{
		{
			name: "missing",
			prepare: func(_ *testing.T, _ *shareAPIFixture) string {
				return "MissingCode1"
			},
		},
		{
			name: "revoked",
			prepare: func(t *testing.T, f *shareAPIFixture) string {
				share := f.createShare(t, f.userA, `{"expires_at":null}`)
				if got := f.request(t, http.MethodDelete, f.articlePath("/shares/"+share.ID), f.userA, ""); got.Code != http.StatusOK {
					t.Fatalf("revoke status=%d body=%s", got.Code, got.Body.String())
				}
				return f.shortCode(t, share)
			},
		},
		{
			name: "exact expiry",
			prepare: func(t *testing.T, f *shareAPIFixture) string {
				share := f.createShare(t, f.userA, `{"expires_at":"2026-09-08T12:00:01Z"}`)
				f.now = shareAPINow.Add(time.Second)
				return f.shortCode(t, share)
			},
		},
		{
			name: "article deleted",
			prepare: func(t *testing.T, f *shareAPIFixture) string {
				share := f.createShare(t, f.userA, `{"expires_at":null}`)
				if _, err := f.privDB.Exec(`DELETE FROM articles WHERE id = $1`, f.article); err != nil {
					t.Fatal(err)
				}
				return f.shortCode(t, share)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newShareAPIFixture(t)
			assertShareUnavailable(t, f.publicRequest(http.MethodGet, "/api/s/"+tt.prepare(t, f)))
		})
	}
}

func TestCreateShareRetriesShortCodeCollisionWithOneSnapshot(t *testing.T) {
	publicCalls := 0
	shortCalls := 0
	publicIDs := []string{fmt.Sprintf("%032x", 1), fmt.Sprintf("%032x", 2)}
	shortCodes := []string{"Collision001", "UniqueCode01"}
	f := newShareAPIFixtureWithOptions(t, api.ShareHandlerOptions{
		NewPublicID: func() (string, error) {
			value := publicIDs[publicCalls]
			publicCalls++
			return value, nil
		},
		NewShortCode: func() (string, error) {
			value := shortCodes[shortCalls]
			shortCalls++
			return value, nil
		},
	})
	f.seedShortCode(t, strings.Repeat("f", 32), shortCodes[0])

	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	if share.ID != publicIDs[1] || share.URL != shareAPIShortOrigin+"/"+shortCodes[1] {
		t.Fatalf("created share=%+v", share)
	}
	if publicCalls != 2 || shortCalls != 2 {
		t.Fatalf("generator calls public=%d short=%d, want 2 each", publicCalls, shortCalls)
	}
	var snapshottedAt time.Time
	if err := f.privDB.QueryRow(`SELECT (snapshot->>'snapshotted_at')::timestamptz FROM article_shares WHERE public_id = $1`, share.ID).Scan(&snapshottedAt); err != nil {
		t.Fatal(err)
	}
	if !snapshottedAt.Equal(shareAPINow) {
		t.Fatalf("snapshotted_at=%s want=%s", snapshottedAt, shareAPINow)
	}
}

func TestCreateShareStopsAfterFiveCollisions(t *testing.T) {
	var logs bytes.Buffer
	originalLogWriter := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(originalLogWriter) })

	publicCalls := 0
	shortCalls := 0
	f := newShareAPIFixtureWithOptions(t, api.ShareHandlerOptions{
		NewPublicID: func() (string, error) {
			publicCalls++
			return fmt.Sprintf("%032x", publicCalls), nil
		},
		NewShortCode: func() (string, error) {
			shortCalls++
			return "Collision001", nil
		},
	})
	f.seedShortCode(t, strings.Repeat("f", 32), "Collision001")

	w := f.request(t, http.MethodPost, f.articlePath("/shares"), f.userA, `{"expires_at":null}`)
	if w.Code != http.StatusInternalServerError || w.Body.String() != `{"error":"internal server error"}` {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if publicCalls != 5 || shortCalls != 5 {
		t.Fatalf("generator calls public=%d short=%d, want 5 each", publicCalls, shortCalls)
	}
	if !strings.Contains(logs.String(), "share identifier collision retry limit exceeded") {
		t.Fatalf("collision exhaustion log=%q, want identifier-neutral message", logs.String())
	}
	if strings.Contains(logs.String(), "share ID collision retry limit exceeded") {
		t.Fatalf("collision exhaustion log misidentifies the conflicting key: %q", logs.String())
	}
	var count int
	if err := f.privDB.QueryRow(`SELECT count(*) FROM article_shares`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("share count=%d err=%v, want seed row only", count, err)
	}
}

func TestCreateShareGeneratorErrorsAreInternal(t *testing.T) {
	wantErr := errors.New("random source unavailable")
	tests := []struct {
		name    string
		options api.ShareHandlerOptions
	}{
		{
			name: "public id",
			options: api.ShareHandlerOptions{NewPublicID: func() (string, error) {
				return "", wantErr
			}},
		},
		{
			name: "short code",
			options: api.ShareHandlerOptions{
				NewPublicID: func() (string, error) { return fmt.Sprintf("%032x", 1), nil },
				NewShortCode: func() (string, error) {
					return "", wantErr
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newShareAPIFixtureWithOptions(t, tt.options)
			w := f.request(t, http.MethodPost, f.articlePath("/shares"), f.userA, `{"expires_at":null}`)
			if w.Code != http.StatusInternalServerError || w.Body.String() != `{"error":"internal server error"}` {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
}

func TestHistoricalShareWithoutShortCodeFallsBackToSignedURL(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	if _, err := f.privDB.Exec(`UPDATE article_shares SET short_code = NULL WHERE public_id = $1`, share.ID); err != nil {
		t.Fatal(err)
	}

	w := f.request(t, http.MethodGet, f.articlePath("/shares"), f.userA, "")
	if w.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
	var rows []shareAPIResponse
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("list rows=%+v err=%v", rows, err)
	}
	if !strings.HasPrefix(rows[0].URL, "/share/v1_") {
		t.Fatalf("historical URL=%q, want signed long URL", rows[0].URL)
	}
	token := strings.TrimPrefix(rows[0].URL, "/share/")
	publicID, legacy, err := f.signer.Parse(token)
	if err != nil || legacy || publicID != share.ID {
		t.Fatalf("parse historical URL id=%q legacy=%v err=%v", publicID, legacy, err)
	}
	if got := f.publicRequest(http.MethodGet, "/api/share/"+token); got.Code != http.StatusOK {
		t.Fatalf("historical share status=%d body=%s", got.Code, got.Body.String())
	}
}

func TestPublicShareReturnsImmutableSnapshotAndRewritesOnlyExactAssets(t *testing.T) {
	f := newShareAPIFixture(t)
	localPNG := fmt.Sprintf("/api/articles/%d/images/0.png", f.article)
	localJPEG := fmt.Sprintf("/api/articles/%d/images/9.jpeg", f.article)
	mismatched := fmt.Sprintf("/api/articles/%d/images/7.png", f.article+1)
	attack := "https://attacker.example/collect?x=" + localPNG
	content := `<p>snapshot text may mention feed_id and editor_note without defining JSON keys</p><img src="` + localPNG + `"><img alt="x" src='` + localJPEG + `'>` +
		`![valid](` + localPNG + `)` +
		`![attack](` + attack + `)` +
		`[ordinary link](` + localPNG + `)` +
		"`" + localPNG + "`\n```md\n![code](" + localPNG + ")\n```\n" +
		`plain ` + localPNG + ` mismatch <img src="` + mismatched + `">` +
		`<img src="https://cdn.example/x.png"><code>/api/articles/123/images/2.gif</code>` +
		`<code>/prefix/api/articles/123/images/3.jpg</code><code>` + localPNG + `?x=1</code>`
	f.setArticleState(t, "ready", content)
	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	token := f.longToken(share)
	f.setArticleState(t, "ready", "mutated article body")

	w := f.publicRequest(http.MethodGet, "/api/share/"+token)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	assertPublicSecurityHeaders(t, w)
	assertNoPrivateJSONKeys(t, w.Body.Bytes())
	var got map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode public response: %v", err)
	}
	wantKeys := map[string]bool{
		"title": true, "url": true, "feed_title": true, "published_at": true,
		"content": true, "snapshotted_at": true,
	}
	for key := range got {
		switch key {
		case "title", "url", "feed_title", "published_at", "word_count", "reading_minutes",
			"summary_brief", "summary_detailed", "content", "media_url", "media_type",
			"media_duration_seconds", "image_dimensions", "snapshotted_at", "registration_allowed", "sharer_name", "toc":
		default:
			t.Fatalf("public response exposed forbidden key %q: %s", key, w.Body.String())
		}
	}
	for key := range wantKeys {
		if _, ok := got[key]; !ok {
			t.Fatalf("public response missing key %q: %s", key, w.Body.String())
		}
	}
	var articleURL string
	if err := json.Unmarshal(got["url"], &articleURL); err != nil {
		t.Fatal(err)
	}
	if articleURL != "https://article.example/public-post" {
		t.Fatalf("public article url=%q", articleURL)
	}
	for _, secret := range []string{"https://feed.example/rss?token=feed-secret", "feed-secret", "editor-note-secret"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("public response leaked private value %q", secret)
		}
	}
	var rewritten string
	if err := json.Unmarshal(got["content"], &rewritten); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rewritten, "/api/share/"+token+"/assets/0.png") ||
		!strings.Contains(rewritten, "/api/share/"+token+"/assets/9.jpeg") {
		t.Fatalf("exact local assets not rewritten: %s", rewritten)
	}
	if got := strings.Count(rewritten, "/api/share/"+token+"/assets/0.png"); got != 2 {
		t.Fatalf("HTML and Markdown image rewrites=%d want=2: %s", got, rewritten)
	}
	for _, unchanged := range []string{
		attack, "[ordinary link](" + localPNG + ")", "`" + localPNG + "`",
		"![code](" + localPNG + ")", "plain " + localPNG, mismatched,
		"https://cdn.example/x.png", "/api/articles/123/images/2.gif",
		"/prefix/api/articles/123/images/3.jpg", localPNG + "?x=1",
	} {
		if !strings.Contains(rewritten, unchanged) {
			t.Errorf("non-exact path %q was changed: %s", unchanged, rewritten)
		}
	}
	if strings.Contains(rewritten, "mutated article body") {
		t.Fatal("public response reread mutable article content")
	}
}

func TestPublicShareUnavailableIsUniform(t *testing.T) {
	f := newShareAPIFixture(t)
	active := f.createShare(t, f.userA, `{"expires_at":null}`)
	revoked := f.createShare(t, f.userA, `{"expires_at":null}`)
	expired := f.createShare(t, f.userA, `{"expires_at":"2026-09-08T12:00:01Z"}`)
	if got := f.request(t, http.MethodDelete, f.articlePath("/shares/"+revoked.ID), f.userA, ""); got.Code != http.StatusOK {
		t.Fatalf("revoke status=%d", got.Code)
	}
	f.now = shareAPINow.Add(2 * time.Second)
	activeToken := f.longToken(active)
	tampered := activeToken[:len(activeToken)-1] + "A"
	if tampered == activeToken {
		tampered = activeToken[:len(activeToken)-1] + "B"
	}
	for name, token := range map[string]string{
		"malformed": "not-a-token", "unknown": f.signer.Sign("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"),
		"tampered": tampered, "revoked": f.longToken(revoked),
		"expired": f.longToken(expired), "legacy missing": "aB3dE6gH",
	} {
		t.Run(name, func(t *testing.T) {
			assertShareUnavailable(t, f.publicRequest(http.MethodGet, "/api/share/"+token))
		})
	}
}

func TestPublicShareDatabaseFailureIsUnavailable(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	if _, err := f.privDB.Exec(`DROP TABLE article_shares`); err != nil {
		t.Fatal(err)
	}
	assertShareUnavailable(t, f.publicRequest(http.MethodGet, "/api/share/"+f.longToken(share)))
}

func TestLegacyShareResolvesByDigestWithStrictExpiryBoundary(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.createShare(t, f.userA, `{"expires_at":"2026-09-08T13:00:00Z"}`)
	const legacy = "aB3dE6gH"
	if _, err := f.privDB.Exec(`UPDATE article_shares SET legacy_token_digest = $1 WHERE public_id = $2`, sharetoken.LegacyDigest(legacy), share.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.publicRequest(http.MethodGet, "/api/share/"+legacy); got.Code != http.StatusOK {
		t.Fatalf("legacy active status=%d body=%s", got.Code, got.Body.String())
	}
	f.now = time.Date(2026, 9, 8, 13, 0, 0, 0, time.UTC)
	assertShareUnavailable(t, f.publicRequest(http.MethodGet, "/api/share/"+legacy))
}

func TestShareAssetRequiresActiveShareAndPreservesAssetSemantics(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	expiring := f.createShare(t, f.userA, `{"expires_at":"2026-09-08T12:00:01Z"}`)
	token := f.longToken(share)
	dir := filepath.Join(f.imageDir, "article_images", strconv.Itoa(f.article))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := []byte("shared-png")
	if err := os.WriteFile(filepath.Join(dir, "0.png"), want, 0o644); err != nil {
		t.Fatal(err)
	}

	w := f.publicRequest(http.MethodGet, "/api/share/"+token+"/assets/0.png")
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), want) {
		t.Fatalf("status=%d body=%q", w.Code, w.Body.Bytes())
	}
	if w.Header().Get("ETag") == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("asset headers=%v", w.Header())
	}
	assertPublicSecurityHeaders(t, w)
	etag := w.Header().Get("ETag")
	revalidated := f.publicRequestWithHeaders(http.MethodGet, "/api/share/"+token+"/assets/0.png", map[string]string{"If-None-Match": etag})
	if revalidated.Code != http.StatusNotModified || revalidated.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("repeat asset status=%d", revalidated.Code)
	}

	for _, asset := range []string{"bad", "-1.png", "0.gif", "0.png%2F..%2F1.png"} {
		got := f.publicRequest(http.MethodGet, "/api/share/"+token+"/assets/"+asset)
		if got.Code < 400 {
			t.Errorf("unsafe asset %q status=%d", asset, got.Code)
		}
	}
	tampered := token[:len(token)-1] + "A"
	if tampered == token {
		tampered = token[:len(token)-1] + "B"
	}
	for name, invalidToken := range map[string]string{
		"tampered":       tampered,
		"legacy missing": "aB3dE6gH",
	} {
		t.Run(name, func(t *testing.T) {
			assertShareUnavailable(t, f.publicRequest(http.MethodGet, "/api/share/"+invalidToken+"/assets/0.png"))
		})
	}
	f.now = shareAPINow.Add(2 * time.Second)
	assertShareUnavailable(t, f.publicRequest(http.MethodGet, "/api/share/"+f.longToken(expiring)+"/assets/0.png"))
	if got := f.request(t, http.MethodDelete, f.articlePath("/shares/"+share.ID), f.userA, ""); got.Code != http.StatusOK {
		t.Fatalf("revoke status=%d", got.Code)
	}
	assertShareUnavailable(t, f.publicRequest(http.MethodGet, "/api/share/"+token+"/assets/0.png"))
}

func TestCreateShareRequiresVisibleReadyArticle(t *testing.T) {
	f := newShareAPIFixture(t)
	path := f.articlePath("/shares")
	if got := f.request(t, http.MethodPost, path, f.userA, `{"expires_at":null}`); got.Code != http.StatusCreated {
		t.Fatalf("owner status=%d body=%s", got.Code, got.Body.String())
	}
	if got := f.request(t, http.MethodPost, path, f.userB, `{"expires_at":null}`); got.Code != http.StatusNotFound {
		t.Fatalf("other status=%d body=%s", got.Code, got.Body.String())
	}
	f.setArticleState(t, "processing", "still fetching")
	if got := f.request(t, http.MethodPost, path, f.userA, `{"expires_at":null}`); got.Code != http.StatusConflict {
		t.Fatalf("processing status=%d body=%s", got.Code, got.Body.String())
	}
	f.setArticleState(t, "ready", " \n\t ")
	if got := f.request(t, http.MethodPost, path, f.userA, `{"expires_at":null}`); got.Code != http.StatusConflict {
		t.Fatalf("empty content status=%d body=%s", got.Code, got.Body.String())
	}
	f.setArticleState(t, "", "legacy ready body")
	if got := f.request(t, http.MethodPost, path, f.userA, `{"expires_at":null}`); got.Code != http.StatusCreated {
		t.Fatalf("empty processing_state status=%d body=%s", got.Code, got.Body.String())
	}
}

func TestCreateShareValidatesExpiryAndCreatesMultipleRows(t *testing.T) {
	f := newShareAPIFixture(t)
	for name, body := range map[string]string{
		"missing":       `{}`,
		"misspelled":    `{"expiresAt":null}`,
		"unknown field": `{"expires_at":null,"unexpected":true}`,
		"trailing JSON": `{"expires_at":null}{"expires_at":null}`,
		"malformed":     `{"expires_at":"tomorrow"}`,
		"past":          `{"expires_at":"2026-09-08T11:59:59Z"}`,
		"equal":         `{"expires_at":"2026-09-08T12:00:00Z"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got := f.request(t, http.MethodPost, f.articlePath("/shares"), f.userA, body); got.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", got.Code, got.Body.String())
			}
		})
	}

	a := f.createShare(t, f.userA, `{"expires_at":null}`)
	if a.ExpiresAt != nil {
		t.Fatalf("explicit null must create a permanent share: %+v", a)
	}
	b := f.createShare(t, f.userA, `{"expires_at":"2026-09-08T21:30:00+08:00"}`)
	if a.ID == b.ID || a.URL == b.URL {
		t.Fatalf("shares must be independent: a=%+v b=%+v", a, b)
	}
	if b.ExpiresAt == nil || !b.ExpiresAt.Equal(time.Date(2026, 9, 8, 13, 30, 0, 0, time.UTC)) {
		t.Fatalf("future expiry=%v", b.ExpiresAt)
	}
	var encoded map[string]json.RawMessage
	w := f.request(t, http.MethodPost, f.articlePath("/shares"), f.userA, `{"expires_at":"2026-09-08T22:00:00+08:00"}`)
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &encoded) != nil || string(encoded["expires_at"]) != `"2026-09-08T14:00:00Z"` {
		t.Fatalf("offset expiry was not normalized to UTC: status=%d body=%s", w.Code, w.Body.String())
	}
	var count int
	if err := f.privDB.QueryRow(`SELECT count(*) FROM article_shares WHERE article_id = $1`, f.article).Scan(&count); err != nil || count != 3 {
		t.Fatalf("persisted share count=%d err=%v", count, err)
	}
}

func TestCreateShareDoesNotLeakDatabaseErrors(t *testing.T) {
	f := newShareAPIFixture(t)
	if _, err := f.privDB.Exec(`DROP TABLE article_shares`); err != nil {
		t.Fatalf("drop share table: %v", err)
	}
	w := f.request(t, http.MethodPost, f.articlePath("/shares"), f.userA, `{"expires_at":null}`)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if w.Body.String() != `{"error":"internal server error"}` {
		t.Fatalf("database details leaked: %s", w.Body.String())
	}
}

func TestListSharesAndRevokeAreOwnerScoped(t *testing.T) {
	f := newShareAPIFixture(t)
	active := f.createShare(t, f.userA, `{"expires_at":null}`)
	expiring := f.createShare(t, f.userA, `{"expires_at":"2026-09-08T13:00:00Z"}`)
	revoked := f.createShare(t, f.userA, `{"expires_at":null}`)
	if _, err := f.privDB.Exec(`UPDATE article_shares SET legacy_token_digest = $1 WHERE public_id = $2`, sharetoken.LegacyDigest("aB3dE6gH"), active.ID); err != nil {
		t.Fatalf("mark legacy row: %v", err)
	}

	if got := f.request(t, http.MethodGet, f.articlePath("/shares"), f.userB, ""); got.Code != http.StatusNotFound {
		t.Fatalf("other list status=%d body=%s", got.Code, got.Body.String())
	}
	revokePath := f.articlePath("/shares/" + revoked.ID)
	if got := f.request(t, http.MethodDelete, revokePath, f.userB, ""); got.Code != http.StatusNotFound {
		t.Fatalf("other revoke status=%d body=%s", got.Code, got.Body.String())
	}
	for i := 0; i < 2; i++ {
		got := f.request(t, http.MethodDelete, revokePath, f.userA, "")
		if got.Code != http.StatusOK {
			t.Fatalf("revoke attempt %d status=%d body=%s", i, got.Code, got.Body.String())
		}
		assertShareResponseKeys(t, got.Body.Bytes())
		var response shareAPIResponse
		if err := json.Unmarshal(got.Body.Bytes(), &response); err != nil || response.Status != "revoked" {
			t.Fatalf("revoke attempt %d response=%+v err=%v", i, response, err)
		}
	}

	f.now = shareAPINow.Add(2 * time.Hour)
	got := f.request(t, http.MethodGet, f.articlePath("/shares"), f.userA, "")
	if got.Code != http.StatusOK {
		t.Fatalf("owner list status=%d body=%s", got.Code, got.Body.String())
	}
	var rawRows []json.RawMessage
	if err := json.Unmarshal(got.Body.Bytes(), &rawRows); err != nil {
		t.Fatalf("decode list: %v body=%s", err, got.Body.String())
	}
	if len(rawRows) != 3 {
		t.Fatalf("list rows=%d body=%s", len(rawRows), got.Body.String())
	}
	statuses := make(map[string]shareAPIResponse)
	for _, raw := range rawRows {
		assertShareResponseKeys(t, raw)
		var response shareAPIResponse
		if err := json.Unmarshal(raw, &response); err != nil {
			t.Fatalf("decode list row: %v", err)
		}
		statuses[response.ID] = response
	}
	if statuses[active.ID].Status != "active" || !statuses[active.ID].Legacy {
		t.Fatalf("active legacy row=%+v", statuses[active.ID])
	}
	if statuses[expiring.ID].Status != "expired" {
		t.Fatalf("expired row=%+v", statuses[expiring.ID])
	}
	if statuses[revoked.ID].Status != "revoked" {
		t.Fatalf("revoked row=%+v", statuses[revoked.ID])
	}
}

func TestRevokeShareHandlesMalformedAndMissingIDs(t *testing.T) {
	f := newShareAPIFixture(t)
	checks := []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodPost, "/api/articles/not-a-number/shares", http.StatusBadRequest},
		{http.MethodGet, "/api/articles/not-a-number/shares", http.StatusBadRequest},
		{http.MethodDelete, "/api/articles/not-a-number/shares/nope", http.StatusBadRequest},
		{http.MethodGet, "/api/articles/99999999/shares", http.StatusNotFound},
	}
	for _, check := range checks {
		body := ""
		if check.method == http.MethodPost {
			body = `{"expires_at":null}`
		}
		got := f.request(t, check.method, check.path, f.userA, body)
		if got.Code != check.want {
			t.Errorf("%s %s status=%d want=%d body=%s", check.method, check.path, got.Code, check.want, got.Body.String())
		}
	}

	if _, err := f.privDB.Exec(`DROP TABLE article_shares`); err != nil {
		t.Fatalf("drop share table: %v", err)
	}
	for _, shareID := range []string{
		"not-a-public-id",
		strings.Repeat("a", 31),
		strings.Repeat("a", 33),
		strings.Repeat("A", 32),
		strings.Repeat("a", 31) + "g",
	} {
		got := f.request(t, http.MethodDelete, f.articlePath("/shares/"+shareID), f.userA, "")
		if got.Code != http.StatusNotFound {
			t.Errorf("invalid share ID %q reached database: status=%d body=%s", shareID, got.Code, got.Body.String())
		}
	}
}

func TestPublicShareNeverIncludesCaptureNotes(t *testing.T) {
	f := newShareAPIFixture(t)
	if _, err := f.privDB.Exec(`INSERT INTO article_capture_notes (user_id,article_id,capture_note) VALUES ($1,$2,'capture-note-private-secret')`, f.userA, f.article); err != nil {
		t.Fatal(err)
	}
	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	code := strings.TrimPrefix(share.URL, shareAPIShortOrigin+"/")
	w := f.publicRequest(http.MethodGet, "/api/s/"+code)
	if w.Code != 200 {
		t.Fatalf("share %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "capture_note") || strings.Contains(w.Body.String(), "capture-note-private-secret") {
		t.Fatalf("public share leaked note: %s", w.Body.String())
	}
	var snapshot string
	if err := f.privDB.QueryRow(`SELECT snapshot::text FROM article_shares WHERE article_id=$1`, f.article).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(snapshot, "capture_note") || strings.Contains(snapshot, "capture-note-private-secret") {
		t.Fatalf("stored snapshot leaked note: %s", snapshot)
	}
}

func TestPublicShareAttribution(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.createShare(t, f.userA, `{"expires_at":null}`)
	paths := []string{"/api/share/" + f.longToken(share), "/api/s/" + f.shortCode(t, share)}
	assertName := func(want string) {
		t.Helper()
		for _, path := range paths {
			// The viewer's identity never changes the share creator attribution.
			w := f.request(t, http.MethodGet, path, f.userB, "")
			if w.Code != 200 {
				t.Fatalf("public share failed %d %s", w.Code, w.Body.String())
			}
			var data map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
				t.Fatal(err)
			}
			if data["sharer_name"] != want {
				t.Fatalf("%s sharer=%v want=%s", path, data["sharer_name"], want)
			}
			assertNoPrivateJSONKeys(t, w.Body.Bytes())
		}
	}
	assertName("share-a")
	// A link created before its owner sets a nickname picks up that nickname.
	if _, err := f.privDB.Exec(`UPDATE users SET nickname='爱读书的人' WHERE id=$1`, f.userA); err != nil {
		t.Fatal(err)
	}
	assertName("爱读书的人")
	for _, path := range paths {
		w := f.publicRequest(http.MethodGet, path)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "爱读书的人") {
			t.Fatalf("anonymous attribution missing: %s", w.Body.String())
		}
	}
}

// shareTOCContent deliberately interleaves headings with paragraphs so the
// anchor ids are not simply 1..N: heading 001, paragraph 002, heading 003,
// paragraph 004, heading 005. A TOC that assumes heading order equals anchor
// order would drift here, which is exactly the defect this guards.
const shareTOCContent = "## 第一节\n\n第一段正文。\n\n## 第二节\n\n第二段正文。\n\n## 第三节\n\n第三段正文。\n"

// setCachedTOC writes an already-settled derivation, mimicking a reader who
// opened the article in the app after the share snapshot was frozen.
func (f *shareAPIFixture) setCachedTOC(t *testing.T, entries []model.ArticleTOCEntry) {
	t.Helper()
	payload, err := json.Marshal(model.ArticleTOCGeneration{
		Schema:      1,
		GeneratedAt: f.now,
		State:       model.ArticleTOCStateReady,
		Source:      model.ArticleTOCSourceModel,
		Model:       "glm-5.3-flash",
		Reason:      "模型判定值得生成目录",
		BlockCount:  6,
		SourceChars: 96,
		Entries:     entries,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.privDB.Exec(`
		UPDATE articles SET toc_state = $1, toc_generation = $2,
			toc_attempts = 0, toc_attempted_at = NULL, toc_lease_until = NULL
		WHERE id = $3`, model.ArticleTOCStateReady, payload, f.article); err != nil {
		t.Fatalf("seed cached toc: %v", err)
	}
}

func (f *shareAPIFixture) tocBookkeeping(t *testing.T) (attempts int, attempted sql.NullTime, lease sql.NullTime) {
	t.Helper()
	if err := f.privDB.QueryRow(`SELECT toc_attempts, toc_attempted_at, toc_lease_until FROM articles WHERE id = $1`, f.article).
		Scan(&attempts, &attempted, &lease); err != nil {
		t.Fatalf("read toc bookkeeping: %v", err)
	}
	return attempts, attempted, lease
}

func (f *shareAPIFixture) shareWithTOCBody(t *testing.T) shareAPIResponse {
	t.Helper()
	f.setArticleState(t, "ready", shareTOCContent)
	return f.createShare(t, f.userA, `{"expires_at":null}`)
}

func decodePublicTOC(t *testing.T, body []byte) ([]model.ArticleTOCEntry, bool) {
	t.Helper()
	var got map[string]json.RawMessage
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode public response: %v", err)
	}
	raw, ok := got["toc"]
	if !ok {
		return nil, false
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode toc: %v", err)
	}
	if len(payload) != 1 {
		t.Fatalf("toc payload exposes %v, want only entries", payload)
	}
	entriesRaw, ok := payload["entries"]
	if !ok {
		t.Fatalf("toc payload missing entries: %s", raw)
	}
	var entries []model.ArticleTOCEntry
	if err := json.Unmarshal(entriesRaw, &entries); err != nil {
		t.Fatalf("decode toc entries: %v", err)
	}
	// The wire shape is exactly anchor/title/level — no derivation provenance.
	var shaped []map[string]json.RawMessage
	if err := json.Unmarshal(entriesRaw, &shaped); err != nil {
		t.Fatalf("decode toc entry shape: %v", err)
	}
	for _, entry := range shaped {
		if len(entry) != 3 {
			t.Fatalf("toc entry exposes %v, want exactly anchor,title,level", entry)
		}
		for _, key := range []string{"anchor", "title", "level"} {
			if _, ok := entry[key]; !ok {
				t.Fatalf("toc entry missing %q: %v", key, entry)
			}
		}
	}
	return entries, true
}

func TestPublicShareServesCachedTOCWithoutSpendingWork(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.shareWithTOCBody(t)
	entries := []model.ArticleTOCEntry{
		{Anchor: "article-section-001", Title: "第一节", Level: 1},
		{Anchor: "article-section-003", Title: "第二节", Level: 1},
		{Anchor: "article-section-005", Title: "第三节", Level: 1},
	}
	f.setCachedTOC(t, entries)

	w := f.publicRequest(http.MethodGet, "/api/share/"+f.longToken(share))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	assertPublicSecurityHeaders(t, w)
	assertNoPrivateJSONKeys(t, w.Body.Bytes())
	got, ok := decodePublicTOC(t, w.Body.Bytes())
	if !ok {
		t.Fatalf("public share omitted the cached toc: %s", w.Body.String())
	}
	if len(got) != len(entries) || got[0] != entries[0] || got[2] != entries[2] {
		t.Fatalf("toc=%+v want=%+v", got, entries)
	}
	// Reading it is free: no lease, no attempt, no bookkeeping drift. Anonymous
	// views must never advance a real reader's retry backoff.
	if attempts, attempted, lease := f.tocBookkeeping(t); attempts != 0 || attempted.Valid || lease.Valid {
		t.Fatalf("public read mutated toc bookkeeping: attempts=%d attempted=%v lease=%v", attempts, attempted, lease)
	}

	// The short host must serve the same outline.
	short := f.publicRequest(http.MethodGet, "/api/s/"+f.shortCode(t, share))
	if short.Code != http.StatusOK {
		t.Fatalf("short status=%d body=%s", short.Code, short.Body.String())
	}
	if shortTOC, ok := decodePublicTOC(t, short.Body.Bytes()); !ok || len(shortTOC) != len(entries) {
		t.Fatalf("short share toc=%v ok=%v", shortTOC, ok)
	}
}

func TestPublicShareDropsTOCAnchorsMissingFromTheSnapshot(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.shareWithTOCBody(t)
	// The cache followed the live article after it was edited: every anchor
	// beyond the frozen body must be dropped, not rendered as a dead link.
	f.setCachedTOC(t, []model.ArticleTOCEntry{
		{Anchor: "article-section-001", Title: "第一节", Level: 1},
		{Anchor: "article-section-003", Title: "第二节", Level: 1},
		{Anchor: "article-section-005", Title: "第三节", Level: 1},
		{Anchor: "article-section-009", Title: "后来的新章节", Level: 1},
		{Anchor: "article-section-011", Title: "空标题", Level: 1},
	})

	w := f.publicRequest(http.MethodGet, "/api/share/"+f.longToken(share))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	got, ok := decodePublicTOC(t, w.Body.Bytes())
	if !ok {
		t.Fatalf("matching anchors must still be served: %s", w.Body.String())
	}
	if len(got) != 3 {
		t.Fatalf("entries=%+v want the three frozen anchors", got)
	}
	for _, entry := range got {
		if entry.Anchor == "article-section-009" || entry.Anchor == "article-section-011" {
			t.Fatalf("stale anchor survived filtering: %+v", got)
		}
	}

	// Once fewer than the reader's floor survives, the field disappears entirely
	// instead of shipping a two-entry "navigation".
	f.setCachedTOC(t, []model.ArticleTOCEntry{
		{Anchor: "article-section-001", Title: "第一节", Level: 1},
		{Anchor: "article-section-007", Title: "已不存在的章节", Level: 1},
	})
	w = f.publicRequest(http.MethodGet, "/api/share/"+f.longToken(share))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if _, ok := decodePublicTOC(t, w.Body.Bytes()); ok {
		t.Fatalf("a filtered-out toc must be omitted, not null: %s", w.Body.String())
	}
	if strings.Contains(w.Body.String(), "toc") {
		t.Fatalf("response still mentions toc: %s", w.Body.String())
	}
}

func TestPublicShareWithoutCachedTOCStaysPrivateAndFree(t *testing.T) {
	f := newShareAPIFixture(t)
	share := f.shareWithTOCBody(t)

	// No derivation yet: the public reader must not trigger one.
	w := f.publicRequest(http.MethodGet, "/api/share/"+f.longToken(share))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if _, ok := decodePublicTOC(t, w.Body.Bytes()); ok {
		t.Fatalf("uncached article served a toc: %s", w.Body.String())
	}
	attempts, attempted, lease := f.tocBookkeeping(t)
	if attempts != 0 || attempted.Valid || lease.Valid {
		t.Fatalf("public read claimed work: attempts=%d attempted=%v lease=%v", attempts, attempted, lease)
	}

	// A settled "no TOC" verdict is not a TOC either.
	if _, err := f.privDB.Exec(`UPDATE articles SET toc_state = $1 WHERE id = $2`, model.ArticleTOCStateNone, f.article); err != nil {
		t.Fatal(err)
	}
	if w := f.publicRequest(http.MethodGet, "/api/share/"+f.longToken(share)); w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	} else if _, ok := decodePublicTOC(t, w.Body.Bytes()); ok {
		t.Fatalf("a none verdict served a toc: %s", w.Body.String())
	}

	// Feed ownership moved after the share was created: the cached derivation
	// is now outside the creator's RLS scope. The page must degrade to no TOC
	// and still be a 200 — never a 404/500, never a bypass read.
	f.setCachedTOC(t, []model.ArticleTOCEntry{
		{Anchor: "article-section-001", Title: "第一节", Level: 1},
		{Anchor: "article-section-003", Title: "第二节", Level: 1},
		{Anchor: "article-section-005", Title: "第三节", Level: 1},
	})
	if _, err := f.privDB.Exec(`UPDATE feeds SET owner_id = $1 WHERE id = (SELECT feed_id FROM articles WHERE id = $2)`, f.userB, f.article); err != nil {
		t.Fatal(err)
	}
	w = f.publicRequest(http.MethodGet, "/api/share/"+f.longToken(share))
	if w.Code != http.StatusOK {
		t.Fatalf("outsider status=%d body=%s", w.Code, w.Body.String())
	}
	assertPublicSecurityHeaders(t, w)
	if _, ok := decodePublicTOC(t, w.Body.Bytes()); ok {
		t.Fatalf("cross-owner read leaked a toc: %s", w.Body.String())
	}
	if attempts, _, _ := f.tocBookkeeping(t); attempts != 0 {
		t.Fatalf("cross-owner read recorded an attempt: %d", attempts)
	}
}
