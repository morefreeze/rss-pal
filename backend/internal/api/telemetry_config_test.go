package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/gin-gonic/gin"
)

func TestTelemetryConfigHandler_DisabledByDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/public/telemetry-config", NewTelemetryConfigHandler(config.TelemetryConfig{}).Get)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/public/telemetry-config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Fatalf("unexpected Cache-Control %q", got)
	}
	var body TelemetryConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Umami.Enabled || body.RUM.Enabled {
		t.Fatalf("expected both disabled, got %+v", body)
	}
}

func TestTelemetryConfigHandler_ValidatesAndServesPublicConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/public/telemetry-config", NewTelemetryConfigHandler(config.TelemetryConfig{
		UmamiWebsiteID:    "550e8400-e29b-41d4-a716-446655440000",
		UmamiScriptURL:    "/u/s.js",
		UmamiHostURL:      "/u",
		UmamiDomains:      "rss.morefreeze.top, r.morefreeze.top, invalid domain!",
		TencentRUMID:      "XVDLdIgKkw10evRRRO",
		TencentRUMHostURL: "https://rumt-zh.com/",
		TencentRUMEnv:     "production",
	}).Get)

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/public/telemetry-config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var body TelemetryConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !body.Umami.Enabled || body.Umami.WebsiteID != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("unexpected umami config: %+v", body.Umami)
	}
	if body.Umami.Domains != "rss.morefreeze.top,r.morefreeze.top" {
		t.Fatalf("unexpected sanitized domains: %q", body.Umami.Domains)
	}
	if !body.RUM.Enabled || body.RUM.ID != "XVDLdIgKkw10evRRRO" || body.RUM.HostURL != "https://rumt-zh.com" {
		t.Fatalf("unexpected rum config: %+v", body.RUM)
	}
}

func TestTelemetryConfigHandler_RejectsUnsafeURLsAndIDs(t *testing.T) {
	resp := buildTelemetryConfigResponse(config.TelemetryConfig{
		UmamiWebsiteID:    "550e8400-e29b-41d4-a716-446655440000",
		UmamiScriptURL:    "javascript:alert(1)",
		UmamiHostURL:      "//evil.example/u",
		TencentRUMID:      "bad id with spaces",
		TencentRUMHostURL: "http://insecure.example",
	})
	if resp.Umami.Enabled {
		t.Fatalf("unsafe script/host URLs must disable umami: %+v", resp.Umami)
	}
	if resp.RUM.Enabled {
		t.Fatalf("unsafe rum id/url must disable rum: %+v", resp.RUM)
	}
}
