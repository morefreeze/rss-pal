package api

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

type stubLoginUser struct {
	id           int
	username     string
	passwordHash string
	isAdmin      bool
	createdAt    time.Time
	sharedFrom   time.Time
	nickname     string
}

type stubLoginIdentity struct {
	provider string
	subject  string
	userID   int
	email    string
}

type stubLoginDB struct {
	users      []stubLoginUser
	identities []stubLoginIdentity
}

func (s *stubLoginDB) Connect(context.Context) (driver.Conn, error) { return &stubLoginConn{db: s}, nil }
func (s *stubLoginDB) Driver() driver.Driver                        { return nil }

type stubLoginConn struct{ db *stubLoginDB }

func (c *stubLoginConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *stubLoginConn) Close() error                        { return nil }
func (c *stubLoginConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *stubLoginConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "FROM users WHERE username = $1"):
		username, _ := args[0].Value.(string)
		for _, u := range c.db.users {
			if u.username == username {
				return newStubUserRows(u), nil
			}
		}
		return &stubRows{}, nil

	case strings.Contains(query, "FROM users WHERE id = $1"):
		id, _ := args[0].Value.(int64)
		for _, u := range c.db.users {
			if int64(u.id) == id {
				return newStubUserRows(u), nil
			}
		}
		return &stubRows{}, nil

	case strings.Contains(query, "FROM account_identities WHERE provider = 'email'"):
		target, _ := args[0].Value.(string)
		for _, ident := range c.db.identities {
			if ident.provider == "email" && strings.ToLower(ident.subject) == target {
				return &stubRows{
					cols: []string{"user_id"},
					rows: [][]driver.Value{{int64(ident.userID)}},
				}, nil
			}
		}
		return &stubRows{}, nil

	case strings.Contains(query, "FROM account_identities WHERE user_id=$1 AND provider='qq'"):
		return &stubRows{}, nil
	}
	return &stubRows{}, nil
}

func newStubUserRows(u stubLoginUser) *stubRows {
	return &stubRows{
		cols: []string{"id", "username", "password_hash", "is_admin", "created_at", "shared_visible_from", "nickname", "needs_nickname"},
		rows: [][]driver.Value{{
			int64(u.id),
			u.username,
			u.passwordHash,
			u.isAdmin,
			u.createdAt,
			u.sharedFrom,
			u.nickname,
			false,
		}},
	}
}

type stubRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *stubRows) Columns() []string { return r.cols }
func (r *stubRows) Close() error      { return nil }
func (r *stubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

func mustBcryptHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash)
}

func TestLoginByUsernameOrEmail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().UTC()
	aliceHash := mustBcryptHash(t, "alice-secret")
	legacyHash := mustBcryptHash(t, "legacy-secret")
	googleHash := mustBcryptHash(t, "google-secret")

	store := &stubLoginDB{
		users: []stubLoginUser{
			{id: 1, username: "alice", passwordHash: aliceHash, createdAt: now, sharedFrom: now},
			{id: 2, username: "alice@example.com", passwordHash: legacyHash, createdAt: now, sharedFrom: now},
			{id: 3, username: "reader_google", passwordHash: googleHash, createdAt: now, sharedFrom: now},
			{id: 4, username: "reader_nopass", passwordHash: "!external", createdAt: now, sharedFrom: now},
		},
		identities: []stubLoginIdentity{
			{provider: "email", subject: "alice@example.com", userID: 1, email: "alice@example.com"},
			{provider: "email", subject: "MixedCase@Example.COM", userID: 1, email: "MixedCase@Example.COM"},
			{provider: "google", subject: "google-sub-1", userID: 3, email: "google-only@example.com"},
			{provider: "email", subject: "nopass@example.com", userID: 4, email: "nopass@example.com"},
		},
	}

	db := sql.OpenDB(store)
	defer db.Close()

	cfg := &config.Config{JWT: config.JWTConfig{Secret: "login-unit-test-secret"}}
	h := NewAuthHandler(cfg, repository.NewUserRepository(db), nil)
	r := gin.New()
	r.POST("/api/auth/login", h.Login)

	postLogin := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	successCases := []struct {
		name    string
		payload string
		wantID  int
	}{
		{
			name:    "login by username",
			payload: `{"username":"alice","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "login by exact email in username field",
			payload: `{"username":"alice@example.com","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "login by uppercase email in username field",
			payload: `{"username":"ALICE@EXAMPLE.COM","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "login by mixed-case padded email in username field",
			payload: `{"username":"  Alice@Example.Com  ","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "login by exact email in email fallback key",
			payload: `{"email":"alice@example.com","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "login by uppercase email in email fallback key",
			payload: `{"email":"ALICE@EXAMPLE.COM","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "login by email fallback when username is empty or whitespace",
			payload: `{"username":"   ","email":"ALICE@EXAMPLE.COM","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "login by case-insensitive stored email subject",
			payload: `{"email":"mixedcase@example.com","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "login by username placed in email fallback key",
			payload: `{"email":"alice","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "username takes precedence over email when both present",
			payload: `{"username":"alice","email":"unknown@example.com","password":"alice-secret"}`,
			wantID:  1,
		},
		{
			name:    "preserves legacy email-shaped username",
			payload: `{"username":"alice@example.com","password":"legacy-secret"}`,
			wantID:  2,
		},
	}

	for _, tc := range successCases {
		t.Run(tc.name, func(t *testing.T) {
			w := postLogin(tc.payload)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
			}
			var resp struct {
				Token string `json:"token"`
				User  struct {
					ID int `json:"id"`
				} `json:"user"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if resp.Token == "" || resp.User.ID != tc.wantID {
				t.Fatalf("got token=%q user.id=%d, want non-empty token and user.id=%d", resp.Token, resp.User.ID, tc.wantID)
			}
		})
	}

	failureCases := []struct {
		name     string
		payload  string
		wantCode int
	}{
		{
			name:     "wrong password with username",
			payload:  `{"username":"alice","password":"wrong"}`,
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "wrong password with email in username field",
			payload:  `{"username":"ALICE@EXAMPLE.COM","password":"wrong"}`,
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "wrong password with email fallback field",
			payload:  `{"email":"alice@example.com","password":"wrong"}`,
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "unknown username",
			payload:  `{"username":"nobody","password":"alice-secret"}`,
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "unknown email",
			payload:  `{"email":"nobody@example.com","password":"alice-secret"}`,
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "unverified third-party oauth profile email rejected",
			payload:  `{"email":"google-only@example.com","password":"google-secret"}`,
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "external-only account without password rejected",
			payload:  `{"email":"nopass@example.com","password":"!external"}`,
			wantCode: http.StatusUnauthorized,
		},
		{
			name:     "missing both username and email",
			payload:  `{"password":"alice-secret"}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "blank username and blank email",
			payload:  `{"username":"  ","email":"  ","password":"alice-secret"}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "missing password",
			payload:  `{"email":"alice@example.com"}`,
			wantCode: http.StatusBadRequest,
		},
		{
			name:     "email exceeds max length",
			payload:  `{"email":"` + strings.Repeat("a", 250) + `@b.com","password":"alice-secret"}`,
			wantCode: http.StatusBadRequest,
		},
	}

	for _, tc := range failureCases {
		t.Run(tc.name, func(t *testing.T) {
			w := postLogin(tc.payload)
			if w.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d; body = %s", w.Code, tc.wantCode, w.Body.String())
			}
		})
	}
}

func TestLoginAbuseGuardSharesBudgetForEmailFallbackKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().UTC()
	aliceHash := mustBcryptHash(t, "alice-secret")

	store := &stubLoginDB{
		users: []stubLoginUser{
			{id: 1, username: "alice", passwordHash: aliceHash, createdAt: now, sharedFrom: now},
		},
		identities: []stubLoginIdentity{
			{provider: "email", subject: "alice@example.com", userID: 1, email: "alice@example.com"},
		},
	}
	db := sql.OpenDB(store)
	defer db.Close()

	budget := &memoryAuthBudget{}
	guard := NewAuthAbuseGuard(budget, "email-fallback-abuse-key")
	h := NewAuthHandler(&config.Config{JWT: config.JWTConfig{Secret: "login-abuse-secret"}}, repository.NewUserRepository(db), nil)
	h.SetAuthAbuseGuard(guard)

	r := gin.New()
	_ = r.SetTrustedProxies(nil)
	r.POST("/api/auth/login", guard.Middleware("login"), h.Login)

	// 10 failed attempts via {"email": ...} across different IPs exhaust both the email
	// bucket and the resolved username bucket; the 11th attempt via {"username": "alice"}
	// must be rate limited.
	for i := 0; i < 10; i++ {
		remote := "198.51.100." + string(rune('1'+i)) + ":1234"
		if i == 9 {
			remote = "198.51.100.20:1234"
		}
		w := abuseRequest(r, "/api/auth/login", `{"email":"ALICE@EXAMPLE.COM","password":"wrong"}`, remote, "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401; body = %s", i, w.Code, w.Body.String())
		}
	}

	if w := abuseRequest(r, "/api/auth/login", `{"email":"alice@example.com","password":"alice-secret"}`, "198.51.100.30:1234", ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("11th email attempt = %d, want 429", w.Code)
	}
	if w := abuseRequest(r, "/api/auth/login", `{"username":"alice","password":"alice-secret"}`, "198.51.100.31:1234", ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("username attempt after email exhaustion = %d, want 429", w.Code)
	}
}
