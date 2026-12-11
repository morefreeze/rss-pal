package zaiquota

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"

	"github.com/bytedance/rss-pal/internal/config"
)

type discoveredKey struct {
	ID            string
	RawKey        string
	MaskedKey     string
	Origin        string
	EndpointLabel string
	Sources       []string
}

// MaskKey masks an API key so raw credentials are never exposed in responses
// or logs. Keys >= 12 chars keep first 4 and last 4; 5..11 chars keep last 4;
// shorter keys become "***".
func MaskKey(key string) string {
	key = strings.TrimSpace(key)
	if len(key) >= 12 {
		return key[:4] + "..." + key[len(key)-4:]
	}
	if len(key) > 4 {
		return "***" + key[len(key)-4:]
	}
	return "***"
}

// KeyID returns the first 8 hex chars of sha256(origin + ":" + key).
func KeyID(origin, key string) string {
	sum := sha256.Sum256([]byte(origin + ":" + key))
	return hex.EncodeToString(sum[:])[:8]
}

// zaiOriginFromURL extracts a permitted Z.AI / BigModel monitor origin from a
// configured URL. Only api.z.ai and open.bigmodel.cn are permitted.
func zaiOriginFromURL(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.z.ai":
		return OriginGlobal, true
	case "open.bigmodel.cn":
		return OriginChina, true
	default:
		return "", false
	}
}

func hostFromOrigin(origin string) string {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" {
		return origin
	}
	return u.Hostname()
}

func endpointLabelFromURL(rawURL, origin string) string {
	host := hostFromOrigin(origin)
	if origin == OriginChina {
		return fmt.Sprintf("智谱 BigModel (%s)", host)
	}
	if strings.Contains(strings.ToLower(rawURL), "/api/coding/") {
		return fmt.Sprintf("Z.AI Coding Plan (%s)", host)
	}
	return fmt.Sprintf("Z.AI (%s)", host)
}

// discoverKeys collects all unique Z.AI API keys from platform_ai_config and
// environment variables, deduplicating by (origin, sha256(key)) and merging
// source labels. It also returns the platform_ai_config revision (-1 if
// unavailable).
func discoverKeys(ctx context.Context, routing RoutingProvider, env EnvConfig) ([]discoveredKey, int64) {
	var result []discoveredKey
	indexByDedup := map[string]int{}

	add := func(origin, endpointLabel, sourceLabel, rawKeys string) {
		for _, key := range config.SplitAPIKeys(rawKeys) {
			keyHash := sha256.Sum256([]byte(key))
			dedup := origin + "|" + hex.EncodeToString(keyHash[:])
			if idx, exists := indexByDedup[dedup]; exists {
				if !containsString(result[idx].Sources, sourceLabel) {
					result[idx].Sources = append(result[idx].Sources, sourceLabel)
				}
				continue
			}
			indexByDedup[dedup] = len(result)
			result = append(result, discoveredKey{
				ID:            KeyID(origin, key),
				RawKey:        key,
				MaskedKey:     MaskKey(key),
				Origin:        origin,
				EndpointLabel: endpointLabel,
				Sources:       []string{sourceLabel},
			})
		}
	}

	var configRev int64 = -1
	// a) DB-backed platform_ai_config for provider "zai".
	if routing != nil {
		if pc, err := routing.ProviderCredential(ctx, "zai"); err == nil {
			configRev = pc.Revision
			if origin, ok := zaiOriginFromURL(pc.BaseURL); ok && pc.APIKey != "" {
				epName := pc.EndpointName
				if epName == "" {
					epName = "Z.AI"
				}
				label := fmt.Sprintf("%s (%s)", epName, hostFromOrigin(origin))
				source := fmt.Sprintf("AI 路由 (%s)", epName)
				add(origin, label, source, pc.APIKey)
			}
		}
	}

	// b) Primary env CLAUDE_API_KEY when CLAUDE_BASE_URL targets Z.AI / BigModel.
	if origin, ok := zaiOriginFromURL(env.ClaudeBaseURL); ok && env.ClaudeAPIKey != "" {
		add(origin, endpointLabelFromURL(env.ClaudeBaseURL, origin), "主环境变量 (CLAUDE_API_KEY)", env.ClaudeAPIKey)
	}

	// c) Fallback env AI_FALLBACK_API_KEY when AI_FALLBACK_BASE_URL targets Z.AI / BigModel.
	if origin, ok := zaiOriginFromURL(env.FailoverBaseURL); ok && env.FailoverAPIKey != "" {
		add(origin, endpointLabelFromURL(env.FailoverBaseURL, origin), "备用模型 (AI_FALLBACK_API_KEY)", env.FailoverAPIKey)
	}

	// d) Web Reader env ZAI_READER_API_KEY (default origin api.z.ai unless MCP URL is open.bigmodel.cn).
	if strings.TrimSpace(env.ReaderAPIKey) != "" {
		origin := OriginGlobal
		if parsed, ok := zaiOriginFromURL(env.ReaderMCPURL); ok {
			origin = parsed
		}
		add(origin, endpointLabelFromURL(env.ReaderMCPURL, origin), "Web Reader (ZAI_READER_API_KEY)", env.ReaderAPIKey)
	}

	return result, configRev
}

func containsString(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}
