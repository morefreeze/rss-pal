package config

import (
	"reflect"
	"testing"
	"time"
)

func TestSplitAPIKeys(t *testing.T) {
	if got := SplitAPIKeys(" first, second,,first, third "); !reflect.DeepEqual(got, []string{"first", "second", "third"}) {
		t.Fatalf("keys %v", got)
	}
	if got := SplitAPIKeys(" , "); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestLoadAIFailoverDefaultsAndConfiguration(t *testing.T) {
	for _, k := range []string{"AI_FALLBACK_PROVIDER", "AI_FALLBACK_BASE_URL", "AI_FALLBACK_API_KEY", "AI_FALLBACK_MODEL", "AI_CIRCUIT_FAILURE_THRESHOLD", "AI_CIRCUIT_COOLDOWN", "AI_KEY_COOLDOWN"} {
		t.Setenv(k, "")
	}
	c := Load().AI.Failover
	if c.Enabled() || c.Validate() != nil || c.FailureThreshold != 3 || c.Cooldown != 30*time.Second || c.KeyCooldown != 30*time.Second {
		t.Fatal("invalid defaults")
	}
	t.Setenv("AI_FALLBACK_PROVIDER", " ANTHROPIC ")
	t.Setenv("AI_FALLBACK_BASE_URL", "https://example.test/v1/")
	t.Setenv("AI_FALLBACK_API_KEY", "a,b")
	t.Setenv("AI_FALLBACK_MODEL", " backup ")
	t.Setenv("AI_CIRCUIT_FAILURE_THRESHOLD", "5")
	t.Setenv("AI_CIRCUIT_COOLDOWN", "2m")
	t.Setenv("AI_KEY_COOLDOWN", "10s")
	c = Load().AI.Failover
	if !c.Enabled() || c.Validate() != nil || c.Provider != "anthropic" || c.BaseURL != "https://example.test/v1" || c.Model != "backup" || c.FailureThreshold != 5 || c.Cooldown != 2*time.Minute || c.KeyCooldown != 10*time.Second {
		t.Fatal("configuration not loaded")
	}
	for _, value := range []string{"0", "-1", "invalid", "101"} {
		t.Setenv("AI_CIRCUIT_FAILURE_THRESHOLD", value)
		if Load().AI.Failover.FailureThreshold != 3 {
			t.Fatal("invalid threshold accepted")
		}
	}
	t.Setenv("AI_CIRCUIT_COOLDOWN", "-1s")
	t.Setenv("AI_KEY_COOLDOWN", "garbage")
	if c := Load().AI.Failover; c.Cooldown != 30*time.Second || c.KeyCooldown != 30*time.Second {
		t.Fatal("invalid cooldown accepted")
	}
}

func TestValidateFailoverRejectsPartialOrUnsafeConfig(t *testing.T) {
	for _, c := range []FailoverConfig{
		{APIKey: "secret"}, {Provider: "unsupported"},
		{Provider: "openai", BaseURL: "https://example.test", APIKey: "secret"},
		{Provider: "openai", BaseURL: "https://example.test", APIKey: ", ,", Model: "model"},
		{Provider: "openai", BaseURL: "https://secret@example.test", APIKey: "secret", Model: "model"},
		{Provider: "openai", BaseURL: "https://example.test?key=secret", APIKey: "secret", Model: "model"},
		{Provider: "openai", BaseURL: "file:///secret", APIKey: "secret", Model: "model"},
	} {
		if c.Validate() == nil {
			t.Fatal("invalid fallback accepted")
		}
	}
}

func TestLoadAdaptionDefaultsAndOverrides(t *testing.T) {
	for _, k := range []string{"ADAPTION_API_KEY", "ADAPTION_BASE_URL", "ADAPTION_MODEL"} {
		t.Setenv(k, "")
	}
	c := Load().AI.Adaption
	if c.Enabled() || c.Validate() != nil || c.BaseURL != DefaultAdaptionBaseURL || c.Model != DefaultAdaptionModel {
		t.Fatalf("unexpected adaption defaults: %+v", c)
	}

	t.Setenv("ADAPTION_API_KEY", " key-one , key-two ")
	t.Setenv("ADAPTION_BASE_URL", " https://custom.adaption.test/api/v1/ ")
	t.Setenv("ADAPTION_MODEL", " qwen4-35b-a3b ")
	c = Load().AI.Adaption
	if !c.Enabled() || c.Validate() != nil || c.BaseURL != "https://custom.adaption.test/api/v1" || c.Model != "qwen4-35b-a3b" {
		t.Fatalf("unexpected adaption override: %+v", c)
	}

	// Whitespace-only overrides fall back to defaults.
	t.Setenv("ADAPTION_BASE_URL", "   ")
	t.Setenv("ADAPTION_MODEL", "   ")
	c = Load().AI.Adaption
	if !c.Enabled() || c.Validate() != nil || c.BaseURL != DefaultAdaptionBaseURL || c.Model != DefaultAdaptionModel {
		t.Fatalf("whitespace overrides did not fall back to defaults: %+v", c)
	}
}

func TestValidateAdaptionRejectsUnsafeConfigOnlyWhenEnabled(t *testing.T) {
	// Disabled config ignores bad URL/model.
	disabled := AdaptionConfig{APIKey: " , ", BaseURL: "file:///bad", Model: "bad model"}
	if disabled.Enabled() || disabled.Validate() != nil {
		t.Fatalf("disabled config should be valid: %v", disabled.Validate())
	}

	for _, c := range []AdaptionConfig{
		{APIKey: "k", BaseURL: "https://user:pass@adaption.test/v1"},
		{APIKey: "k", BaseURL: "https://adaption.test/v1?token=secret"},
		{APIKey: "k", BaseURL: "https://adaption.test/v1#frag"},
		{APIKey: "k", BaseURL: "file:///etc/passwd"},
		{APIKey: "k", BaseURL: "not-a-url"},
		{APIKey: "k", BaseURL: DefaultAdaptionBaseURL, Model: "bad model"},
	} {
		if c.Validate() == nil {
			t.Fatalf("invalid adaption config accepted: %+v", c)
		}
	}
}
