package config

import (
	"errors"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultAdaptionBaseURL = "https://api.prod.adaptionlabs.ai/api/v1"
	DefaultAdaptionModel   = "glm-5.3-flash"
)

// AdaptionConfig controls the optional zero-UI-config Adaption Labs priority
// channel. Enabled solely when ADAPTION_API_KEY is non-empty; when unset,
// existing platform AI routing and fallback behavior remain unchanged.
type AdaptionConfig struct {
	APIKey  string
	BaseURL string
	Model   string
}

func loadAdaption() AdaptionConfig {
	baseURL := strings.TrimRight(strings.TrimSpace(getEnv("ADAPTION_BASE_URL", "")), "/")
	if baseURL == "" {
		baseURL = DefaultAdaptionBaseURL
	}
	model := strings.TrimSpace(getEnv("ADAPTION_MODEL", ""))
	if model == "" {
		model = DefaultAdaptionModel
	}
	return AdaptionConfig{
		APIKey:  getEnv("ADAPTION_API_KEY", ""),
		BaseURL: baseURL,
		Model:   model,
	}
}

func (c AdaptionConfig) Enabled() bool { return len(SplitAPIKeys(c.APIKey)) > 0 }

// Validate checks AdaptionConfig without echoing any supplied values.
// When ADAPTION_API_KEY is unset, Adaption is disabled and always valid.
func (c AdaptionConfig) Validate() error {
	if !c.Enabled() {
		return nil
	}
	baseURL := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultAdaptionBaseURL
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("ADAPTION_BASE_URL must be an HTTP(S) endpoint without credentials, query or fragment")
	}
	model := strings.TrimSpace(c.Model)
	if model == "" {
		model = DefaultAdaptionModel
	}
	if strings.ContainsAny(model, "\r\n\t ") {
		return errors.New("ADAPTION_MODEL must not contain whitespace")
	}
	return nil
}

// FailoverConfig applies only to platform clients. Personal clients must never
// inherit the platform's fallback credentials.
type FailoverConfig struct {
	Provider         string
	BaseURL          string
	APIKey           string
	Model            string
	FailureThreshold int
	Cooldown         time.Duration
	KeyCooldown      time.Duration
}

func loadFailover() FailoverConfig {
	return FailoverConfig{
		Provider:         strings.ToLower(strings.TrimSpace(getEnv("AI_FALLBACK_PROVIDER", ""))),
		BaseURL:          strings.TrimRight(strings.TrimSpace(getEnv("AI_FALLBACK_BASE_URL", "")), "/"),
		APIKey:           getEnv("AI_FALLBACK_API_KEY", ""),
		Model:            strings.TrimSpace(getEnv("AI_FALLBACK_MODEL", "")),
		FailureThreshold: getEnvIntBounded("AI_CIRCUIT_FAILURE_THRESHOLD", 3, 1, 100),
		Cooldown:         positiveDuration("AI_CIRCUIT_COOLDOWN", 30*time.Second),
		KeyCooldown:      positiveDuration("AI_KEY_COOLDOWN", 30*time.Second),
	}
}

func (c FailoverConfig) Enabled() bool { return c.Provider != "" }

// Validate without including any supplied value: URLs and provider responses
// can contain credentials. Partial configurations fail startup, never silently
// select an unintended provider.
func (c FailoverConfig) Validate() error {
	if !c.Enabled() && c.BaseURL == "" && c.APIKey == "" && c.Model == "" {
		return nil
	}
	if c.Provider != "openai" && c.Provider != "openai-compatible" && c.Provider != "anthropic" {
		return errors.New("AI_FALLBACK_PROVIDER must be openai, openai-compatible or anthropic")
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return errors.New("AI_FALLBACK_BASE_URL must be an HTTP(S) endpoint without credentials, query or fragment")
	}
	if len(SplitAPIKeys(c.APIKey)) == 0 || c.Model == "" {
		return errors.New("AI fallback requires API key and model")
	}
	return nil
}

// SplitAPIKeys preserves order, trims whitespace and removes empty/duplicate
// entries so a duplicate key cannot accidentally bypass its cooldown.
func SplitAPIKeys(raw string) []string {
	var keys []string
	seen := map[string]bool{}
	for _, key := range strings.Split(raw, ",") {
		key = strings.TrimSpace(key)
		if key != "" && !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	return keys
}
