package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/gin-gonic/gin"
)

func TestAccountRegistrationSignal(t *testing.T) {
	for _, provider := range []string{"email", "google", "github", "qq"} {
		t.Run(provider, func(t *testing.T) {
			db, cleanup := testdb.New(t)
			defer cleanup()
			cfg := &config.Config{JWT: config.JWTConfig{Secret: "test-secret"}}
			cfg.Auth.PublicRegistration = true
			cfg.Auth.PublicOrigin = "https://example.com"
			cfg.Auth.OTPSecret = strings.Repeat("x", 32)
			cfg.Auth.SMTPHost = "smtp.example.com"
			cfg.Auth.SMTPFrom = "a@example.com"
			cfg.Auth.TurnstileSiteKey = "site"
			cfg.Auth.TurnstileSecret = "secret"
			cfg.Auth.TurnstileHostnames = []string{"example.com"}
			users := repository.NewUserRepository(db)
			auth := NewAuthHandler(cfg, users, nil)
			auth.registrationVerifier = &proofVerifier{}
			repo := repository.NewAccountAuthRepository(db)
			h := NewAccountAuthHandler(auth, repo)
			r := gin.New()
			r.POST("/verify", h.EmailVerify)
			r.POST("/exchange", h.OAuthExchange)
			owner, err := users.CreateAdmin("link-owner", "password")
			if err != nil {
				t.Fatal(err)
			}
			token, err := auth.generateToken(owner)
			if err != nil {
				t.Fatal(err)
			}
			// Binding route uses the same authenticated owner as the OAuth request.
			r.POST("/email-link", auth.AuthMiddleware(), h.BindEmailVerify)
			var firstID int
			for _, scenario := range []string{"new", "existing", "link"} {
				t.Run(scenario, func(t *testing.T) {
					bind := 0
					subject := "verified@example.com"
					if scenario == "link" {
						bind = owner.ID
						subject = "linked@example.com"
					}
					var req *http.Request
					if provider == "email" {
						// Clear prior consumed challenges so the send-rate budget does not
						// obscure the verified identity/session behavior under test.
						if _, err := db.Exec(`DELETE FROM account_email_challenges`); err != nil {
							t.Fatal(err)
						}
						id := randomAuthToken()
						if err := repo.CreateEmailChallenge(t.Context(), id, subject, h.keyedHash(id+":123456"), "ip", bind); err != nil {
							t.Fatal(err)
						}
						path := "/verify"
						if bind != 0 {
							path = "/email-link"
						}
						req = httptest.NewRequest("POST", path, strings.NewReader(`{"challenge_id":"`+id+`","code":"123456"}`))
					} else {
						ticket, browser := randomAuthToken(), randomAuthToken()
						flow := accountOAuthFlow{Provider: provider, Subject: subject, BindUserID: bind, ReturnTo: "/articles"}
						if err := repo.PutFlow(t.Context(), authHash(ticket), "completion", authHash(browser), flow); err != nil {
							t.Fatal(err)
						}
						req = httptest.NewRequest("POST", "/exchange", strings.NewReader(`{"ticket":"`+ticket+`"}`))
						req.AddCookie(&http.Cookie{Name: authBrowserCookie, Value: browser})
					}
					req.Header.Set("Content-Type", "application/json")
					if bind != 0 {
						req.Header.Set("Authorization", "Bearer "+token)
					}
					w := httptest.NewRecorder()
					r.ServeHTTP(w, req)
					if w.Code != 200 {
						t.Fatalf("%d: %s", w.Code, w.Body.String())
					}
					var result struct {
						IsNewUser *bool  `json:"is_new_user"`
						Bound     bool   `json:"bound"`
						Token     string `json:"token"`
						User      struct {
							ID int `json:"id"`
						} `json:"user"`
					}
					if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
						t.Fatal(err)
					}
					if result.IsNewUser == nil || *result.IsNewUser != (scenario == "new") {
						t.Fatalf("incorrect registration signal: %s", w.Body.String())
					}
					if bind != 0 {
						if !result.Bound || result.Token != "" {
							t.Fatal("link replaced session")
						}
					} else {
						if result.Token == "" {
							t.Fatal("session missing")
						}
						if scenario == "new" {
							firstID = result.User.ID
						} else if result.User.ID != firstID {
							t.Fatal("login created another user")
						}
					}
					var count int
					if err := db.QueryRow(`SELECT count(*) FROM users`).Scan(&count); err != nil || count != 2 {
						t.Fatalf("users=%d err=%v", count, err)
					}
				})
			}
		})
	}
}
