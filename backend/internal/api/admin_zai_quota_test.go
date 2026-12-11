package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/airouting"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/zaiquota"
	"github.com/gin-gonic/gin"
)

type zaiRoundTripFunc func(*http.Request) (*http.Response, error)

func (f zaiRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestAdminZAIQuotaHandlerContractAndRefresh(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secretKey = "zai-secret-12345678-wxyz"
	var calls atomic.Int32

	hc := &http.Client{
		Transport: zaiRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			n := calls.Add(1)
			body := `{"code":200,"success":true,"data":{"level":"pro","limits":[{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":42,"usage":40000000,"currentValue":16800000,"remaining":23200000,"nextResetTime":1797465600000},{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":18},{"type":"TIME_LIMIT","unit":5,"number":1,"percentage":5,"usage":1000,"currentValue":50,"remaining":950,"usageDetails":[{"modelCode":"web-reader","usage":50}]}]}}`
			if n > 1 {
				body = `{"code":200,"success":true,"data":{"level":"pro","limits":[{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":55}]}}`
			}
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	fixedNow := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	svc := zaiquota.NewService(nil, zaiquota.EnvConfig{
		ClaudeAPIKey:  secretKey,
		ClaudeBaseURL: "https://api.z.ai/api/coding/paas/v4",
	}).WithHTTPClient(hc).WithClock(func() time.Time { return fixedNow })

	h := NewAdminZAIQuotaHandler(svc)
	r := gin.New()
	r.GET("/api/admin/ai/zai-quota", h.Get)

	// First request: cold fetch.
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api/admin/ai/zai-quota", nil))
	if w1.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w1.Code, w1.Body.String())
	}
	if w1.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", w1.Header().Get("Cache-Control"))
	}
	if strings.Contains(w1.Body.String(), secretKey) {
		t.Fatal("raw API key leaked in HTTP response")
	}

	var snap1 zaiquota.Snapshot
	if err := json.Unmarshal(w1.Body.Bytes(), &snap1); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if snap1.Cached || snap1.CacheTTLSeconds != 120 || len(snap1.Keys) != 1 {
		t.Fatalf("unexpected snap1: %+v", snap1)
	}
	if snap1.Keys[0].MaskedKey != "zai-...wxyz" || snap1.Keys[0].Status != zaiquota.StatusOK || snap1.Keys[0].Weekly.Percentage != 42 {
		t.Fatalf("unexpected key[0]: %+v", snap1.Keys[0])
	}

	// Second request without refresh: served from cache.
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/api/admin/ai/zai-quota", nil))
	var snap2 zaiquota.Snapshot
	if err := json.Unmarshal(w2.Body.Bytes(), &snap2); err != nil {
		t.Fatal(err)
	}
	if !snap2.Cached || calls.Load() != 1 {
		t.Fatalf("expected cached response (cached=%v, calls=%d)", snap2.Cached, calls.Load())
	}

	// Third request with ?refresh=1: bypasses cache.
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, httptest.NewRequest(http.MethodGet, "/api/admin/ai/zai-quota?refresh=1", nil))
	var snap3 zaiquota.Snapshot
	if err := json.Unmarshal(w3.Body.Bytes(), &snap3); err != nil {
		t.Fatal(err)
	}
	if snap3.Cached || calls.Load() != 2 || snap3.Keys[0].Weekly.Percentage != 55 {
		t.Fatalf("expected refreshed response: %+v (calls=%d)", snap3, calls.Load())
	}
}

func TestAdminZAIQuotaRequiresAuthAndAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("unauthenticated returns 401", func(t *testing.T) {
		adminAI := NewAdminAIHandler(nil, nil)
		quotaHandler := NewAdminZAIQuotaHandler(zaiquota.NewService(nil, zaiquota.EnvConfig{}))
		r := gin.New()
		g := r.Group("/api/admin/ai", adminAI.RequireAdmin)
		g.GET("/zai-quota", quotaHandler.Get)

		wUnauth := httptest.NewRecorder()
		r.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/api/admin/ai/zai-quota", nil))
		if wUnauth.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated status = %d, want 401", wUnauth.Code)
		}
	})

	t.Run("db-backed admin returns 200 and non-admin returns 403", func(t *testing.T) {
		db, done := testdb.New(t)
		defer done()
		var id int
		if err := db.QueryRow(`INSERT INTO users(username,password_hash,is_admin) VALUES('zai-quota-admin','x',true) RETURNING id`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		store := airouting.NewStore(db, "secret", "", "https://api.z.ai/api/coding/paas/v4", "glm-5.3")
		adminAIWithDB := NewAdminAIHandler(db, store)
		quotaWithDB := NewAdminZAIQuotaHandler(zaiquota.NewService(store, zaiquota.EnvConfig{}))

		rDB := gin.New()
		rDB.Use(func(c *gin.Context) { c.Set("userID", id) })
		gDB := rDB.Group("/api/admin/ai", adminAIWithDB.RequireAdmin)
		gDB.GET("/zai-quota", quotaWithDB.Get)

		wAdmin := httptest.NewRecorder()
		rDB.ServeHTTP(wAdmin, httptest.NewRequest(http.MethodGet, "/api/admin/ai/zai-quota", nil))
		if wAdmin.Code != http.StatusOK {
			t.Fatalf("admin status = %d, body = %s", wAdmin.Code, wAdmin.Body.String())
		}

		if _, err := db.Exec(`UPDATE users SET is_admin=false WHERE id=$1`, id); err != nil {
			t.Fatal(err)
		}
		wForbidden := httptest.NewRecorder()
		rDB.ServeHTTP(wForbidden, httptest.NewRequest(http.MethodGet, "/api/admin/ai/zai-quota", nil))
		if wForbidden.Code != http.StatusForbidden {
			t.Fatalf("non-admin status = %d, want 403", wForbidden.Code)
		}
	})
}
