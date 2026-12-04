package api

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/gin-gonic/gin"
)

func TestMobilePushPreferences(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	users := repository.NewUserRepository(db)
	accounts := repository.NewAccountAuthRepository(db)
	owner, _, err := accounts.ResolveIdentity(context.Background(), "email", "push@example.com", "push@example.com", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := accounts.ResolveIdentity(context.Background(), "email", "other-push@example.com", "other-push@example.com", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	auth := NewAuthHandler(&config.Config{JWT: config.JWTConfig{Secret: "push-test"}}, users, nil)
	user, err := users.FindByID(owner)
	if err != nil {
		t.Fatal(err)
	}
	token, _ := auth.generateToken(user)
	otherUser, err := users.FindByID(other)
	if err != nil {
		t.Fatal(err)
	}
	otherToken, _ := auth.generateToken(otherUser)
	h := NewMobilePushHandler(db)
	r := gin.New()
	r.Use(auth.AuthMiddleware(), RLSTxMiddleware(db))
	r.POST("/status", h.Status)
	r.PUT("/push", h.Enroll)
	r.PATCH("/preferences", h.UpdatePreferences)
	request := func(method, path, body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := request("PATCH", "/preferences", "{}", ""); w.Code != 401 {
		t.Fatalf("unauthenticated %d", w.Code)
	}
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := "https://web.push.apple.com/api-test"
	sub := map[string]any{"endpoint": endpoint, "keys": map[string]string{"auth": base64.RawURLEncoding.EncodeToString(make([]byte, 16)), "p256dh": base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())}}
	b, _ := json.Marshal(sub)
	if w := request("PUT", "/push", string(b), token); w.Code != 200 {
		t.Fatalf("enroll %d %s", w.Code, w.Body.String())
	}
	body := `{"endpoint":"` + endpoint + `"}`
	check := func(frequency string, quiet bool) {
		w := request("POST", "/status", body, token)
		var data map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || w.Code != 200 || data["frequency"] != frequency || data["quiet_hours_enabled"] != quiet || data["active"] != true {
			t.Fatalf("status %s %v", w.Body.String(), err)
		}
	}
	check("daily_2", true)
	patch := `{"endpoint":"` + endpoint + `","frequency":"daily_1","quiet_hours_enabled":false,"quiet_start_hour":23,"quiet_end_hour":7}`
	if w := request("PATCH", "/preferences", patch, token); w.Code != 200 {
		t.Fatalf("patch %d %s", w.Code, w.Body.String())
	}
	check("daily_1", false)
	for _, fields := range []string{`"frequency":"bad"`, `"quiet_start_hour":24`, `"quiet_end_hour":-1`, `"frequency":"daily_1","quiet_hours_enabled":true,"quiet_start_hour":8,"quiet_end_hour":10`} {
		if w := request("PATCH", "/preferences", `{"endpoint":"`+endpoint+`",`+fields+`}`, token); w.Code != 400 {
			t.Fatalf("invalid patch %d %s", w.Code, w.Body.String())
		}
	}
	check("daily_1", false)
	if w := request("PATCH", "/preferences", patch, otherToken); w.Code != 404 {
		t.Fatalf("cross-account patch %d %s", w.Code, w.Body.String())
	}
	if w := request("PUT", "/push", string(b), otherToken); w.Code != 409 {
		t.Fatalf("cross-account enroll %d", w.Code)
	}
	sub["frequency"] = "invalid"
	b, _ = json.Marshal(sub)
	if w := request("PUT", "/push", string(b), token); w.Code != 400 {
		t.Fatalf("invalid enroll %d", w.Code)
	}
}
