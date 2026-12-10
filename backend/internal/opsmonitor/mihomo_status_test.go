package opsmonitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestIsFeishuMihomoCommand(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"/mihomo", true},
		{"  /MIHOMO  ", true},
		{"/mihomo status", true},
		{"/mihomo quota", true},
		{"@_user_1 /mihomo", true},
		{"@_user_1 @_user_2 /mihomo status", true},
		{"/mihomo reset", false},
		{"/setting", false},
		{"hello /mihomo", false},
	}
	for _, tc := range cases {
		raw, _ := json.Marshal(map[string]string{"text": tc.text})
		if got := isFeishuMihomoCommand(string(raw)); got != tc.want {
			t.Errorf("isFeishuMihomoCommand(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestBuildMihomoStatusCardStates(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 15, 20, 0, 0, time.FixedZone("CST", 8*3600))

	// 1. Missing file -> orange card
	missingCard := BuildMihomoStatusCard(filepath.Join(dir, "missing.json"), now)
	missingJSON, _ := json.Marshal(missingCard)
	if !strings.Contains(string(missingJSON), `"template":"orange"`) || !strings.Contains(string(missingJSON), "未检测到 Mihomo 流量守护状态文件") {
		t.Fatalf("unexpected missing card: %s", missingJSON)
	}

	// 2. Healthy normal state -> green card
	healthyFile := filepath.Join(dir, "healthy.json")
	healthyPayload := `{
		"version": 1,
		"windows": {
			"hourly": {"key": "2026-12-10T15", "bytes": 104857600, "reset_at": "2026-12-10T16:00:00+08:00"},
			"daily": {"key": "2026-12-10", "bytes": 209715200, "reset_at": "2026-12-11T00:00:00+08:00"},
			"monthly": {"key": "2026-11-25T00:00", "bytes": 1073741824, "reset_at": "2026-12-25T00:00:00+08:00"}
		},
		"limits": {"hourly": 524288000, "daily": 1073741824, "monthly": 21474836480},
		"degraded": false,
		"timezone": "Asia/Shanghai",
		"monthly_reset_day": 25,
		"normal_mode": "rule",
		"degraded_mode": "direct",
		"current_mode": "rule",
		"active_proxied_connections": 3,
		"poll_ok": true,
		"updated_at": "2026-12-10T07:19:55+00:00"
	}`
	if err := os.WriteFile(healthyFile, []byte(healthyPayload), 0o644); err != nil {
		t.Fatal(err)
	}
	healthyCard := BuildMihomoStatusCard(healthyFile, now)
	healthyJSON, _ := json.Marshal(healthyCard)
	s := string(healthyJSON)
	for _, want := range []string{`"template":"green"`, "正常运行", "100.0 MiB / 500.0 MiB", "1.00 GiB / 20.00 GiB", "25日重置", "活跃代理连接：** 3", "mihomo_refresh"} {
		if !strings.Contains(s, want) {
			t.Errorf("healthy card missing %q: %s", want, s)
		}
	}

	// 3. Degraded state -> red card with exact unlock time & countdown
	degradedFile := filepath.Join(dir, "degraded.json")
	degradedPayload := `{
		"version": 1,
		"windows": {
			"hourly": {"key": "2026-12-10T15", "bytes": 530000000, "reset_at": "2026-12-10T16:00:00+08:00"},
			"daily": {"key": "2026-12-10", "bytes": 530000000, "reset_at": "2026-12-11T00:00:00+08:00"},
			"monthly": {"key": "2026-11-25T00:00", "bytes": 530000000, "reset_at": "2026-12-25T00:00:00+08:00"}
		},
		"limits": {"hourly": 524288000, "daily": 1073741824, "monthly": 21474836480},
		"degraded": true,
		"exceeded_windows": ["hourly"],
		"unlock_at": "2026-12-10T16:00:00+08:00",
		"timezone": "Asia/Shanghai",
		"monthly_reset_day": 25,
		"current_mode": "direct",
		"poll_ok": true,
		"updated_at": "2026-12-10T07:19:58+00:00"
	}`
	if err := os.WriteFile(degradedFile, []byte(degradedPayload), 0o644); err != nil {
		t.Fatal(err)
	}
	degradedCard := BuildMihomoStatusCard(degradedFile, now)
	degradedJSON, _ := json.Marshal(degradedCard)
	ds := string(degradedJSON)
	for _, want := range []string{`"template":"red"`, "已超额降级为 `DIRECT`", "2026-12-10 16:00:00", "约 40分钟 后自动恢复", "每小时"} {
		if !strings.Contains(ds, want) {
			t.Errorf("degraded card missing %q: %s", want, ds)
		}
	}

	// 4. Stale heartbeat -> orange warning
	staleNow := now.Add(2 * time.Minute)
	staleCard := BuildMihomoStatusCard(healthyFile, staleNow)
	staleJSON, _ := json.Marshal(staleCard)
	if !strings.Contains(string(staleJSON), `"template":"orange"`) || !strings.Contains(string(staleJSON), "心跳超时") {
		t.Fatalf("expected stale orange card, got: %s", staleJSON)
	}
}

func TestFeishuAlertBotMihomoCommandAndRefreshAction(t *testing.T) {
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "state.json")
	now := time.Date(2026, 12, 10, 15, 20, 0, 0, time.FixedZone("CST", 8*3600))
	if err := os.WriteFile(stateFile, []byte(`{
		"version": 1,
		"windows": {
			"hourly": {"key": "2026-12-10T15", "bytes": 0, "reset_at": "2026-12-10T16:00:00+08:00"},
			"daily": {"key": "2026-12-10", "bytes": 0, "reset_at": "2026-12-11T00:00:00+08:00"},
			"monthly": {"key": "2026-11-25T00:00", "bytes": 0, "reset_at": "2026-12-25T00:00:00+08:00"}
		},
		"limits": {"hourly": 524288000, "daily": 1073741824, "monthly": 21474836480},
		"degraded": false,
		"timezone": "Asia/Shanghai",
		"monthly_reset_day": 25,
		"current_mode": "rule",
		"poll_ok": true,
		"updated_at": "2026-12-10T07:19:59+00:00"
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var sent []recordedFeishuMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"tok","expire":7200}`)
		case "/open-apis/im/v1/messages":
			var body struct {
				ReceiveID string `json:"receive_id"`
				MsgType   string `json:"msg_type"`
				Content   string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent = append(sent, recordedFeishuMessage{
				ReceiveIDType: r.URL.Query().Get("receive_id_type"),
				ReceiveID:     body.ReceiveID,
				MsgType:       body.MsgType,
				Content:       body.Content,
			})
			mu.Unlock()
			fmt.Fprint(w, `{"code":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	bot := &FeishuAlertBot{
		Channel: &FeishuAppChannel{
			AppID:     "cli_test",
			AppSecret: "sec_test",
			BaseURL:   srv.URL,
		},
		AdminOpenIDs:         parseFeishuAdminOpenIDs("ou_admin"),
		MihomoGuardStateFile: stateFile,
		Now:                  func() time.Time { return now },
	}

	// Group @mention /mihomo from admin -> sends interactive card to group chat
	evGroup := makeMessageEvent("om_g1", "oc_group_1", "group", "user", "ou_admin", "@_user_1 /mihomo")
	if err := bot.HandleMessageEvent(context.Background(), evGroup); err != nil {
		t.Fatalf("HandleMessageEvent group /mihomo failed: %v", err)
	}
	// Non-admin p2p /mihomo -> rejected with permission text
	evDenied := makeMessageEvent("om_p1", "oc_p2p_2", "p2p", "user", "ou_other", "/mihomo")
	if err := bot.HandleMessageEvent(context.Background(), evDenied); err != nil {
		t.Fatalf("HandleMessageEvent denied /mihomo failed: %v", err)
	}
	// Group /setting must still be ignored (p2p-only contract preserved)
	evGroupSetting := makeMessageEvent("om_g2", "oc_group_1", "group", "user", "ou_admin", "/setting")
	if err := bot.HandleMessageEvent(context.Background(), evGroupSetting); err != nil {
		t.Fatalf("HandleMessageEvent group /setting failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 2 {
		t.Fatalf("expected 2 messages sent, got %d: %+v", len(sent), sent)
	}
	if sent[0].MsgType != "interactive" || sent[0].ReceiveID != "oc_group_1" || !strings.Contains(sent[0].Content, "Mihomo 流量限流状态") {
		t.Fatalf("unexpected group /mihomo reply: %+v", sent[0])
	}
	if sent[1].MsgType != "text" || !strings.Contains(sent[1].Content, "无权限查询 Mihomo 限流状态") {
		t.Fatalf("unexpected denied reply: %+v", sent[1])
	}

	// Refresh card callback
	resp, err := bot.HandleCardAction(context.Background(), &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_admin"},
			Action: &callback.CallBackAction{
				Value: map[string]any{"action": feishuActionMihomoRefresh},
			},
		},
	})
	if err != nil {
		t.Fatalf("HandleCardAction mihomo_refresh failed: %v", err)
	}
	if resp == nil || resp.Toast == nil || resp.Card == nil || !strings.Contains(resp.Toast.Content, "已刷新 Mihomo 限流状态") {
		t.Fatalf("unexpected refresh response: %+v", resp)
	}
}
