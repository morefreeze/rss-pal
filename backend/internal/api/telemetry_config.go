package api

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/gin-gonic/gin"
)

var (
	telemetrySafeID  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	telemetrySafeEnv = regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`)
	telemetryDomain  = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)
)

type TelemetryConfigResponse struct {
	Umami UmamiClientConfig `json:"umami"`
	RUM   RUMClientConfig   `json:"rum"`
}

type UmamiClientConfig struct {
	Enabled   bool   `json:"enabled"`
	WebsiteID string `json:"website_id,omitempty"`
	ScriptURL string `json:"script_url,omitempty"`
	HostURL   string `json:"host_url,omitempty"`
	Domains   string `json:"domains,omitempty"`
}

type RUMClientConfig struct {
	Enabled bool   `json:"enabled"`
	ID      string `json:"id,omitempty"`
	HostURL string `json:"host_url,omitempty"`
	Env     string `json:"env,omitempty"`
}

type TelemetryConfigHandler struct {
	response TelemetryConfigResponse
}

func NewTelemetryConfigHandler(cfg config.TelemetryConfig) *TelemetryConfigHandler {
	return &TelemetryConfigHandler{
		response: buildTelemetryConfigResponse(cfg),
	}
}

func (h *TelemetryConfigHandler) Get(c *gin.Context) {
	c.Header("Cache-Control", "public, max-age=300")
	c.JSON(http.StatusOK, h.response)
}

func buildTelemetryConfigResponse(cfg config.TelemetryConfig) TelemetryConfigResponse {
	resp := TelemetryConfigResponse{}

	websiteID := strings.TrimSpace(cfg.UmamiWebsiteID)
	scriptURL := sanitizeRelativeOrHTTPSURL(cfg.UmamiScriptURL, "/u/s.js")
	hostURL := sanitizeRelativeOrHTTPSURL(cfg.UmamiHostURL, "/u")
	if telemetrySafeID.MatchString(websiteID) && scriptURL != "" && hostURL != "" {
		resp.Umami = UmamiClientConfig{
			Enabled:   true,
			WebsiteID: websiteID,
			ScriptURL: scriptURL,
			HostURL:   hostURL,
			Domains:   sanitizeDomainList(cfg.UmamiDomains),
		}
	}

	rumID := strings.TrimSpace(cfg.TencentRUMID)
	rumHostURL := sanitizeHTTPSURL(cfg.TencentRUMHostURL, "https://rumt-zh.com")
	rumEnv := strings.TrimSpace(cfg.TencentRUMEnv)
	if !telemetrySafeEnv.MatchString(rumEnv) {
		rumEnv = "production"
	}
	if telemetrySafeID.MatchString(rumID) && rumHostURL != "" {
		resp.RUM = RUMClientConfig{
			Enabled: true,
			ID:      rumID,
			HostURL: rumHostURL,
			Env:     rumEnv,
		}
	}

	return resp
}

func sanitizeRelativeOrHTTPSURL(raw, fallback string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		v = fallback
	}
	if strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//") && !strings.ContainsAny(v, " \t\r\n") {
		return v
	}
	return sanitizeHTTPSURL(v, "")
}

func sanitizeHTTPSURL(raw, fallback string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		v = fallback
	}
	parsed, err := url.Parse(v)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	return strings.TrimRight(parsed.String(), "/")
}

func sanitizeDomainList(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	parts := strings.Split(raw, ",")
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		d := strings.TrimSpace(part)
		if telemetryDomain.MatchString(d) {
			cleaned = append(cleaned, d)
		}
	}
	return strings.Join(cleaned, ",")
}
