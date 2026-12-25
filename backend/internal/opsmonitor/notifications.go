package opsmonitor

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Notice struct {
	Process   string
	Alert     Alert
	Recovered bool
	At        time.Time
	current   observation
}

func (n Notice) text() string {
	at := n.At.UTC().Format(time.RFC3339)
	if n.Recovered {
		if s := n.current.samples; s != nil && s.completed == 0 {
			return fmt.Sprintf("RSS Pal [%s] WINDOW CLEARED %s\n统计窗口已清空（0/0，无新样本），不代表服务恢复已验证\n上次告警：%s\nprevious_alert_value=%.4g previous_threshold=%.4g\n%s", n.Process, n.Alert.Code, n.Alert.Message, n.Alert.Value, n.Alert.Threshold, at)
		}
		detail := ""
		if s := n.current.samples; s != nil {
			detail = fmt.Sprintf("（失败 %d / %s %d）\n", s.failed, s.unit, s.completed)
		}
		return fmt.Sprintf("RSS Pal [%s] RECOVERED %s\n上次告警：%s\n%scurrent_value=%.4g previous_alert_value=%.4g previous_threshold=%.4g\n%s", n.Process, n.Alert.Code, n.Alert.Message, detail, n.current.value, n.Alert.Value, n.Alert.Threshold, at)
	}
	return fmt.Sprintf("RSS Pal [%s] ALERT %s\n%s\nvalue=%.4g threshold=%.4g\n%s", n.Process, n.Alert.Code, n.Alert.Message, n.Alert.Value, n.Alert.Threshold, at)
}

type AlertChannel interface {
	Send(context.Context, Notice) error
}

// ChannelFilter lets a channel decline a notice before delivery. Declining is
// not a delivery failure: no cooldown is recorded and no recovery is emitted,
// because that alert was never sent through the channel.
type ChannelFilter interface {
	Applies(context.Context, Notice) (bool, error)
}

type FeishuChannel struct {
	URL, Secret string
	Client      *http.Client
}

func feishuSignature(timestamp, secret string) string {
	mac := hmac.New(sha256.New, []byte(timestamp+"\n"+secret))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}
func (f *FeishuChannel) Send(ctx context.Context, n Notice) error {
	return f.sendTextAt(ctx, n.text(), n.At)
}

func (f *FeishuChannel) SendText(ctx context.Context, text string) error {
	return f.sendTextAt(ctx, text, time.Now())
}

func ValidateFeishuWebhookURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return "", errors.New("invalid Feishu webhook configuration")
	}
	return raw, nil
}

func (f *FeishuChannel) sendTextAt(ctx context.Context, text string, at time.Time) error {
	payload := map[string]any{"msg_type": "text", "content": map[string]string{"text": text}}
	if f.Secret != "" {
		ts := strconv.FormatInt(at.Unix(), 10)
		payload["timestamp"], payload["sign"] = ts, feishuSignature(ts, f.Secret)
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.URL, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid Feishu endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("Feishu request failed")
	} // URL contains credentials.
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Feishu HTTP %d", res.StatusCode)
	}
	var reply struct {
		Code       *int `json:"code"`
		StatusCode *int `json:"StatusCode"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&reply) != nil {
		return errors.New("invalid Feishu response")
	}
	if (reply.Code == nil && reply.StatusCode == nil) || (reply.Code != nil && *reply.Code != 0) || (reply.StatusCode != nil && *reply.StatusCode != 0) {
		return errors.New("Feishu rejected notification")
	}
	return nil
}

type SMTPChannel struct {
	Host, Port, User, Pass, From string
	To                           []string
	Mode                         string
	tlsConfig                    *tls.Config // tests supply a local CA; production always verifies certificates.
}

func (s *SMTPChannel) message(n Notice) []byte {
	return []byte("From: " + s.From + "\r\nTo: " + strings.Join(s.To, ", ") + "\r\nDate: " + n.At.Format(time.RFC1123Z) + "\r\nSubject: " + mime.QEncoding.Encode("utf-8", strings.SplitN(n.text(), "\n", 2)[0]) + "\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: base64\r\n\r\n" + wrapBase64([]byte(n.text())) + "\r\n")
}
func wrapBase64(b []byte) string {
	s := base64.StdEncoding.EncodeToString(b)
	var out []string
	for len(s) > 76 {
		out = append(out, s[:76])
		s = s[76:]
	}
	return strings.Join(append(out, s), "\r\n")
}
func (s *SMTPChannel) Send(ctx context.Context, n Notice) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(s.Host, s.Port))
	if err != nil {
		return errors.New("SMTP connection failed")
	}
	defer conn.Close()
	rawConn := conn
	stop := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	tc := s.tlsConfig
	if tc == nil {
		tc = &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}
	}
	if s.Mode == "tls" {
		conn = tls.Client(conn, tc)
	}
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return errors.New("SMTP greeting failed")
	}
	defer c.Close()
	if s.Mode != "tls" {
		if err := c.StartTLS(tc); err != nil {
			return errors.New("SMTP STARTTLS failed")
		}
	}
	if s.User != "" {
		if err := c.Auth(smtp.PlainAuth("", s.User, s.Pass, s.Host)); err != nil {
			return errors.New("SMTP authentication failed")
		}
	}
	if err := c.Mail(s.From); err != nil {
		return errors.New("SMTP sender rejected")
	}
	for _, to := range s.To {
		if err := c.Rcpt(to); err != nil {
			return errors.New("SMTP recipient rejected")
		}
	}
	w, err := c.Data()
	if err != nil {
		return errors.New("SMTP DATA failed")
	}
	if _, err := w.Write(s.message(n)); err != nil {
		_ = w.Close()
		return errors.New("SMTP write failed")
	}
	if err := w.Close(); err != nil {
		return errors.New("SMTP delivery failed")
	}
	if err := c.Quit(); err != nil {
		return errors.New("SMTP QUIT failed")
	}
	return nil
}

// Configuration errors disable only the affected channel, never service startup.
func alertChannels() (map[string]AlertChannel, []string) {
	return alertChannelsWithTargetStore(nil)
}

func alertChannelsWithTargetStore(store FeishuTargetStore) (map[string]AlertChannel, []string) {
	channels := map[string]AlertChannel{}
	issues := []string{}
	app, appIssue := NewFeishuAppChannelFromEnv(store)
	if app != nil {
		channels["feishu_app"] = app
	} else if appIssue != "" {
		issues = append(issues, appIssue)
	}
	// Orca forwarding reuses the Feishu app recipient resolution so it can only
	// ever forward the alerts that already target the configured alert group.
	var orcaResolve func(context.Context) (FeishuTarget, error)
	if app != nil {
		orcaResolve = func(ctx context.Context) (FeishuTarget, error) {
			target, _, err := app.ResolveTarget(ctx)
			return target, err
		}
	}
	if orca, issue := NewOrcaWebhookChannelFromEnv(orcaResolve); orca != nil {
		channels["orca"] = orca
	} else if issue != "" {
		issues = append(issues, issue)
	}
	if webhook, issue := NewFeishuWebhookChannelFromEnv(); webhook != nil {
		channels["feishu"] = webhook
	} else if issue != "" {
		issues = append(issues, issue)
	}
	if host := os.Getenv("OPS_ALERT_SMTP_HOST"); host != "" {
		s := &SMTPChannel{Host: host, Port: envDefault("OPS_ALERT_SMTP_PORT", "587"), User: os.Getenv("OPS_ALERT_SMTP_USER"), Pass: os.Getenv("OPS_ALERT_SMTP_PASS"), From: os.Getenv("OPS_ALERT_SMTP_FROM"), Mode: envDefault("OPS_ALERT_SMTP_TLS_MODE", "starttls")}
		valid := s.Mode == "tls" || s.Mode == "starttls"
		port, err := strconv.Atoi(s.Port)
		valid = valid && err == nil && port > 0 && port <= 65535
		from, err := mail.ParseAddress(s.From)
		valid = valid && err == nil && !strings.ContainsAny(s.From, "\r\n")
		if err == nil {
			s.From = from.Address
		}
		to, err := mail.ParseAddressList(os.Getenv("OPS_ALERT_SMTP_TO"))
		valid = valid && err == nil && len(to) > 0
		for _, addr := range to {
			s.To = append(s.To, addr.Address)
		}
		if valid {
			channels["smtp"] = s
		} else {
			issues = append(issues, "invalid SMTP alert configuration")
		}
	}
	return channels, issues
}

// NewFeishuAppChannelFromEnv builds the Feishu app alert channel from the
// OPS_ALERT_FEISHU_APP_* environment exactly as the alert dispatcher does.
// It returns (nil, "") when the channel is not configured and (nil, issue)
// when it is configured but invalid. The issue never contains credentials.
func NewFeishuAppChannelFromEnv(store FeishuTargetStore) (*FeishuAppChannel, string) {
	app := &FeishuAppChannel{
		AppID:         strings.TrimSpace(os.Getenv("OPS_ALERT_FEISHU_APP_ID")),
		AppSecret:     strings.TrimSpace(os.Getenv("OPS_ALERT_FEISHU_APP_SECRET")),
		ReceiveID:     strings.TrimSpace(os.Getenv("OPS_ALERT_FEISHU_RECEIVE_ID")),
		ReceiveIDType: envDefault("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "open_id"),
		BaseURL:       envDefault("OPS_ALERT_FEISHU_BASE_URL", "https://open.feishu.cn"),
		TargetStore:   store,
	}
	if app.AppID == "" || app.AppSecret == "" || (app.ReceiveID == "" && store == nil) {
		return nil, ""
	}
	if !validFeishuAppConfig(app) {
		return nil, "invalid Feishu app configuration"
	}
	return app, ""
}

// NewFeishuWebhookChannelFromEnv builds the custom-bot webhook alert channel
// from OPS_ALERT_FEISHU_WEBHOOK_URL / OPS_ALERT_FEISHU_SECRET. It returns
// (nil, "") when unconfigured and (nil, issue) when the URL is invalid.
func NewFeishuWebhookChannelFromEnv() (*FeishuChannel, string) {
	endpoint := os.Getenv("OPS_ALERT_FEISHU_WEBHOOK_URL")
	if endpoint == "" {
		return nil, ""
	}
	endpoint, err := ValidateFeishuWebhookURL(endpoint)
	if err != nil {
		return nil, "invalid Feishu webhook configuration"
	}
	return &FeishuChannel{URL: endpoint, Secret: os.Getenv("OPS_ALERT_FEISHU_SECRET")}, ""
}

func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

type deliveryState struct {
	alert        Alert
	last         time.Time
	delivered    bool
	recoveryLast time.Time
}
type Dispatcher struct {
	mu              sync.Mutex
	Channels        map[string]AlertChannel
	Cooldown        time.Duration
	DeliveryTimeout time.Duration
	states          map[string]map[string]deliveryState
}

func (d *Dispatcher) Dispatch(ctx context.Context, process string, current evaluations, now time.Time) []error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.states == nil {
		d.states = map[string]map[string]deliveryState{}
	}
	cooldown := d.Cooldown
	if cooldown <= 0 {
		cooldown = 30 * time.Minute
	}
	// Each channel owns its state map and runs independently. Every notice gets
	// a fresh timeout, so neither collection nor a previous send consumes it.
	results := make(chan []error, len(d.Channels))
	for name, ch := range d.Channels {
		key := process + ":" + name
		if d.states[key] == nil {
			d.states[key] = map[string]deliveryState{}
		}
		go func(name string, ch AlertChannel, states map[string]deliveryState) {
			var errs []error
			defer func() { results <- errs }()
			codes := make([]string, 0, len(current))
			for code, evaluation := range current {
				if evaluation.state == firing {
					codes = append(codes, code)
				}
			}
			sort.Strings(codes)
			for _, code := range codes {
				a := current[code].alert
				st := states[code]
				if !st.last.IsZero() && now.Sub(st.last) < cooldown {
					st.alert = a
					states[code] = st
					continue
				}
				if ctx.Err() != nil {
					errs = append(errs, ctx.Err())
					return
				}
				n := Notice{Process: process, Alert: a, At: now}
				if !d.applies(ctx, ch, n) {
					st.alert = a
					states[code] = st
					continue
				}
				err := d.send(ctx, ch, n)
				if err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", name, err))
				} else {
					st.delivered = true
					st.last = now
				}
				st.alert = a
				states[code] = st
			}
			for code, st := range states {
				// An unknown or firing observation cancels a pending recovery;
				// re-evaluate on the next tick rather than queueing stale notices.
				v := current[code]
				if v.state != healthy || !st.delivered {
					continue
				}
				if st.recoveryLast.IsZero() || now.Sub(st.recoveryLast) >= cooldown {
					if ctx.Err() != nil {
						errs = append(errs, ctx.Err())
						return
					}
					n := Notice{Process: process, Alert: st.alert, Recovered: true, At: now, current: v.observation}
					if !d.applies(ctx, ch, n) {
						continue
					}
					if err := d.send(ctx, ch, n); err != nil {
						errs = append(errs, fmt.Errorf("%s: %w", name, err))
						states[code] = st
					} else {
						cleared := v.observation.samples != nil && v.observation.samples.completed == 0
						log.Printf("ops alert recovery sent process=%s channel=%s code=%s window_cleared=%t", process, name, code, cleared)
						st.recoveryLast = now
						st.delivered = false
						states[code] = st
					}
				}
			}
		}(name, ch, d.states[key])
	}
	var errs []error
	for range d.Channels {
		errs = append(errs, (<-results)...)
	}
	return errs
}

// applies reports whether the channel accepts the notice. A filter error is
// treated as "cannot prove applicability" and the notice stays undelivered,
// which keeps recovery notices off a channel that never saw the alert.
func (d *Dispatcher) applies(ctx context.Context, ch AlertChannel, n Notice) bool {
	filter, ok := ch.(ChannelFilter)
	if !ok {
		return true
	}
	applies, err := filter.Applies(ctx, n)
	return err == nil && applies
}

func (d *Dispatcher) send(ctx context.Context, ch AlertChannel, n Notice) error {
	timeout := d.DeliveryTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	sendCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return ch.Send(sendCtx, n)
}
