package api

import (
	"encoding/json"
	"errors"
	"github.com/golang-jwt/jwt/v4"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/useranalytics"
	"github.com/gin-gonic/gin"
)

func TestAdminUsersUnauthenticated(t *testing.T) {
	h := NewAdminUsersHandler(nil, nil)
	for _, fn := range []gin.HandlerFunc{h.Overview, h.List} {
		r := gin.New()
		r.GET("/", fn)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != 401 || w.Body.String() != `{"error":"unauthorized"}` || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Vary") != "Authorization" {
			t.Fatalf("%d %s %v", w.Code, w.Body.String(), w.Header())
		}
	}
}

func TestAdminUsersAuthFailuresHaveHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{}
	cfg.JWT.Secret = "analytics-auth-failure-secret"
	auth := NewAuthHandler(cfg, nil, nil)
	expired, err := jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{UserID: 1, IsAdmin: true, RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(-time.Hour))}}).SignedString([]byte(cfg.JWT.Secret))
	if err != nil {
		t.Fatal(err)
	}
	h := NewAdminUsersHandler(nil, nil)
	r := gin.New()
	group := r.Group("/api/admin/users", AdminUsersHeadersMiddleware(), auth.AuthMiddleware())
	group.GET("/overview", h.Overview)
	group.GET("/list", h.List)
	for _, path := range []string{"/api/admin/users/overview", "/api/admin/users/list"} {
		for _, token := range []string{"", "invalid-token", expired} {
			t.Run(path+"/"+token[:min(len(token), 7)], func(t *testing.T) {
				req := httptest.NewRequest("GET", path, nil)
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				if w.Code != 401 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Vary") != "Authorization" {
					t.Fatalf("%d %s %v", w.Code, w.Body.String(), w.Header())
				}
			})
		}
	}
}

func TestAdminUsersValidationAndServiceErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ query, message string }{{"q=%00", "invalid search query"}, {"q=%FF", "invalid search query"}, {"segment=bad", "invalid segment"}, {"sort=bad", "invalid sort"}, {"limit=51", "limit must be 1..50"}, {"offset=-1", "offset must be 0..100000"}, {"exclude_admins=1", "exclude_admins must be true or false"}} {
		r := gin.New()
		r.GET("/", func(c *gin.Context) {
			_, ok := userListParams(c)
			if ok {
				t.Fatal("accepted invalid parameters")
			}
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/?"+tc.query, nil))
		var data map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || w.Code != 400 || data["error"] != tc.message {
			t.Fatalf("%s: %d %s", tc.query, w.Code, w.Body.String())
		}
	}
	h := NewAdminUsersHandler(nil, nil)
	for _, tc := range []struct {
		err     error
		message string
	}{{useranalytics.ErrBusy, "用户数据查询繁忙，请稍后重试"}, {errors.New("private database error"), "用户数据暂时不可用"}} {
		r := gin.New()
		r.GET("/", func(c *gin.Context) { h.queryError(c, tc.err) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != 503 || !strings.Contains(w.Body.String(), tc.message) || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	for _, q := range []string{"", " padded ", strings.Repeat("中", 64)} {
		if !validUserSearch(q) {
			t.Fatal(q)
		}
	}
}

func TestAdminUsersHTTPContract(t *testing.T) {
	db, schema, done := testdb.NewWithSchema(t)
	defer done()
	app, appDone := testdb.NewAsApp(t, schema)
	defer appDone()
	if err := app.Ping(); err != nil {
		t.Fatal(err)
	}
	var admin, regular int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash,is_admin) VALUES('analytics-admin','SECRET',true) RETURNING id`).Scan(&admin); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES('analytics-user','SECRET') RETURNING id`).Scan(&regular); err != nil {
		t.Fatal(err)
	}
	// App requests are authenticated on the unprivileged role; analytics must not
	// attach an RLS transaction and must use its separate administrator pool.
	h := NewAdminUsersHandler(db, useranalytics.NewService(db, useranalytics.WithCacheTTL(0)))
	cfg := &config.Config{}
	cfg.JWT.Secret = "analytics-http-test-secret"
	auth := NewAuthHandler(cfg, repository.NewUserRepository(app), repository.NewRefreshTokenRepository(app))
	call := func(uid int, path string, want int) {
		t.Helper()
		r := gin.New()
		r.Use(AdminUsersHeadersMiddleware(), auth.AuthMiddleware())
		r.GET("/overview", h.Overview)
		r.GET("/list", h.List)
		w := httptest.NewRecorder()
		token, err := auth.signToken(uid, "test", true)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Vary") != "Authorization" {
			t.Fatal(w.Header())
		}
		for _, s := range []string{"SECRET", "password_hash", "bookmarklet_token", "token_hash", "endpoint", "p256dh", "subject", "\"auth\""} {
			if strings.Contains(w.Body.String(), s) {
				t.Fatalf("sensitive data %s", w.Body.String())
			}
		}
	}
	call(regular, "/overview", 403)
	call(999999, "/overview", 403)
	call(admin, "/overview", 200)
	call(admin, "/list", 200)
	// Actual role isolation is load-bearing; the analytics request itself does
	// not open this RLS transaction and therefore remains cross-user on adminDB.
	var owner int
	if err := db.QueryRow(`INSERT INTO feeds(url,owner_id) VALUES('https://rls-analytics',$1) RETURNING owner_id`, regular).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	tx, err := app.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(`SELECT set_config('app.user_id',$1,true)`, jsonInt(admin)); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	var count int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM feeds WHERE owner_id=$1`, regular).Scan(&count); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	tx.Rollback()
	if count != 0 {
		t.Fatal("rsspal_app leaked another user's feeds")
	}
	call(admin, "/overview", 200)
	invalid := []string{"/overview?days=1", "/overview?days=07", "/overview?days=+7", "/overview?exclude_admins=1", "/overview?exclude_admins=True", "/list?exclude_admins=TRUE", "/list?segment=x", "/list?sort=x", "/list?limit=0", "/list?limit=51", "/list?limit=x", "/list?offset=-1", "/list?offset=100001", "/list?offset=x"}
	for _, q := range []string{"\x00", "a\nb", "a\tb", "\x7f", "\xff", strings.Repeat("中", 65)} {
		invalid = append(invalid, "/list?q="+url.QueryEscape(q))
	}
	for _, path := range invalid {
		call(admin, path, 400)
	}
	call(admin, "/overview?days=&exclude_admins=", 200)
	call(admin, "/list?limit=&offset=&segment=&sort=", 200)
	if _, err := db.Exec(`UPDATE users SET is_admin=false WHERE id=$1`, admin); err != nil {
		t.Fatal(err)
	}
	call(admin, "/overview", 403)
	call(admin, "/list", 403)
	if _, err := db.Exec(`UPDATE users SET is_admin=true WHERE id=$1`, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE users RENAME TO unavailable_users`); err != nil {
		t.Fatal(err)
	}
	call(admin, "/overview", 503)
}
