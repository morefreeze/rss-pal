package opsmonitor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	orcaTestChatID = "oc_ff10358cd8bc2d7c2bf66de77bd52477"
	orcaTestKey    = "orca-secret-key-do-not-log"
)

var orcaRequiredKeys = []string{
	"kind", "chat_id", "event_type", "rule", "rule_family", "severity",
	"process", "title", "message", "value", "threshold", "dedupe_key", "occurred_at",
}

func orcaTestTarget(chatID string) FeishuTarget {
	return FeishuTarget{ReceiveIDType: "chat_id", ReceiveID: chatID, TargetName: "RSS Pal 告警盯防"}
}

// fixedOrcaResolve always resolves the given target, mirroring the Feishu app
// recipient resolution the production channel delegates to.
func fixedOrcaResolve(target FeishuTarget) func(context.Context) (FeishuTarget, error) {
	return func(context.Context) (FeishuTarget, error) { return target, nil }
}

type orcaCapture struct {
	mu       sync.Mutex
	requests []map[string]any
}

func (c *orcaCapture) handler(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		c.mu.Lock()
		c.requests = append(c.requests, body)
		c.mu.Unlock()
		w.WriteHeader(status)
	}
}

func (c *orcaCapture) all() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]map[string]any(nil), c.requests...)
}

func (c *orcaCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.requests)
}

func TestOrcaWebhookPayloadForAlertRecoveredAndWindowCleared(t *testing.T) {
	at := time.Date(2026, 12, 9, 4, 45, 44, 0, time.UTC)
	cases := []struct {
		name     string
		notice   Notice
		event    string
		title    string
		message  string
		value    float64
		severity string
	}{
		{
			name:     "alert",
			notice:   Notice{Process: "api", At: at, Alert: Alert{Code: "db_pool_api", Severity: "warning", Message: "数据库连接池使用率达到 90%", Value: .93, Threshold: .9}},
			event:    "alert",
			title:    "RSS Pal [api] ALERT db_pool_api",
			message:  "数据库连接池使用率达到 90%",
			value:    .93,
			severity: "warning",
		},
		{
			name:     "recovered",
			notice:   Notice{Process: "worker", At: at, Recovered: true, Alert: Alert{Code: "disk_free", Severity: "critical", Message: "可用磁盘空间不足 10%", Value: .04, Threshold: .1}, current: observation{value: .52, samples: &observationSamples{completed: 10, failed: 1, unit: "完成"}}},
			event:    "recovered",
			title:    "RSS Pal [worker] RECOVERED disk_free",
			message:  "已恢复：可用磁盘空间不足 10%（失败 1 / 完成 10）",
			value:    .04,
			severity: "critical",
		},
		{
			name:     "window_cleared",
			notice:   Notice{Process: "api", At: at, Recovered: true, Alert: Alert{Code: "ai_failure_summary", Severity: "warning", Message: "summary 最近一小时任务失败率达到 20%", Value: .5, Threshold: .2}, current: observation{samples: &observationSamples{completed: 0, failed: 0, unit: "完成"}}},
			event:    "window_cleared",
			title:    "RSS Pal [api] WINDOW CLEARED ai_failure_summary",
			message:  "统计窗口已清空（0/0，无新样本），不代表服务恢复已验证；上次告警：summary 最近一小时任务失败率达到 20%",
			value:    .5,
			severity: "warning",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capture := &orcaCapture{}
			srv := httptest.NewServer(capture.handler(http.StatusOK))
			defer srv.Close()
			ch := &OrcaWebhookChannel{URL: srv.URL + "/" + orcaTestKey, ChatID: orcaTestChatID, Resolve: fixedOrcaResolve(orcaTestTarget(orcaTestChatID))}
			if applies, err := ch.Applies(t.Context(), tc.notice); !applies || err != nil {
				t.Fatalf("notice not applicable: %t %v", applies, err)
			}
			if err := ch.Send(t.Context(), tc.notice); err != nil {
				t.Fatalf("send failed: %v", err)
			}
			requests := capture.all()
			if len(requests) != 1 {
				t.Fatalf("requests: %d", len(requests))
			}
			body := requests[0]
			for _, key := range orcaRequiredKeys {
				if _, ok := body[key]; !ok {
					t.Errorf("payload missing %s: %v", key, body)
				}
			}
			if body["kind"] != "ops_alert" || body["chat_id"] != orcaTestChatID || body["chat_name"] != "RSS Pal 告警盯防" {
				t.Errorf("identity fields: %v", body)
			}
			if body["event_type"] != tc.event || body["title"] != tc.title || body["message"] != tc.message {
				t.Errorf("event fields: %v", body)
			}
			if body["rule"] != tc.notice.Alert.Code || body["severity"] != tc.severity || body["process"] != tc.notice.Process {
				t.Errorf("rule fields: %v", body)
			}
			if body["value"] != tc.value || body["threshold"] != tc.notice.Alert.Threshold {
				t.Errorf("numeric fields: %v", body)
			}
			if body["dedupe_key"] != tc.notice.Process+":"+tc.notice.Alert.Code {
				t.Errorf("dedupe key: %v", body["dedupe_key"])
			}
			if body["occurred_at"] != "2026-12-09T04:45:44Z" {
				t.Errorf("occurred_at: %v", body["occurred_at"])
			}
			if text, _ := body["text"].(string); !strings.HasPrefix(text, "RSS Pal [") {
				t.Errorf("text: %v", body["text"])
			}
		})
	}
}

func TestOrcaWebhookRuleFamily(t *testing.T) {
	for code, want := range map[string]string{
		"ai_failure_summary":           "ai_failure",
		"ai_terminal_classification":   "ai_terminal",
		"ai_metrics_unavailable":       "ai_metrics",
		"db_pool_api":                  "db_pool",
		"disk_free":                    "disk",
		"disk_unavailable":             "disk",
		"memory_usage":                 "memory",
		"quota_summary":                "quota",
		"quota_metrics_unavailable":    "quota",
		"explore_stalled":              "explore",
		"explore_expired":              "explore",
		"captcha_unavailable":          "captcha",
		"limit_denied":                 "limit",
		"estimated_cost":               "cost",
		"monitor_snapshot_unavailable": "monitor",
		"feishu_setting_test":          "test",
		"custom_rule":                  "custom_rule",
	} {
		if got := ruleFamily(code); got != want {
			t.Errorf("ruleFamily(%s) = %s, want %s", code, got, want)
		}
	}
}

func TestOrcaWebhookAppliesGate(t *testing.T) {
	at := time.Now()
	notice := Notice{Process: "api", At: at, Alert: Alert{Code: "memory_usage", Severity: "warning", Value: .95, Threshold: .9}}
	cases := []struct {
		name    string
		chatID  string
		target  FeishuTarget
		notice  Notice
		resolve error
		want    bool
	}{
		{name: "matching group", chatID: orcaTestChatID, target: orcaTestTarget(orcaTestChatID), want: true},
		{name: "other group", chatID: orcaTestChatID, target: orcaTestTarget("oc_other_group")},
		{name: "personal open id", chatID: orcaTestChatID, target: FeishuTarget{ReceiveIDType: "open_id", ReceiveID: "ou_personal"}},
		{name: "email recipient", chatID: orcaTestChatID, target: FeishuTarget{ReceiveIDType: "email", ReceiveID: "ops@example.test"}},
		{name: "chat id not configured", chatID: "", target: orcaTestTarget(orcaTestChatID)},
		{name: "setting test rule", chatID: orcaTestChatID, target: orcaTestTarget(orcaTestChatID), notice: Notice{Process: "api", At: at, Alert: Alert{Code: "feishu_setting_test", Value: 1, Threshold: 1}}},
		{name: "target lookup failed", chatID: orcaTestChatID, resolve: errors.New("Feishu app target lookup failed")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			capture := &orcaCapture{}
			srv := httptest.NewServer(capture.handler(http.StatusOK))
			defer srv.Close()
			n := tc.notice
			if n.Alert.Code == "" {
				n = notice
			}
			resolve := fixedOrcaResolve(tc.target)
			if tc.resolve != nil {
				resolve = func(context.Context) (FeishuTarget, error) { return FeishuTarget{}, tc.resolve }
			}
			ch := &OrcaWebhookChannel{URL: srv.URL, ChatID: tc.chatID, Resolve: resolve}
			applies, err := ch.Applies(t.Context(), n)
			if err != nil {
				t.Fatalf("applies reported %v", err)
			}
			if applies != tc.want {
				t.Fatalf("applies = %t, want %t", applies, tc.want)
			}
			if !applies {
				if err := ch.Send(t.Context(), n); err != nil {
					t.Fatalf("declined notice send: %v", err)
				}
				if capture.count() != 0 {
					t.Fatal("declined notice reached the webhook")
				}
			}
		})
	}
	// A recipient change between Applies and Send must stay a no-op inside Send
	// and must never be a delivery that Dispatcher could later recover.
	capture := &orcaCapture{}
	srv := httptest.NewServer(capture.handler(http.StatusOK))
	defer srv.Close()
	ch := &OrcaWebhookChannel{URL: srv.URL, ChatID: orcaTestChatID, Resolve: fixedOrcaResolve(orcaTestTarget("oc_other_group"))}
	if err := ch.Send(t.Context(), notice); err != nil {
		t.Fatalf("mismatch send: %v", err)
	}
	if capture.count() != 0 {
		t.Fatal("mismatched send reached the webhook")
	}
}

func TestOrcaWebhookFailureMaskingAndBreaker(t *testing.T) {
	capture := &orcaCapture{}
	srv := httptest.NewServer(capture.handler(http.StatusBadGateway))
	defer srv.Close()
	base := time.Now()
	ch := &OrcaWebhookChannel{URL: srv.URL + "/" + orcaTestKey, ChatID: orcaTestChatID, Resolve: fixedOrcaResolve(orcaTestTarget(orcaTestChatID))}
	ch.now = func() time.Time { return base }
	n := Notice{Process: "api", At: base, Alert: Alert{Code: "db_pool_api", Severity: "warning", Value: 1, Threshold: .9}}
	for i := 0; i < orcaBreakerFailures; i++ {
		err := ch.Send(t.Context(), n)
		if err == nil || !strings.Contains(err.Error(), "Orca webhook HTTP 502") {
			t.Fatalf("failure %d not reported as masked HTTP status: %v", i, err)
		}
		if strings.Contains(err.Error(), orcaTestKey) || strings.Contains(err.Error(), srv.URL) {
			t.Fatalf("error leaked the webhook URL: %v", err)
		}
	}
	if capture.count() != orcaBreakerFailures {
		t.Fatalf("requests: %d", capture.count())
	}
	// The breaker must stop retrying a dead endpoint and must skip silently, so
	// Dispatcher delivery state is never touched.
	if applies, err := ch.Applies(t.Context(), n); applies || err != nil {
		t.Fatalf("breaker did not suspend forwarding: %t %v", applies, err)
	}
	if err := ch.Send(t.Context(), n); err != nil {
		t.Fatalf("suspended send: %v", err)
	}
	if capture.count() != orcaBreakerFailures {
		t.Fatal("suspended channel still hit the endpoint")
	}
	ch.now = func() time.Time { return base.Add(orcaBreakerSuspension + time.Second) }
	if applies, err := ch.Applies(t.Context(), n); !applies || err != nil {
		t.Fatalf("breaker did not reset: %t %v", applies, err)
	}
}

func TestOrcaWebhookTimeoutIsMasked(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)
	ch := &OrcaWebhookChannel{URL: srv.URL + "/" + orcaTestKey, ChatID: orcaTestChatID, Timeout: 150 * time.Millisecond, Resolve: fixedOrcaResolve(orcaTestTarget(orcaTestChatID))}
	start := time.Now()
	err := ch.Send(t.Context(), Notice{Process: "api", At: time.Now(), Alert: Alert{Code: "disk_free", Value: .05, Threshold: .1}})
	if err == nil || strings.Contains(err.Error(), orcaTestKey) || strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("timeout error: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestOrcaWebhookConfigFromEnv(t *testing.T) {
	clear := []string{
		"OPS_ALERT_FEISHU_WEBHOOK_URL", "OPS_ALERT_FEISHU_APP_ID", "OPS_ALERT_FEISHU_APP_SECRET",
		"OPS_ALERT_FEISHU_RECEIVE_ID", "OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "OPS_ALERT_SMTP_HOST",
		"OPS_ORCA_WEBHOOK_URL", "OPS_ORCA_WEBHOOK_CHAT_ID",
	}
	for _, key := range clear {
		t.Setenv(key, "")
	}
	channels, issues := alertChannelsWithTargetStore(nil)
	if len(channels) != 0 || len(issues) != 0 {
		t.Fatalf("unconfigured alerting is not a no-op: %d %v", len(channels), issues)
	}

	t.Setenv("OPS_ORCA_WEBHOOK_URL", "http://hook.example.test/"+orcaTestKey)
	if channels, issues = alertChannelsWithTargetStore(nil); len(channels) != 0 || len(issues) != 1 || strings.Contains(issues[0], orcaTestKey) {
		t.Fatalf("remote plain HTTP was not rejected: %v", issues)
	}

	// URL without the group gate: fail closed, surfaced as a startup issue.
	t.Setenv("OPS_ORCA_WEBHOOK_URL", "https://hook.example.test/"+orcaTestKey)
	if channels, issues = alertChannelsWithTargetStore(nil); len(channels) != 0 || len(issues) != 1 || !strings.Contains(issues[0], "OPS_ORCA_WEBHOOK_CHAT_ID") {
		t.Fatalf("missing chat id gate: %v", issues)
	}

	// Group gate without the Feishu app channel cannot resolve the file's group.
	if channels, issues = alertChannelsWithTargetStore(nil); len(channels) != 0 {
		_ = channels
	}
	t.Setenv("OPS_ORCA_WEBHOOK_CHAT_ID", orcaTestChatID)
	if channels, issues = alertChannelsWithTargetStore(nil); len(channels) != 0 || len(issues) != 1 || !strings.Contains(issues[0], "Feishu app") {
		t.Fatalf("resolver-less forwarding accepted: %v", issues)
	}

	t.Setenv("OPS_ALERT_FEISHU_APP_ID", "cli_test")
	t.Setenv("OPS_ALERT_FEISHU_APP_SECRET", "secret")
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID", orcaTestChatID)
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "chat_id")
	channels, issues = alertChannelsWithTargetStore(nil)
	if len(issues) != 0 || channels["feishu_app"] == nil || channels["orca"] == nil {
		t.Fatalf("orca channel not wired: %d %v", len(channels), issues)
	}
	orca, ok := channels["orca"].(*OrcaWebhookChannel)
	if !ok || orca.Timeout != orcaWebhookTimeout || orca.URL != "https://hook.example.test/"+orcaTestKey {
		t.Fatalf("channel defaults: %+v", channels["orca"])
	}
	notice := Notice{Process: "api", At: time.Now(), Alert: Alert{Code: "disk_free", Severity: "critical", Value: .05, Threshold: .1}}
	if applies, err := orca.Applies(t.Context(), notice); !applies || err != nil {
		t.Fatalf("configured alert group declined: %t %v", applies, err)
	}
	if _, err := orca.Applies(t.Context(), Notice{Process: "api", Alert: Alert{Code: "feishu_setting_test"}}); err != nil {
		t.Fatal(err)
	}

	// Only the configured group is forwarded: rebuild the channels with a DM
	// fallback recipient, as a stale /setting target would resolve.
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID", "ou_personal_open_id")
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "open_id")
	channels, issues = alertChannelsWithTargetStore(nil)
	if len(issues) != 0 || channels["orca"] == nil {
		t.Fatalf("orca channel lost on fallback change: %v", issues)
	}
	if applies, _ := channels["orca"].(*OrcaWebhookChannel).Applies(t.Context(), notice); applies {
		t.Fatal("personal recipient was forwarded")
	}
}

func TestOrcaWebhookDispatchNeverBlocksFeishu(t *testing.T) {
	feishu := &recordingChannel{}
	capture := &orcaCapture{}
	srv := httptest.NewServer(capture.handler(http.StatusBadGateway))
	defer srv.Close()
	base := time.Now()
	orca := &OrcaWebhookChannel{URL: srv.URL, ChatID: orcaTestChatID, Resolve: fixedOrcaResolve(orcaTestTarget(orcaTestChatID)), Timeout: 150 * time.Millisecond}
	orca.now = func() time.Time { return base }
	d := Dispatcher{Channels: map[string]AlertChannel{"feishu_app": feishu, "orca": orca}, Cooldown: time.Minute, DeliveryTimeout: 5 * time.Second}
	alerts := firingRules(Alert{Code: "disk_free", Severity: "critical", Value: .05, Threshold: .1})
	start := time.Now()
	errs := d.Dispatch(t.Context(), "api", alerts, base)
	if len(feishu.notices) != 1 {
		t.Fatalf("Feishu lost the alert: %+v", feishu.notices)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "orca") || strings.Contains(errs[0].Error(), srv.URL) {
		t.Fatalf("orca error not isolated or not masked: %v", errs)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("dispatch blocked for %s", elapsed)
	}
}

func TestOrcaWebhookDeclinedNoticeNeverRecovers(t *testing.T) {
	capture := &orcaCapture{}
	srv := httptest.NewServer(capture.handler(http.StatusOK))
	defer srv.Close()
	orca := &OrcaWebhookChannel{URL: srv.URL, ChatID: "oc_other_group", Resolve: fixedOrcaResolve(orcaTestTarget(orcaTestChatID))}
	d := Dispatcher{Channels: map[string]AlertChannel{"orca": orca}, Cooldown: time.Minute}
	now := time.Now()
	if errs := d.Dispatch(t.Context(), "api", firingRules(Alert{Code: "disk_free", Severity: "critical", Value: .05, Threshold: .1}), now); len(errs) != 0 {
		t.Fatalf("declined notice reported a delivery error: %v", errs)
	}
	if errs := d.Dispatch(t.Context(), "api", healthyRule("disk_free", .6), now.Add(time.Minute)); len(errs) != 0 {
		t.Fatalf("declined recovery reported a delivery error: %v", errs)
	}
	if capture.count() != 0 {
		t.Fatalf("declined notices were forwarded: %v", capture.all())
	}
	// A superseded chat declines again instead of fabricating a recovery.
	if errs := d.Dispatch(t.Context(), "api", firingRules(Alert{Code: "disk_free", Value: .02, Threshold: .1}), now.Add(2*time.Minute)); len(errs) != 0 {
		t.Fatalf("re-fire reported an error: %v", errs)
	}
}

func TestOrcaWebhookForwardAfterTargetSwitch(t *testing.T) {
	capture := &orcaCapture{}
	srv := httptest.NewServer(capture.handler(http.StatusOK))
	defer srv.Close()
	var mu sync.Mutex
	target := orcaTestTarget("oc_other_group")
	resolve := func(context.Context) (FeishuTarget, error) {
		mu.Lock()
		defer mu.Unlock()
		return target, nil
	}
	orca := &OrcaWebhookChannel{URL: srv.URL, ChatID: orcaTestChatID, Resolve: resolve}
	d := Dispatcher{Channels: map[string]AlertChannel{"orca": orca}, Cooldown: time.Minute}
	now := time.Now()
	alerts := firingRules(Alert{Code: "memory_usage", Severity: "warning", Value: .95, Threshold: .9})
	_ = d.Dispatch(t.Context(), "api", alerts, now)
	if capture.count() != 0 {
		t.Fatal("foreign group forwarded")
	}
	mu.Lock()
	target = orcaTestTarget(orcaTestChatID)
	mu.Unlock()
	errs := d.Dispatch(t.Context(), "api", alerts, now.Add(time.Minute))
	if len(errs) != 0 || capture.count() != 1 {
		t.Fatalf("matching group not forwarded after switch: %d %v", capture.count(), errs)
	}
	body := capture.all()[0]
	if body["event_type"] != "alert" || body["chat_id"] != orcaTestChatID {
		t.Fatalf("payload after switch: %v", body)
	}
	// Recovery is only emitted for the alert this channel actually delivered.
	errs = d.Dispatch(t.Context(), "api", healthyRule("memory_usage", .5), now.Add(2*time.Minute))
	if len(errs) != 0 || capture.count() != 2 {
		t.Fatalf("recovery not forwarded: %d %v", capture.count(), errs)
	}
	if body := capture.all()[1]; body["event_type"] != "recovered" {
		t.Fatalf("expected recovery event: %v", body)
	}
}
