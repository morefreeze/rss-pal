package feedback

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/opsmonitor"
)

type testSender struct {
	mu      sync.Mutex
	texts   []string
	entered chan struct{}
	release chan struct{}
}

func (s *testSender) SendText(ctx context.Context, text string) error {
	s.mu.Lock()
	s.texts = append(s.texts, text)
	s.mu.Unlock()
	if s.entered != nil {
		s.entered <- struct{}{}
	}
	if s.release != nil {
		select {
		case <-s.release:
		case <-ctx.Done():
		}
	}
	return nil
}
func TestNotifierSanitizationAndLimits(t *testing.T) {
	sender := &testSender{entered: make(chan struct{}, 30), release: make(chan struct{})}
	clearAlertEnv(t)
	n := NewNotifier(config.FeedbackConfig{FeishuEnabled: true, FeishuWebhookURL: "https://open.feishu.cn/test"}, nil)
	n.sender = sender
	item := model.AdminFeedbackDTO{UserFeedbackDTO: model.UserFeedbackDTO{ID: 1, Title: "<at user_id=\"all\">\n\r\x00", Content: strings.Repeat("中", 201)}, Username: "x\ny"}
	for i := 0; i < 4; i++ {
		n.NotifyAsync(item)
		<-sender.entered
	}
	n.NotifyAsync(item)
	if len(n.slots) != 4 {
		t.Fatalf("slots %d", len(n.slots))
	}
	close(sender.release)
	n.wg.Wait()
	for i := 0; i < 30; i++ {
		n.NotifyAsync(item)
		n.wg.Wait()
	}
	if len(sender.texts) != 20 {
		t.Fatalf("sent %d", len(sender.texts))
	}
	text := sender.texts[0]
	if strings.Contains(text, "<") || strings.Contains(text, ">\n") || strings.ContainsAny(text, "\r\x00") || strings.Contains(text, strings.Repeat("中", 201)) || !strings.Contains(text, strings.Repeat("中", 200)) {
		t.Fatal(text)
	}
	n.mu.Lock()
	n.windowStart = time.Now().Add(-11 * time.Minute)
	n.mu.Unlock()
	n.NotifyAsync(item)
	n.wg.Wait()
	if len(sender.texts) != 21 {
		t.Fatal("window did not reset")
	}
	for _, cfg := range []config.FeedbackConfig{{}, {FeishuEnabled: true, FeishuWebhookURL: "http://bad.test"}, {FeishuEnabled: true, FeishuWebhookURL: "https://user:pass@example.com"}} {
		disabled := NewNotifier(cfg, nil)
		disabled.NotifyAsync(item)
		if disabled.sender != nil {
			t.Fatal("unsafe sender")
		}
	}
}

func clearAlertEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"OPS_ALERT_FEISHU_WEBHOOK_URL", "OPS_ALERT_FEISHU_SECRET", "OPS_ALERT_FEISHU_APP_ID", "OPS_ALERT_FEISHU_APP_SECRET", "OPS_ALERT_FEISHU_RECEIVE_ID", "OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "OPS_ALERT_FEISHU_BASE_URL"} {
		t.Setenv(key, "")
	}
}

type staticTargetStore struct{ target opsmonitor.FeishuTarget }

func (s *staticTargetStore) Load(context.Context) (opsmonitor.FeishuTarget, error) {
	return s.target, nil
}
func (s *staticTargetStore) Save(context.Context, opsmonitor.FeishuTarget) error { return nil }
func (s *staticTargetStore) Clear(context.Context, string) error                 { return nil }

type appMessage struct{ receiveIDType, receiveID, text string }

// fakeFeishuApp serves the tenant token and message endpoints on loopback.
func fakeFeishuApp(t *testing.T) (*httptest.Server, chan appMessage) {
	t.Helper()
	messages := make(chan appMessage, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"token-never-log","expire":7200}`)
		case "/open-apis/im/v1/messages":
			var body struct {
				ReceiveID string `json:"receive_id"`
				Content   string `json:"content"`
			}
			var content struct {
				Text string `json:"text"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || json.Unmarshal([]byte(body.Content), &content) != nil {
				t.Error("invalid message payload")
			}
			messages <- appMessage{r.URL.Query().Get("receive_id_type"), body.ReceiveID, content.Text}
			fmt.Fprint(w, `{"code":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, messages
}

func configureAlertApp(t *testing.T, baseURL string) {
	t.Helper()
	t.Setenv("OPS_ALERT_FEISHU_APP_ID", "app-id")
	t.Setenv("OPS_ALERT_FEISHU_APP_SECRET", "app-secret-never-log")
	t.Setenv("OPS_ALERT_FEISHU_BASE_URL", baseURL)
}

func TestNotifierUsesFeishuAppAlertChannelWithDynamicTarget(t *testing.T) {
	clearAlertEnv(t)
	srv, messages := fakeFeishuApp(t)
	configureAlertApp(t, srv.URL)
	store := &staticTargetStore{target: opsmonitor.FeishuTarget{ReceiveIDType: "chat_id", ReceiveID: "oc_alerts"}}
	n := NewNotifier(config.FeedbackConfig{FeishuEnabled: true}, store)
	if got := n.Channels(); !reflect.DeepEqual(got, []string{"feishu_app"}) {
		t.Fatalf("channels = %v", got)
	}
	n.NotifyAsync(model.AdminFeedbackDTO{UserFeedbackDTO: model.UserFeedbackDTO{ID: 7, Category: "bug", Content: "broken", PageURL: "https://rss.example.com/share/secret-token?x=1"}})
	n.wg.Wait()
	msg := <-messages
	if msg.receiveIDType != "chat_id" || msg.receiveID != "oc_alerts" || !strings.Contains(msg.text, "RSS Pal 用户反馈 #7") {
		t.Fatalf("unexpected message %+v", msg)
	}
	if strings.Contains(msg.text, "secret-token") || !strings.Contains(msg.text, "https://rss.example.com/share/:token?x=1") {
		t.Fatalf("share token not redacted: %q", msg.text)
	}
}

func TestNotifierFallsBackToAllAlertChannelsAndIsolatesFailures(t *testing.T) {
	clearAlertEnv(t)
	srv, messages := fakeFeishuApp(t)
	configureAlertApp(t, srv.URL)
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID", "ou_static")
	// The webhook endpoint refuses connections; the app channel must still deliver.
	cfg := config.FeedbackConfig{FeishuEnabled: true, FeishuWebhookURL: "https://127.0.0.1:1/hook", FeishuSecret: "ops"}
	n := NewNotifier(cfg, nil)
	if got := n.Channels(); !reflect.DeepEqual(got, []string{"feishu", "feishu_app"}) {
		t.Fatalf("channels = %v", got)
	}
	n.NotifyAsync(model.AdminFeedbackDTO{UserFeedbackDTO: model.UserFeedbackDTO{ID: 8, Category: "bug", Content: "x", PageURL: "/s/abc123"}})
	n.wg.Wait()
	msg := <-messages
	if msg.receiveIDType != "open_id" || msg.receiveID != "ou_static" || !strings.Contains(msg.text, "/s/:code") || strings.Contains(msg.text, "abc123") {
		t.Fatalf("unexpected message %+v", msg)
	}
	err := n.sender.SendText(context.Background(), "probe")
	if err == nil || !strings.Contains(err.Error(), "feishu") || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "never-log") {
		t.Fatalf("failure must name only the channel: %v", err)
	}
	<-messages
}

func TestNotifierDedicatedWebhookAndDisabledState(t *testing.T) {
	clearAlertEnv(t)
	srv, _ := fakeFeishuApp(t)
	configureAlertApp(t, srv.URL)
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID", "ou_static")
	store := &staticTargetStore{}
	dedicated := NewNotifier(config.FeedbackConfig{FeishuEnabled: true, FeishuDedicated: true, FeishuWebhookURL: "https://open.feishu.cn/feedback"}, store)
	if got := dedicated.Channels(); !reflect.DeepEqual(got, []string{"feedback_webhook"}) {
		t.Fatalf("dedicated channels = %v", got)
	}
	badDedicated := NewNotifier(config.FeedbackConfig{FeishuEnabled: true, FeishuDedicated: true, FeishuWebhookURL: "http://insecure.test"}, store)
	if badDedicated.sender != nil || len(badDedicated.Channels()) != 0 {
		t.Fatal("invalid dedicated webhook must not fall back to alert channels")
	}
	disabled := NewNotifier(config.FeedbackConfig{FeishuEnabled: false, FeishuWebhookURL: "https://open.feishu.cn/ops"}, store)
	if disabled.sender != nil || len(disabled.Channels()) != 0 {
		t.Fatal("disabled notifier must not send")
	}
	disabled.NotifyAsync(model.AdminFeedbackDTO{})
	clearAlertEnv(t)
	if unconfigured := NewNotifier(config.FeedbackConfig{FeishuEnabled: true}, nil); unconfigured.sender != nil {
		t.Fatal("unconfigured notifier must not send")
	}
}

func TestRedactPageURL(t *testing.T) {
	cases := map[string]string{
		"":                                  "",
		"/feeds/1":                          "/feeds/1",
		"/share/abcDEF123":                  "/share/:token",
		"/share/abc/extra":                  "/share/:token/extra",
		"/share/":                           "/share/",
		"/share/:token":                     "/share/:token",
		"/s/xyz":                            "/s/:code",
		"/news/s":                           "/news/s",
		"/s/xyz?ref=1#top":                  "/s/:code?ref=1#top",
		"https://rss.example.com/share/tok": "https://rss.example.com/share/:token",
		"http://s.example.com/s/code123":    "http://s.example.com/s/:code",
		"https://rss.example.com":           "https://rss.example.com",
		"/app/share/tok?next=/s/abc":        "/app/share/:token?next=/s/:code",
	}
	for in, want := range cases {
		if got := RedactPageURL(in); got != want {
			t.Errorf("RedactPageURL(%q) = %q, want %q", in, got, want)
		}
	}
}
