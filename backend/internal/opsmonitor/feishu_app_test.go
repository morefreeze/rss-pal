package opsmonitor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func configuredFeishuApp(t *testing.T, baseURL string) AlertChannel {
	t.Helper()
	t.Setenv("OPS_ALERT_FEISHU_WEBHOOK_URL", "")
	t.Setenv("OPS_ALERT_SMTP_HOST", "")
	t.Setenv("OPS_ALERT_FEISHU_APP_ID", "test-app")
	t.Setenv("OPS_ALERT_FEISHU_APP_SECRET", "secret-never-log")
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID", "ou_recipient")
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "")
	t.Setenv("OPS_ALERT_FEISHU_BASE_URL", baseURL)
	channels, issues := alertChannels()
	if len(issues) != 0 || channels["feishu_app"] == nil {
		t.Fatalf("app channel missing or invalid: %v", issues)
	}
	return channels["feishu_app"]
}

func TestFeishuAppSendAndConcurrentTokenReuse(t *testing.T) {
	var tokens, messages atomic.Int32
	n := Notice{Process: "api", Alert: Alert{Code: "disk_free", Message: "磁盘 \"不足\"\n\\ check"}, At: time.Now()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Error("incorrect method or content type")
		}
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			tokens.Add(1)
			var body map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["app_id"] != "test-app" || body["app_secret"] != "secret-never-log" {
				t.Error("invalid token request")
			}
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"token-never-log","expire":7200}`)
		case "/open-apis/im/v1/messages":
			messages.Add(1)
			if r.URL.Query().Get("receive_id_type") != "open_id" || r.Header.Get("Authorization") != "Bearer token-never-log" {
				t.Error("incorrect recipient type or authorization")
			}
			var body struct {
				ReceiveID string `json:"receive_id"`
				MsgType   string `json:"msg_type"`
				Content   string `json:"content"`
			}
			var content struct {
				Text string `json:"text"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || json.Unmarshal([]byte(body.Content), &content) != nil || body.ReceiveID != "ou_recipient" || body.MsgType != "text" {
				t.Error("invalid message payload")
			}
			recovered := n
			recovered.Recovered = true
			if content.Text != n.text() && content.Text != recovered.text() {
				t.Error("message text changed or escaped incorrectly")
			}
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Error("unexpected endpoint")
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ch := configuredFeishuApp(t, srv.URL+"/")
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			notice := n
			notice.Recovered = i%2 == 0
			if err := ch.Send(context.Background(), notice); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if tokens.Load() != 1 || messages.Load() != 12 {
		t.Fatalf("token/message requests = %d/%d", tokens.Load(), messages.Load())
	}
}

func TestFeishuAppRejectsErrorsWithoutLeakingCredentials(t *testing.T) {
	for _, stage := range []string{"token", "message"} {
		for _, reply := range []struct {
			name, body string
			status     int
		}{
			{"api_code", `{"code":999,"msg":"secret-never-log token-never-log"}`, 200},
			{"http_status", `secret-never-log token-never-log`, 503},
			{"malformed", `secret-never-log token-never-log`, 200},
			{"missing_code", `{}`, 200},
		} {
			t.Run(stage+"/"+reply.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if stage == "message" && strings.Contains(r.URL.Path, "/auth/") {
						fmt.Fprint(w, `{"code":0,"tenant_access_token":"token-never-log","expire":7200}`)
						return
					}
					w.WriteHeader(reply.status)
					fmt.Fprint(w, reply.body)
				}))
				defer srv.Close()
				ch := configuredFeishuApp(t, srv.URL)
				d := Dispatcher{Channels: map[string]AlertChannel{"feishu_app": ch}}
				errs := d.Dispatch(context.Background(), "api", firingRules(Alert{Code: "disk_free"}), time.Now())
				if len(errs) != 1 {
					t.Fatalf("expected rejection, got %v", errs)
				}
				if msg := fmt.Sprint(errs); strings.Contains(msg, "secret-never-log") || strings.Contains(msg, "token-never-log") {
					t.Fatal("error exposed credentials")
				}
				var logs bytes.Buffer
				logger := log.New(&logs, "", 0)
				// Match the stability runner's delivery-error logging format.
				logger.Printf("ops alert delivery: %v", errs[0])
				if strings.Contains(logs.String(), "secret-never-log") || strings.Contains(logs.String(), "token-never-log") {
					t.Fatal("delivery log exposed credentials")
				}
			})
		}
	}
}

func TestFeishuAppFailureDoesNotSuppressOtherChannels(t *testing.T) {
	for _, failure := range []string{"token_timeout", "message_timeout", "rejected"} {
		t.Run(failure, func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if failure == "message_timeout" && strings.Contains(r.URL.Path, "/auth/") {
					fmt.Fprint(w, `{"code":0,"tenant_access_token":"token-never-log","expire":7200}`)
					return
				}
				attempts.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				if strings.HasSuffix(failure, "_timeout") {
					<-r.Context().Done()
					return
				}
				fmt.Fprint(w, `{"code":999}`)
			}))
			defer srv.Close()
			ch := configuredFeishuApp(t, srv.URL)
			var webhookCalls atomic.Int32
			webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { webhookCalls.Add(1); fmt.Fprint(w, `{"code":0}`) }))
			defer webhook.Close()
			smtp := &recordingChannel{}
			d := Dispatcher{Channels: map[string]AlertChannel{"feishu_app": ch, "feishu": &FeishuChannel{URL: webhook.URL}, "smtp": smtp}, DeliveryTimeout: 100 * time.Millisecond, Cooldown: time.Hour}
			now := time.Now()
			for i := range 2 {
				if errs := d.Dispatch(context.Background(), "api", firingRules(Alert{Code: "disk_free"}), now.Add(time.Duration(i)*time.Minute)); len(errs) != 1 {
					t.Fatalf("app failure missing: %v", errs)
				}
			}
			if attempts.Load() != 2 || webhookCalls.Load() != 1 || len(smtp.notices) != 1 {
				t.Fatal("retry or independent cooldown broken")
			}
			if errs := d.Dispatch(context.Background(), "api", healthyRule("disk_free", .5), now.Add(2*time.Minute)); len(errs) != 0 {
				t.Fatal(errs)
			}
			if attempts.Load() != 2 || webhookCalls.Load() != 2 || len(smtp.notices) != 2 || !smtp.notices[1].Recovered {
				t.Fatal("recovery isolation broken")
			}
		})
	}
}

func TestFeishuAppConfigDefaultsValidationAndPartialNoop(t *testing.T) {
	ch := configuredFeishuApp(t, "").(*FeishuAppChannel)
	if ch.BaseURL != "https://open.feishu.cn" || ch.ReceiveIDType != "open_id" {
		t.Fatal("incorrect defaults")
	}
	t.Setenv("OPS_ALERT_FEISHU_WEBHOOK_URL", "https://example.test/hook")
	t.Setenv("OPS_ALERT_SMTP_HOST", "smtp.example.test")
	t.Setenv("OPS_ALERT_SMTP_FROM", "ops@example.test")
	t.Setenv("OPS_ALERT_SMTP_TO", "person@example.test")
	t.Setenv("OPS_ALERT_SMTP_TLS_MODE", "starttls")
	t.Setenv("OPS_ALERT_SMTP_PORT", "587")
	for _, idType := range []string{"open_id", "user_id", "union_id", "email", "chat_id"} {
		t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", idType)
		t.Setenv("OPS_ALERT_FEISHU_BASE_URL", "https://open.larksuite.com")
		channels, issues := alertChannels()
		if len(channels) != 3 || len(issues) != 0 || channels["feishu_app"].(*FeishuAppChannel).ReceiveIDType != idType {
			t.Fatalf("valid config rejected: %v", issues)
		}
	}
	for _, badURL := range []string{"http://example.test", "https://secret-never-log@example.test", "https://example.test?secret-never-log", "https://example.test/#token-never-log", "https://example.test/path", "://"} {
		t.Setenv("OPS_ALERT_FEISHU_BASE_URL", badURL)
		channels, issues := alertChannels()
		if len(channels) != 2 || len(issues) != 1 || strings.Contains(fmt.Sprint(issues), "never-log") {
			t.Fatal("invalid endpoint accepted, leaked or affected other channels")
		}
	}
	t.Setenv("OPS_ALERT_FEISHU_BASE_URL", "")
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "unsupported")
	if channels, issues := alertChannels(); len(channels) != 2 || len(issues) != 1 {
		t.Fatal("invalid recipient type accepted")
	}
	for _, key := range []string{"OPS_ALERT_FEISHU_APP_ID", "OPS_ALERT_FEISHU_APP_SECRET", "OPS_ALERT_FEISHU_RECEIVE_ID"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "")
			if channels, issues := alertChannels(); len(channels) != 2 || len(issues) != 0 {
				t.Fatal("partial config is not a safe no-op")
			}
		})
	}
}

func TestFeishuAppRefreshesTokenBeforeExpiry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/auth/") {
			fmt.Fprintf(w, `{"code":0,"tenant_access_token":"token-%d","expire":7200}`, calls.Add(1))
			return
		}
		if r.Header.Get("Authorization") != fmt.Sprintf("Bearer token-%d", calls.Load()) {
			t.Error("stale token used")
		}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer srv.Close()
	ch := configuredFeishuApp(t, srv.URL).(*FeishuAppChannel)
	for i := range 2 {
		if err := ch.Send(context.Background(), Notice{}); err != nil {
			t.Fatal(err)
		}
		if calls.Load() != int32(i+1) {
			t.Fatal("token was not refreshed")
		}
		ch.mu.Lock()
		if remaining := time.Until(ch.refreshAt); remaining < 118*time.Minute || remaining > 119*time.Minute {
			t.Error("token not scheduled for early refresh")
		}
		ch.refreshAt = time.Now().Add(-time.Second)
		ch.mu.Unlock()
	}
}

func TestFeishuAppRejectsInvalidTokenAndRetries(t *testing.T) {
	for _, reply := range []string{`{"code":0,"expire":7200}`, `{"code":0,"tenant_access_token":"token-never-log","expire":0}`, `{"code":0,"tenant_access_token":"token-never-log","expire":-1}`} {
		t.Run(reply, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if !strings.Contains(r.URL.Path, "/auth/") {
					t.Error("sent with invalid token")
				}
				fmt.Fprint(w, reply)
			}))
			defer srv.Close()
			ch := configuredFeishuApp(t, srv.URL)
			for range 2 {
				if err := ch.Send(context.Background(), Notice{}); err == nil || strings.Contains(err.Error(), "token-never-log") {
					t.Fatal("invalid token accepted or leaked")
				}
			}
			if calls.Load() != 2 {
				t.Fatal("failed token was cached")
			}
		})
	}
}

func TestFeishuAppNeverFollowsCredentialRedirects(t *testing.T) {
	for _, stage := range []string{"token", "message"} {
		t.Run(stage, func(t *testing.T) {
			var redirected atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1); fmt.Fprint(w, `{"code":0}`) }))
			defer target.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if stage == "message" && strings.Contains(r.URL.Path, "/auth/") {
					fmt.Fprint(w, `{"code":0,"tenant_access_token":"token-never-log","expire":7200}`)
					return
				}
				http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
			}))
			defer srv.Close()
			ch := configuredFeishuApp(t, srv.URL).(*FeishuAppChannel)
			ch.Client = srv.Client()
			if err := ch.Send(context.Background(), Notice{}); err == nil {
				t.Fatal("redirect accepted")
			}
			if redirected.Load() != 0 {
				t.Fatal("credentials forwarded to redirect")
			}
		})
	}
}

func TestFeishuAppTokenWaitRespectsCancellation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/auth/") {
			close(started)
			<-release
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"token-never-log","expire":7200}`)
			return
		}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer srv.Close()
	defer close(release)
	ch := configuredFeishuApp(t, srv.URL)
	done := make(chan error, 1)
	go func() { done <- ch.Send(context.Background(), Notice{}) }()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := ch.Send(ctx, Notice{}); err == nil {
		t.Fatal("token wait ignored deadline")
	}
	// Release the first refresh and wait for its successful send before teardown.
	release <- struct{}{}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNewFeishuAppChannelFromEnvAndSendResolvedText(t *testing.T) {
	var mu sync.Mutex
	var recipients []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"token-never-log","expire":7200}`)
		case "/open-apis/im/v1/messages":
			var body struct {
				ReceiveID string `json:"receive_id"`
				Content   string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			recipients = append(recipients, r.URL.Query().Get("receive_id_type")+":"+body.ReceiveID)
			mu.Unlock()
			fmt.Fprint(w, `{"code":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("OPS_ALERT_FEISHU_APP_ID", "")
	t.Setenv("OPS_ALERT_FEISHU_APP_SECRET", "")
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID", "")
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "")
	t.Setenv("OPS_ALERT_FEISHU_BASE_URL", srv.URL)
	if ch, issue := NewFeishuAppChannelFromEnv(nil); ch != nil || issue != "" {
		t.Fatal("unconfigured app channel must be a silent no-op")
	}
	t.Setenv("OPS_ALERT_FEISHU_APP_ID", "test-app")
	t.Setenv("OPS_ALERT_FEISHU_APP_SECRET", "secret-never-log")
	if ch, issue := NewFeishuAppChannelFromEnv(nil); ch != nil || issue != "" {
		t.Fatal("app without recipient or store must be a no-op")
	}
	store := &memoryFeishuTargetStore{}
	ch, issue := NewFeishuAppChannelFromEnv(store)
	if ch == nil || issue != "" {
		t.Fatalf("store-backed app channel rejected: %q", issue)
	}
	if err := ch.SendResolvedText(context.Background(), "hello"); err == nil || strings.Contains(err.Error(), "never-log") {
		t.Fatalf("missing target must fail without leaking: %v", err)
	}
	store.target = FeishuTarget{ReceiveIDType: "chat_id", ReceiveID: "oc_dynamic"}
	if err := ch.SendResolvedText(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID", "ou_fallback")
	fallback, _ := NewFeishuAppChannelFromEnv(&memoryFeishuTargetStore{})
	if err := fallback.SendResolvedText(context.Background(), "hello"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "unsupported")
	if ch, issue := NewFeishuAppChannelFromEnv(nil); ch != nil || issue != "invalid Feishu app configuration" {
		t.Fatalf("invalid config accepted: %q", issue)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(recipients, ",") != "chat_id:oc_dynamic,open_id:ou_fallback" {
		t.Fatalf("recipients = %v", recipients)
	}
}

type reviewCalls struct{ reactions, gets, cards atomic.Int32 }

func reviewTestChannel(t *testing.T) (*FeishuAppChannel, *reviewCalls) {
	calls := new(reviewCalls)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"token","expire":7200}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Error("missing bearer token")
		}
		path := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages")
		switch {
		case path == "" && r.Method == "POST":
			calls.cards.Add(1)
			fmt.Fprint(w, `{"code":0}`)
		case strings.HasSuffix(path, "/reactions") && r.Method == "POST":
			calls.reactions.Add(1)
			var body map[string]map[string]string
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["reaction_type"]["emoji_type"] != "OnIt" {
				t.Error("wrong reaction")
			}
			if path == "/reject/reactions" {
				fmt.Fprint(w, `{"code":42}`)
				return
			}
			fmt.Fprint(w, `{"code":0}`)
		case r.Method == "GET":
			calls.gets.Add(1)
			id, kind := "test-app", "app"
			switch path {
			case "/self":
			case "/large":
				fmt.Fprintf(w, `{"code":0,"data":{"items":[{"body":{"content":%q},"sender":{"sender_type":"app","id":"test-app"}}]}}`, strings.Repeat("x", 128<<10))
				return
			case "/retry", "/replay":
				if calls.gets.Load() == 1 || (path == "/replay" && calls.gets.Load() == 2) {
					w.WriteHeader(503)
					return
				}
			case "/other":
				id = "another-app"
			case "/user":
				kind = "user"
			case "/http":
				w.WriteHeader(503)
				return
			case "/api":
				fmt.Fprint(w, `{"code":42}`)
				return
			default:
				t.Errorf("unexpected GET %s", path)
			}
			fmt.Fprintf(w, `{"code":0,"data":{"items":[{"sender":{"sender_type":%q,"id":%q}}]}}`, kind, id)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return configuredFeishuApp(t, srv.URL).(*FeishuAppChannel), calls
}

func TestReviewMessageAPIs(t *testing.T) {
	ch, calls := reviewTestChannel(t)
	ctx := context.Background()
	for _, tc := range []struct {
		id, emoji string
		fail      bool
	}{{"msg", " OnIt ", false}, {"reject", "OnIt", true}, {" ", "OnIt", true}, {"msg", " ", true}} {
		if err := ch.AddMessageReaction(ctx, tc.id, tc.emoji); (err != nil) != tc.fail {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	for _, tc := range []struct {
		id         string
		self, fail bool
	}{{"self", true, false}, {"other", false, false}, {"user", false, false}, {"http", false, true}, {"api", false, true}, {" ", false, true}} {
		if got, err := ch.IsMessageFromSelf(ctx, tc.id); got != tc.self || (err != nil) != tc.fail {
			t.Errorf("%+v: %v %v", tc, got, err)
		}
	}
	if calls.reactions.Load() != 2 || calls.gets.Load() != 5 {
		t.Fatal("unexpected API calls")
	}
}

func TestReviewLargeParent(t *testing.T) {
	ch, _ := reviewTestChannel(t)
	if self, err := ch.IsMessageFromSelf(context.Background(), "large"); err != nil || !self {
		t.Fatalf("self=%v err=%v", self, err)
	}
}
