package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/gin-gonic/gin"
)

func TestPublicAccountMethodsFailClosed(t *testing.T) {
	cfg := &config.Config{}
	cfg.Auth.PublicRegistration = true
	h := NewAuthHandler(cfg, nil, nil)
	p := NewAccountAuthHandler(h, nil)
	r := gin.New()
	r.GET("/methods", p.Methods)
	r.POST("/register", h.Register)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("GET", "/methods", nil))
	var m map[string]any
	json.Unmarshal(w.Body.Bytes(), &m)
	if m["email"] != false || m["google"] != false || m["apple"] != false || m["github"] != false || m["qq"] != false {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/register", strings.NewReader(`{"username":"a","password":"abcdef","code":"invite"}`)))
	if w.Code != 403 {
		t.Fatalf("unverified signup bypass %d", w.Code)
	}
}
func TestEmailLoginDeliveryAndBinding(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	cfg := &config.Config{JWT: config.JWTConfig{Secret: "test"}}
	cfg.Auth.PublicRegistration = true
	cfg.Auth.PublicOrigin = "https://example.com"
	cfg.Auth.OTPSecret = strings.Repeat("x", 32)
	cfg.Auth.SMTPHost = "smtp.example.com"
	cfg.Auth.SMTPFrom = "a@example.com"
	h := NewAuthHandler(cfg, repository.NewUserRepository(db), nil)
	cfg.Auth.TurnstileSiteKey = "site"
	cfg.Auth.TurnstileSecret = "secret"
	cfg.Auth.TurnstileHostnames = []string{"example.com"}
	h.registrationVerifier = &proofVerifier{}
	p := NewAccountAuthHandler(h, repository.NewAccountAuthRepository(db))
	var code string
	p.sendEmail = func(_ context.Context, email, c string) error { code = c; return nil }
	r := gin.New()
	r.POST("/code", p.EmailCode)
	r.POST("/verify", p.EmailVerify)
	w := abuseRequest(r, "/code", `{"email":"reader@example.com","captcha_response":"fresh-proof"}`, "192.0.2.1:12", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var resp struct {
		Challenge string `json:"challenge_id"`
	}
	json.Unmarshal(w.Body.Bytes(), &resp)
	if len(code) != 6 {
		t.Fatal("no six-digit code")
	}
	body := `{"challenge_id":"` + resp.Challenge + `","code":"` + code + `","remember":false}`
	w = abuseRequest(r, "/verify", body, "192.0.2.1:12", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"token"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = abuseRequest(r, "/verify", body, "192.0.2.1:12", "")
	if w.Code != 400 {
		t.Fatal("replayed code accepted")
	}
}

func TestEmailFailedDeliveryInvalidatesCode(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	cfg := &config.Config{}
	cfg.Auth.PublicRegistration = true
	cfg.Auth.PublicOrigin = "https://example.com"
	cfg.Auth.OTPSecret = strings.Repeat("k", 32)
	cfg.Auth.SMTPHost = "smtp.example.com"
	cfg.Auth.SMTPFrom = "a@example.com"
	h := NewAuthHandler(cfg, repository.NewUserRepository(db), nil)
	cfg.Auth.TurnstileSiteKey = "site"
	cfg.Auth.TurnstileSecret = "secret"
	cfg.Auth.TurnstileHostnames = []string{"example.com"}
	h.registrationVerifier = &proofVerifier{}
	p := NewAccountAuthHandler(h, repository.NewAccountAuthRepository(db))
	p.sendEmail = func(context.Context, string, string) error { return context.DeadlineExceeded }
	r := gin.New()
	r.POST("/code", p.EmailCode)
	w := abuseRequest(r, "/code", `{"email":"delivery@example.com","captcha_response":"fresh-proof"}`, "192.0.2.1:12", "")
	if w.Code != 503 {
		t.Fatal(w.Code)
	}
	var consumed bool
	if err := db.QueryRow(`SELECT consumed FROM account_email_challenges`).Scan(&consumed); err != nil || !consumed {
		t.Fatalf("failed delivery usable: %v %v", consumed, err)
	}
}
func TestOAuthCompletionRequiresBrowserAndSameOwner(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	cfg := &config.Config{JWT: config.JWTConfig{Secret: "test-secret"}}
	cfg.Auth.PublicOrigin = "https://example.com"
	cfg.Auth.PublicRegistration = true
	ur := repository.NewUserRepository(db)
	a, e := ur.CreateAdmin("owner-a", "password")
	if e != nil {
		t.Fatal(e)
	}
	b, e := ur.CreateAdmin("owner-b", "password")
	if e != nil {
		t.Fatal(e)
	}
	h := NewAuthHandler(cfg, ur, nil)
	repo := repository.NewAccountAuthRepository(db)
	p := NewAccountAuthHandler(h, repo)
	router := gin.New()
	router.POST("/exchange", p.OAuthExchange)
	browser := randomAuthToken()
	ticket := randomAuthToken()
	f := accountOAuthFlow{Provider: "google", Subject: "external-one", BindUserID: a.ID, ReturnTo: "/settings"}
	if e := repo.PutFlow(context.Background(), authHash(ticket), "completion", authHash(browser), f); e != nil {
		t.Fatal(e)
	}
	token, _ := h.generateToken(b)
	req := httptest.NewRequest("POST", "/exchange", strings.NewReader(`{"ticket":"`+ticket+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.AddCookie(&http.Cookie{Name: authBrowserCookie, Value: browser})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != 409 {
		t.Fatalf("switched account accepted: %d %s", w.Code, w.Body.String())
	}
	rows, _ := repo.Identities(context.Background(), a.ID)
	if len(rows) != 0 {
		t.Fatal("identity bound before checking active owner")
	}
	// Wrong browser cannot consume a ticket. Original browser can complete it once.
	ticket = randomAuthToken()
	f.BindUserID = 0
	if e := repo.PutFlow(context.Background(), authHash(ticket), "completion", authHash(browser), f); e != nil {
		t.Fatal(e)
	}
	request := func(cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/exchange", strings.NewReader(`{"ticket":"`+ticket+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: authBrowserCookie, Value: cookie})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	if w := request(randomAuthToken()); w.Code != 400 {
		t.Fatal("wrong browser accepted")
	}
	if w := request(browser); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(browser); w.Code != 400 {
		t.Fatal("completion replay accepted")
	}
}
func TestSafeAuthReturns(t *testing.T) {
	for _, s := range []string{"//evil.test", "https://evil.test", "/\\evil.test", "/admin", "/auth/complete", "/%2f%2fevil.test"} {
		if safeAuthReturn(s) != "/articles" {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"/capture?url=https%3A%2F%2Fexample.com", "/feeds?add=1&source=a", "/settings"} {
		if safeAuthReturn(s) != s {
			t.Fatal(s)
		}
	}
}
func TestEmailReadinessRequiresConfiguredHumanVerification(t *testing.T) {
	cfg := &config.Config{}
	cfg.Auth.PublicOrigin = "https://example.com"
	cfg.Auth.OTPSecret = strings.Repeat("s", 32)
	cfg.Auth.SMTPHost = "smtp.example.com"
	cfg.Auth.SMTPFrom = "sender@example.com"
	h := NewAccountAuthHandler(NewAuthHandler(cfg, nil, nil), nil)
	if h.emailReady() {
		t.Fatal("email advertised with unconfigured human verification")
	}
}

func TestEmailBindingPreciseErrors(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	cfg := &config.Config{JWT: config.JWTConfig{Secret: "test"}}
	cfg.Auth.PublicOrigin = "https://example.com"
	cfg.Auth.OTPSecret = strings.Repeat("s", 32)
	cfg.Auth.SMTPHost = "smtp.example.com"
	cfg.Auth.SMTPFrom = "sender@example.com"
	cfg.Auth.TurnstileSiteKey = "site"
	cfg.Auth.TurnstileSecret = "secret"
	cfg.Auth.TurnstileHostnames = []string{"example.com"}
	users := repository.NewUserRepository(db)
	newOwner := func(name string) *model.User {
		t.Helper()
		u, err := users.CreateAdmin(name, "password")
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	owner, other, fresh := newOwner("binding-owner"), newOwner("binding-other"), newOwner("binding-fresh")
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO account_identities(provider,subject,user_id,email) VALUES('email','bound@example.com',$1,'bound@example.com'),('email','owned@example.com',$2,'owned@example.com')`, other.ID, owner.ID)
	auth := NewAuthHandler(cfg, users, nil)
	auth.registrationVerifier = &proofVerifier{}
	repo := repository.NewAccountAuthRepository(db)
	h := NewAccountAuthHandler(auth, repo)
	var delivered []string
	var sentCode string
	h.sendEmail = func(_ context.Context, email, code string) error {
		delivered = append(delivered, email)
		sentCode = code
		return nil
	}
	r := gin.New()
	r.POST("/bind/send", auth.AuthMiddleware(), h.BindEmailCode)
	r.POST("/bind/verify", auth.AuthMiddleware(), h.BindEmailVerify)
	r.POST("/public/send", h.EmailCode)
	r.POST("/public/verify", h.EmailVerify)
	post := func(path string, user *model.User, body string, status int, code string) map[string]any {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if user != nil {
			token, err := auth.generateToken(user)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var resp map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if w.Code != status || (code != "" && (resp["code"] != code || resp["error"] == "")) {
			t.Fatalf("%s: got %d %s, want %d %s", path, w.Code, w.Body, status, code)
		}
		return resp
	}
	post("/bind/send", fresh, `{"email":" Bound@Example.COM "}`, 409, "email_already_bound")
	post("/bind/send", owner, `{"email":" Owned@Example.COM "}`, 409, "email_already_bound_self")
	post("/bind/send", owner, `{"email":"unused@example.com"}`, 409, "email_account_already_bound")
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM account_email_challenges`).Scan(&count); err != nil || count != 0 || len(delivered) != 0 {
		t.Fatalf("conflicting send created challenges=%d deliveries=%v err=%v", count, delivered, err)
	}
	// Public login can still send to and resolve this already bound address.
	public := post("/public/send", nil, `{"email":"Bound@Example.COM","captcha_response":"fresh-proof"}`, 200, "")
	post("/public/verify", nil, fmt.Sprintf(`{"challenge_id":%q,"code":%q}`, public["challenge_id"], sentCode), 200, "")
	newChallenge := func(email string, ownerID int) string {
		t.Helper()
		id := randomAuthToken()
		exec(`INSERT INTO account_email_challenges(id,email,code_hash,ip_hash,bind_user_id) VALUES($1,$2,$3,'fixture',$4)`, id, email, h.keyedHash(id+":123456"), ownerID)
		return id
	}
	verify := func(user *model.User, id, otp string, status int, code string) {
		t.Helper()
		post("/bind/verify", user, fmt.Sprintf(`{"challenge_id":%q,"code":%q}`, id, otp), status, code)
	}
	checkState := func(id string, wantAttempts int, wantConsumed bool) {
		t.Helper()
		var attempts int
		var consumed bool
		if err := db.QueryRow(`SELECT attempts, consumed FROM account_email_challenges WHERE id=$1`, id).Scan(&attempts, &consumed); err != nil || attempts != wantAttempts || consumed != wantConsumed {
			t.Fatalf("attempts=%d consumed=%v err=%v", attempts, consumed, err)
		}
	}
	conflict := newChallenge(" Bound@Example.COM ", fresh.ID)
	verify(owner, conflict, "123456", 400, "email_code_expired")
	verify(fresh, conflict, "000000", 409, "email_already_bound")
	checkState(conflict, 0, false)
	self := newChallenge("owned@example.com", owner.ID)
	verify(owner, self, "123456", 409, "email_already_bound_self")
	checkState(self, 0, false)
	slot := newChallenge("another@example.com", owner.ID)
	verify(owner, slot, "123456", 409, "email_account_already_bound")
	checkState(slot, 0, false)
	verify(fresh, "missing", "123456", 400, "email_code_expired")
	expired := newChallenge("expired@example.com", fresh.ID)
	exec(`UPDATE account_email_challenges SET expires_at=now()-interval '1 second' WHERE id=$1`, expired)
	verify(fresh, expired, "123456", 400, "email_code_expired")
	checkState(expired, 0, false)

	// Force a competing insert after the preflight reads. The real unique
	// constraint rejects the second insert and both writes must roll back.
	exec(fmt.Sprintf(`CREATE FUNCTION email_binding_test_race() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF pg_trigger_depth() = 1 AND NEW.subject = 'race@example.com' THEN
			INSERT INTO account_identities(provider,subject,user_id,email) VALUES(NEW.provider,NEW.subject,%d,NEW.email);
		ELSIF pg_trigger_depth() = 1 AND NEW.subject = 'slot-race@example.com' THEN
			INSERT INTO account_identities(provider,subject,user_id,email) VALUES(NEW.provider,'competing@example.com',NEW.user_id,'competing@example.com');
		END IF; RETURN NEW; END; $$;
		CREATE TRIGGER email_binding_test_race BEFORE INSERT ON account_identities FOR EACH ROW EXECUTE FUNCTION email_binding_test_race()`, newOwner("binding-race").ID))
	race := newChallenge("race@example.com", fresh.ID)
	verify(fresh, race, "123456", 409, "email_already_bound")
	checkState(race, 0, false)
	if err := db.QueryRow(`SELECT count(*) FROM account_identities WHERE subject='race@example.com'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("race should roll back, count=%d err=%v", count, err)
	}

	slotRace := newChallenge("slot-race@example.com", fresh.ID)
	verify(fresh, slotRace, "123456", 409, "email_account_already_bound")
	checkState(slotRace, 0, false)

	free := post("/bind/send", fresh, `{"email":" Unused@Example.COM "}`, 200, "")["challenge_id"].(string)
	if len(delivered) != 2 || delivered[1] != "unused@example.com" {
		t.Fatalf("wrong deliveries: %v", delivered)
	}
	post("/bind/send", fresh, `{"email":"unused@example.com"}`, 429, "email_code_rate_limited")
	verify(fresh, free, "abcdef", 400, "email_code_incorrect")
	checkState(free, 0, false)
	wrong := "000000"
	if wrong == sentCode {
		wrong = "000001"
	}
	verify(fresh, free, wrong, 400, "email_code_incorrect")
	checkState(free, 1, false)
	verify(fresh, free, sentCode, 200, "")
	checkState(free, 1, true)
	verify(fresh, free, sentCode, 400, "email_code_expired")
	var normalized string
	if err := db.QueryRow(`SELECT subject FROM account_identities WHERE provider='email' AND user_id=$1`, fresh.ID).Scan(&normalized); err != nil || normalized != "unused@example.com" {
		t.Fatalf("binding=%q err=%v", normalized, err)
	}
}

func TestEmailBindingBusinessErrorsPreserveAuthenticatedSession(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	cfg := &config.Config{JWT: config.JWTConfig{Secret: "session-preserved"}}
	cfg.Auth.PublicOrigin = "https://example.com"
	cfg.Auth.OTPSecret = strings.Repeat("s", 32)
	cfg.Auth.SMTPHost = "smtp.example.com"
	cfg.Auth.SMTPFrom = "sender@example.com"
	cfg.Auth.TurnstileSiteKey = "site"
	cfg.Auth.TurnstileSecret = "secret"
	cfg.Auth.TurnstileHostnames = []string{"example.com"}
	users := repository.NewUserRepository(db)
	owner, err := users.CreateAdmin("binding-owner", "password")
	if err != nil {
		t.Fatal(err)
	}
	auth := NewAuthHandler(cfg, users, nil)
	repo := repository.NewAccountAuthRepository(db)
	h := NewAccountAuthHandler(auth, repo)
	r := gin.New()
	r.Use(auth.AuthMiddleware())
	r.POST("/binding", h.BindEmailVerify)
	r.GET("/me", auth.GetMe)
	token, err := auth.generateToken(owner)
	if err != nil {
		t.Fatal(err)
	}
	id := randomAuthToken()
	if err = repo.CreateEmailChallenge(context.Background(), id, "bound@example.com", h.keyedHash(id+":123456"), "ip", owner.ID); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for _, code := range []string{"bad", "000000"} {
		w := request("POST", "/binding", `{"challenge_id":"`+id+`","code":"`+code+`"}`)
		if w.Code != 400 {
			t.Fatalf("business error uses session-invalidating status %d: %s", w.Code, w.Body.String())
		}
	}
	var attempts int
	if err = db.QueryRow(`SELECT attempts FROM account_email_challenges WHERE id=$1`, id).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("wrong code must spend one guess: %d %v", attempts, err)
	}
	if _, err = db.Exec(`UPDATE account_email_challenges SET expires_at=now()-interval '1 second' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if w := request("POST", "/binding", `{"challenge_id":"`+id+`","code":"123456"}`); w.Code != 400 {
		t.Fatalf("expired binding status %d", w.Code)
	}
	if w := request("GET", "/me", ""); w.Code != 200 {
		t.Fatalf("valid session changed: %d %s", w.Code, w.Body.String())
	}
}
