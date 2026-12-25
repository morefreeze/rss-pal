package opsmonitor

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFeishuPayloadSignatureAndResponse(t *testing.T) {
	if got := feishuSignature("1700000000", "secret"); got != "fiWS2+gh28DOydAv7hzONH/mDn9+b1Y4Y5ivXWXy8vA=" {
		t.Fatal(got)
	}
	for _, reply := range []string{`{"code":0}`, `{"StatusCode":0}`, `{"code":19021}`, `{}`, `not-json`} {
		t.Run(reply, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Timestamp string `json:"timestamp"`
					Sign      string `json:"sign"`
					Type      string `json:"msg_type"`
					Content   struct {
						Text string `json:"text"`
					} `json:"content"`
				}
				if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" {
					t.Error("request headers")
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if body.Timestamp != "1700000000" || body.Sign != feishuSignature(body.Timestamp, "secret") || body.Type != "text" || !strings.Contains(body.Content.Text, "RECOVERED") {
					t.Errorf("payload %+v", body)
				}
				fmt.Fprint(w, reply)
			}))
			defer srv.Close()
			f := FeishuChannel{URL: srv.URL, Secret: "secret"}
			err := f.Send(context.Background(), Notice{Process: "api", Recovered: true, At: time.Unix(1700000000, 0)})
			if (err == nil) != (reply == `{"code":0}` || reply == `{"StatusCode":0}`) {
				t.Fatal("response validation", err)
			}
		})
	}
}

func TestFeishuSendTextAndURLValidation(t *testing.T) {
	for _, raw := range []string{"http://example.com", "https://user:pass@example.com", "https:///missing", ""} {
		if _, err := ValidateFeishuWebhookURL(raw); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	if got, err := ValidateFeishuWebhookURL(" https://open.feishu.cn/hook "); err != nil || got != "https://open.feishu.cn/hook" {
		t.Fatalf("%s %v", got, err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
			Timestamp string `json:"timestamp"`
			Sign      string `json:"sign"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload.Content.Text != "feedback" || payload.Timestamp == "" || payload.Sign != feishuSignature(payload.Timestamp, "secret") {
			t.Errorf("%+v", payload)
		}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer srv.Close()
	f := &FeishuChannel{URL: srv.URL, Secret: "secret"}
	if err := f.SendText(context.Background(), "feedback"); err != nil {
		t.Fatal(err)
	}
}

type recordingChannel struct {
	notices []Notice
	fail    bool
}

func (c *recordingChannel) Send(_ context.Context, n Notice) error {
	c.notices = append(c.notices, n)
	if c.fail {
		return errors.New("stub failure")
	}
	return nil
}
func firingRules(alerts ...Alert) evaluations {
	e := evaluations{}
	for _, a := range alerts {
		e.measure(a, true, nil)
	}
	return e
}

func healthyRule(code string, value float64) evaluations {
	e := evaluations{}
	e.measure(Alert{Code: code, Value: value}, false, nil)
	return e
}

func TestDispatcherCooldownRecoveryAndChannelIsolation(t *testing.T) {
	good, bad := &recordingChannel{}, &recordingChannel{fail: true}
	d := Dispatcher{Channels: map[string]AlertChannel{"good": good, "bad": bad}, Cooldown: time.Hour}
	now := time.Now()
	alerts := firingRules(Alert{Code: "memory_usage", Value: 1})
	if len(d.Dispatch(context.Background(), "api", alerts, now)) != 1 {
		t.Fatal("failure not returned")
	}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); d.Dispatch(context.Background(), "api", alerts, now.Add(time.Minute)) }()
	}
	wg.Wait()
	if len(good.notices) != 1 || len(bad.notices) != 11 {
		t.Fatal("cooldown or race")
	}
	d.Dispatch(context.Background(), "api", healthyRule("memory_usage", .5), now.Add(2*time.Minute))
	if len(good.notices) != 2 || !good.notices[1].Recovered || len(bad.notices) != 11 {
		t.Fatal("recovery delivery")
	}
	d.Dispatch(context.Background(), "api", alerts, now.Add(3*time.Minute))
	d.Dispatch(context.Background(), "api", healthyRule("memory_usage", .5), now.Add(4*time.Minute))
	if len(good.notices) != 2 {
		t.Fatal("flapping bypassed cooldown")
	}
	d.Dispatch(context.Background(), "api", alerts, now.Add(time.Hour))
	if len(good.notices) != 3 || len(bad.notices) != 13 {
		t.Fatal("no repeat after cooldown")
	}
}

func TestRecoveryNoticeLabelsPreviousAlertValue(t *testing.T) {
	channel := &recordingChannel{}
	d := Dispatcher{Channels: map[string]AlertChannel{"test": channel}}
	now := time.Now()
	d.Dispatch(context.Background(), "api", firingRules(Alert{Code: "quota_interactive", Message: "今日额度已接近上限", Value: .9849, Threshold: .9}), now)
	d.Dispatch(context.Background(), "api", healthyRule("quota_interactive", .3), now.Add(time.Minute))
	if len(channel.notices) != 2 {
		t.Fatalf("notices=%+v", channel.notices)
	}
	active, recovery := channel.notices[0].text(), channel.notices[1].text()
	if !strings.Contains(active, "\nvalue=0.9849 threshold=0.9\n") {
		t.Fatalf("active notice: %q", active)
	}
	if !strings.Contains(recovery, "\ncurrent_value=0.3 previous_alert_value=0.9849 previous_threshold=0.9\n") || !strings.Contains(recovery, "上次告警：今日额度已接近上限") {
		t.Fatalf("recovery notice misrepresents previous value: %q", recovery)
	}
}

func TestSlowSMTPDoesNotExhaustFeishuOrLaterNoticeBudgets(t *testing.T) {
	// Real TCP SMTP accepts but never sends its greeting; each attempt must
	// time out independently. Feishu is a healthy local HTTP endpoint.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan struct{}, 8)
	smtpDone := make(chan struct{})
	go func() {
		defer close(smtpDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted <- struct{}{}
			conn.SetDeadline(time.Now().Add(3 * time.Second))
			_, _ = io.Copy(io.Discard, conn)
			conn.Close()
		}
	}()
	defer func() { listener.Close(); <-smtpDone }()
	webhooks := make(chan struct{}, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		webhooks <- struct{}{}
		fmt.Fprint(w, `{"code":0}`)
	}))
	defer server.Close()
	host, port, _ := net.SplitHostPort(listener.Addr().String())
	d := Dispatcher{Channels: map[string]AlertChannel{
		"smtp":   &SMTPChannel{Host: host, Port: port, Mode: "starttls"},
		"feishu": &FeishuChannel{URL: server.URL},
	}, Cooldown: 30 * time.Minute, DeliveryTimeout: 250 * time.Millisecond}
	alerts := firingRules(Alert{Code: "disk_free"}, Alert{Code: "memory_usage"})
	now := time.Now()
	done := make(chan []error, 1)
	go func() { done <- d.Dispatch(context.Background(), "api", alerts, now) }()
	for range 2 {
		select {
		case <-webhooks:
		case <-done:
			t.Fatal("slow channel finished before healthy delivery")
		case <-time.After(2 * time.Second):
			t.Fatal("healthy channel starved")
		}
	}
	if errs := <-done; len(errs) != 2 {
		t.Fatalf("SMTP failures: %v", errs)
	}
	if len(accepted) != 2 {
		t.Fatalf("later SMTP notice inherited exhausted budget: %d attempts", len(accepted))
	}
	if errs := d.Dispatch(context.Background(), "api", alerts, now.Add(time.Minute)); len(errs) != 2 {
		t.Fatalf("failed channel not retried: %v", errs)
	}
	if len(accepted) != 4 || len(webhooks) != 0 {
		t.Fatal("healthy cooldown or failed retry incorrect", len(accepted), len(webhooks))
	}
}

func TestCanceledDispatchDoesNotConsumeCooldown(t *testing.T) {
	ch := &recordingChannel{}
	d := Dispatcher{Channels: map[string]AlertChannel{"test": ch}, Cooldown: time.Hour}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	now := time.Now()
	alerts := firingRules(Alert{Code: "disk_free"}, Alert{Code: "memory_usage"})
	d.Dispatch(ctx, "api", alerts, now)
	if len(ch.notices) != 0 {
		t.Fatal("canceled dispatch attempted delivery")
	}
	d.Dispatch(context.Background(), "api", alerts, now.Add(time.Minute))
	if len(ch.notices) != 2 {
		t.Fatal("unattempted notices were suppressed")
	}
}

func TestAlertConfigNoopAndValidation(t *testing.T) {
	for _, k := range []string{"OPS_ALERT_FEISHU_WEBHOOK_URL", "OPS_ALERT_FEISHU_APP_ID", "OPS_ALERT_SMTP_HOST"} {
		t.Setenv(k, "")
	}
	channels, issues := alertChannels()
	if len(channels) != 0 || len(issues) != 0 {
		t.Fatal("not no-op")
	}
	t.Setenv("OPS_ALERT_FEISHU_WEBHOOK_URL", "http://invalid.test/secret")
	t.Setenv("OPS_ALERT_SMTP_HOST", "smtp.example.test")
	t.Setenv("OPS_ALERT_SMTP_FROM", "bad\r\nBcc: leak@example.test")
	channels, issues = alertChannels()
	if len(channels) != 0 || len(issues) != 2 {
		t.Fatal("invalid accepted")
	}
	t.Setenv("OPS_ALERT_FEISHU_WEBHOOK_URL", "https://example.test/hook")
	t.Setenv("OPS_ALERT_SMTP_FROM", "Ops <ops@example.test>")
	t.Setenv("OPS_ALERT_SMTP_TO", "a@example.test, b@example.test")
	t.Setenv("OPS_ALERT_SMTP_PORT", "465")
	t.Setenv("OPS_ALERT_SMTP_TLS_MODE", "tls")
	channels, issues = alertChannels()
	if len(channels) != 2 || len(issues) != 0 {
		t.Fatal("valid rejected", issues)
	}
}

func TestSMTPConstructionAndLocalDelivery(t *testing.T) {
	// Reuse httptest's local test certificate as a CA for the SMTP stub.
	certServer := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	cert := certServer.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certServer.Certificate())
	certServer.Close()
	for _, mode := range []string{"tls", "starttls"} {
		t.Run(mode, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			type result struct {
				body       string
				err        error
				recipients int
			}
			delivered := make(chan result, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					delivered <- result{err: err}
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				serverTLS := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
				if mode == "tls" {
					conn = tls.Server(conn, serverTLS)
				}
				r := textproto.NewReader(bufio.NewReader(conn))
				fmt.Fprint(conn, "220 localhost ESMTP\r\n")
				out := result{}
				for {
					line, err := r.ReadLine()
					if err != nil {
						out.err = err
						delivered <- out
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						fmt.Fprint(conn, "250-localhost\r\n250-STARTTLS\r\n250 AUTH PLAIN\r\n")
					case line == "STARTTLS":
						fmt.Fprint(conn, "220 start TLS\r\n")
						conn = tls.Server(conn, serverTLS)
						r = textproto.NewReader(bufio.NewReader(conn))
					case strings.HasPrefix(line, "AUTH PLAIN"):
						fmt.Fprint(conn, "235 authenticated\r\n")
					case strings.HasPrefix(line, "MAIL FROM:"):
						fmt.Fprint(conn, "250 ok\r\n")
					case strings.HasPrefix(line, "RCPT TO:"):
						out.recipients++
						fmt.Fprint(conn, "250 ok\r\n")
					case line == "DATA":
						fmt.Fprint(conn, "354 send data\r\n")
						b, e := io.ReadAll(r.DotReader())
						out.body = string(b)
						if e != nil {
							out.err = e
							delivered <- out
							return
						}
						fmt.Fprint(conn, "250 queued\r\n")
					case line == "QUIT":
						fmt.Fprint(conn, "221 bye\r\n")
						delivered <- out
						return
					default:
						out.err = fmt.Errorf("unexpected SMTP command %q", line)
						delivered <- out
						return
					}
				}
			}()
			host, port, _ := net.SplitHostPort(listener.Addr().String())
			s := SMTPChannel{Host: host, Port: port, Mode: mode, User: "local", Pass: "test-only", From: "ops@example.test", To: []string{"a@example.test", "b@example.test"}, tlsConfig: &tls.Config{RootCAs: roots, ServerName: host, MinVersion: tls.VersionTLS12}}
			n := Notice{Process: "api", Alert: Alert{Code: "disk_free", Message: "磁盘不足"}, At: time.Now()}
			if err := s.Send(context.Background(), n); err != nil {
				t.Fatal(err)
			}
			got := <-delivered
			if got.err != nil || got.recipients != 2 {
				t.Fatal(got)
			}
			msg, err := mail.ReadMessage(strings.NewReader(got.body))
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, msg.Body))
			if err != nil || string(decoded) != n.text() {
				t.Fatal("body", string(decoded), err)
			}
			if msg.Header.Get("From") != "ops@example.test" || !strings.Contains(msg.Header.Get("To"), "b@example.test") {
				t.Fatal("headers", msg.Header)
			}
		})
	}
}
