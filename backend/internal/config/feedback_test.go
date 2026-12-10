package config

import "testing"

func TestFeedbackConfigFallback(t *testing.T) {
	t.Setenv("FEEDBACK_FEISHU_ENABLED", "")
	t.Setenv("FEEDBACK_FEISHU_WEBHOOK_URL", "")
	t.Setenv("FEEDBACK_FEISHU_SECRET", "")
	t.Setenv("OPS_ALERT_FEISHU_WEBHOOK_URL", "https://open.feishu.cn/ops")
	t.Setenv("OPS_ALERT_FEISHU_SECRET", "ops-secret")
	got := Load().Feedback
	if !got.FeishuEnabled || got.FeishuDedicated || got.FeishuWebhookURL != "https://open.feishu.cn/ops" || got.FeishuSecret != "ops-secret" {
		t.Fatalf("fallback: %+v", got)
	}
	t.Setenv("FEEDBACK_FEISHU_WEBHOOK_URL", "https://open.feishu.cn/feedback")
	got = Load().Feedback
	if got.FeishuSecret != "" || !got.FeishuDedicated || got.FeishuWebhookURL != "https://open.feishu.cn/feedback" {
		t.Fatal("inherited unrelated robot secret or lost dedicated webhook")
	}
	t.Setenv("FEEDBACK_FEISHU_ENABLED", "false")
	t.Setenv("FEEDBACK_FEISHU_SECRET", "own")
	got = Load().Feedback
	if got.FeishuEnabled || got.FeishuSecret != "own" {
		t.Fatalf("override: %+v", got)
	}
}
