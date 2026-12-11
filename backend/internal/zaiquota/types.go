package zaiquota

import (
	"context"
	"time"

	"github.com/bytedance/rss-pal/internal/airouting"
)

const (
	StatusOK           = "ok"
	StatusNoCodingPlan = "no_coding_plan"
	StatusUnavailable  = "unavailable"
	StatusError        = "error"

	OriginGlobal = "https://api.z.ai"
	OriginChina  = "https://open.bigmodel.cn"

	DefaultCacheTTL       = 120 * time.Second
	DefaultRequestTimeout = 10 * time.Second
	DefaultMaxConcurrency = 4
)

// RoutingProvider abstracts airouting.Store for reading the DB-backed Z.AI
// provider credentials and revision.
type RoutingProvider interface {
	ProviderCredential(ctx context.Context, provider string) (airouting.ProviderCredential, error)
}

// EnvConfig holds environment-sourced AI credential settings used to discover
// Z.AI keys outside platform_ai_config.
type EnvConfig struct {
	ClaudeAPIKey    string
	ClaudeBaseURL   string
	FailoverAPIKey  string
	FailoverBaseURL string
	ReaderAPIKey    string
	ReaderMCPURL    string
}

// Snapshot is the JSON response returned by GET /api/admin/ai/zai-quota.
type Snapshot struct {
	FetchedAt       time.Time  `json:"fetched_at"`
	Cached          bool       `json:"cached"`
	CacheTTLSeconds int        `json:"cache_ttl_seconds"`
	Keys            []KeyQuota `json:"keys"`
}

// KeyQuota holds the discovered metadata and latest Z.AI quota snapshot for a
// single unique (origin, key) pair.
type KeyQuota struct {
	ID            string       `json:"id"`
	MaskedKey     string       `json:"masked_key"`
	Origin        string       `json:"origin"`
	EndpointLabel string       `json:"endpoint_label"`
	Sources       []string     `json:"sources"`
	Status        string       `json:"status"`
	Error         string       `json:"error"`
	PlanLevel     string       `json:"plan_level,omitempty"`
	Weekly        *QuotaWindow `json:"weekly,omitempty"`
	FiveHour      *QuotaWindow `json:"five_hour,omitempty"`
	MCPMonthly    *MCPQuota    `json:"mcp_monthly,omitempty"`
}

// QuotaWindow represents a token or credit usage window (weekly or 5-hour).
type QuotaWindow struct {
	Percentage   int    `json:"percentage"`
	Usage        *int64 `json:"usage,omitempty"`
	CurrentValue *int64 `json:"current_value,omitempty"`
	Remaining    *int64 `json:"remaining,omitempty"`
	NextResetAt  string `json:"next_reset_at,omitempty"`
}

// MCPQuota represents the monthly MCP tool quota (TIME_LIMIT).
type MCPQuota struct {
	Percentage   int              `json:"percentage"`
	Usage        *int64           `json:"usage,omitempty"`
	CurrentValue *int64           `json:"current_value,omitempty"`
	Remaining    *int64           `json:"remaining,omitempty"`
	NextResetAt  string           `json:"next_reset_at,omitempty"`
	Details      []MCPUsageDetail `json:"details,omitempty"`
}

// MCPUsageDetail is a per-tool usage breakdown entry inside MCPQuota.
type MCPUsageDetail struct {
	ModelCode string `json:"model_code"`
	Usage     int64  `json:"usage"`
}
