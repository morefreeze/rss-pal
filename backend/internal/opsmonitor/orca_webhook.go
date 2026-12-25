package opsmonitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// The Orca webhook mirrors the Feishu notice wording so a receiver can tell a
// measured recovery apart from a cleared statistics window, and so an
// automation can filter on stable flat keys instead of parsing text.
const (
	orcaWebhookKind       = "ops_alert"
	orcaEventAlert        = "alert"
	orcaEventRecovered    = "recovered"
	orcaEventCleared      = "window_cleared"
	orcaSettingTestRule   = "feishu_setting_test"
	orcaWebhookTimeout    = 5 * time.Second
	orcaBreakerFailures   = 3
	orcaBreakerSuspension = 5 * time.Minute
	orcaWebhookUserAgent  = "rss-pal-opsmonitor/1"
)

// OrcaWebhookChannel forwards ops alert notices to an Orca webhook. It is a
// separate AlertChannel on purpose: Orca delivery must never gate, delay or
// fail Feishu delivery. Applies is the first filter layer; the receiving
// automation re-checks the same flat payload fields as its second layer.
type OrcaWebhookChannel struct {
	URL     string
	ChatID  string
	Timeout time.Duration
	Client  *http.Client
	// Resolve reuses the Feishu app recipient resolution, so forwarding can
	// only ever target the chat the alert workflow already posts to.
	Resolve func(context.Context) (FeishuTarget, error)

	mu         sync.Mutex
	failures   int
	openUntil  time.Time
	loggedOpen bool
	now        func() time.Time
}

// ValidateOrcaWebhookURL accepts HTTPS endpoints only, plus loopback HTTP for
// test stubs. The URL carries a key in its path, so it is never logged.
func ValidateOrcaWebhookURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("invalid Orca webhook configuration")
	}
	secure := u.Scheme == "https"
	if u.Scheme == "http" {
		ip := net.ParseIP(u.Hostname())
		secure = ip != nil && ip.IsLoopback()
	}
	if !secure || strings.ContainsAny(raw, "\r\n") {
		return "", errors.New("invalid Orca webhook configuration")
	}
	return raw, nil
}

// NewOrcaWebhookChannelFromEnv builds the forwarding channel from
// OPS_ORCA_WEBHOOK_URL and OPS_ORCA_WEBHOOK_CHAT_ID. It returns (nil, "") when
// forwarding is disabled and (nil, issue) when forwarding is requested but
// unusable. The issue never contains the webhook URL or its path key.
func NewOrcaWebhookChannelFromEnv(resolve func(context.Context) (FeishuTarget, error)) (*OrcaWebhookChannel, string) {
	raw := strings.TrimSpace(os.Getenv("OPS_ORCA_WEBHOOK_URL"))
	if raw == "" {
		return nil, ""
	}
	endpoint, err := ValidateOrcaWebhookURL(raw)
	if err != nil {
		return nil, "invalid Orca webhook configuration"
	}
	// Fail closed: forwarding is only enabled for one explicitly named group.
	chatID := strings.TrimSpace(os.Getenv("OPS_ORCA_WEBHOOK_CHAT_ID"))
	if chatID == "" {
		return nil, "OPS_ORCA_WEBHOOK_CHAT_ID is required to enable Orca webhook forwarding"
	}
	if resolve == nil {
		return nil, "Orca webhook forwarding requires the Feishu app alert channel"
	}
	return &OrcaWebhookChannel{URL: endpoint, ChatID: chatID, Timeout: orcaWebhookTimeout, Resolve: resolve}, ""
}

func (o *OrcaWebhookChannel) clock() time.Time {
	if o.now != nil {
		return o.now()
	}
	return time.Now()
}

func (o *OrcaWebhookChannel) endpointHost() string {
	u, err := url.Parse(o.URL)
	if err != nil || u.Hostname() == "" {
		return "configured endpoint"
	}
	return u.Hostname()
}

func (o *OrcaWebhookChannel) suspended() (bool, time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.openUntil.IsZero() {
		return false, 0
	}
	now := o.clock()
	if !now.Before(o.openUntil) {
		o.openUntil = time.Time{}
		o.loggedOpen = false
		return false, 0
	}
	remaining := o.openUntil.Sub(now)
	if !o.loggedOpen {
		o.loggedOpen = true
		log.Printf("ops alert Orca webhook suspended for %s after %d consecutive failures host=%s", remaining.Round(time.Second), orcaBreakerFailures, o.endpointHost())
	}
	return true, remaining
}

func (o *OrcaWebhookChannel) record(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err == nil {
		o.failures = 0
		o.openUntil = time.Time{}
		o.loggedOpen = false
		return
	}
	o.failures++
	if o.failures >= orcaBreakerFailures {
		o.openUntil = o.clock().Add(orcaBreakerSuspension)
	}
}

// gate decides whether a notice belongs to the watched group and returns the
// recipient it resolved. Anything that cannot be proven to target the
// configured group declines, including an unreadable target and a suspended
// endpoint, so forwarding stays fail-closed.
func (o *OrcaWebhookChannel) gate(ctx context.Context, n Notice) (FeishuTarget, bool) {
	if o == nil || o.URL == "" || strings.TrimSpace(o.ChatID) == "" {
		return FeishuTarget{}, false
	}
	if n.Alert.Code == orcaSettingTestRule {
		return FeishuTarget{}, false
	}
	if open, _ := o.suspended(); open {
		return FeishuTarget{}, false
	}
	target, err := o.Resolve(ctx)
	if err != nil || !sameAlertChat(target, o.ChatID) {
		return FeishuTarget{}, false
	}
	return target, true
}

// Applies implements ChannelFilter. A declined notice is skipped without
// touching Dispatcher delivery state, so it can never produce a recovery for
// an alert that was never forwarded.
func (o *OrcaWebhookChannel) Applies(ctx context.Context, n Notice) (bool, error) {
	_, ok := o.gate(ctx, n)
	return ok, nil
}

func sameAlertChat(target FeishuTarget, chatID string) bool {
	return strings.TrimSpace(target.ReceiveIDType) == "chat_id" && strings.TrimSpace(target.ReceiveID) == strings.TrimSpace(chatID)
}

func orcaEventType(n Notice) string {
	switch {
	case !n.Recovered:
		return orcaEventAlert
	case n.current.samples != nil && n.current.samples.completed == 0:
		return orcaEventCleared
	default:
		return orcaEventRecovered
	}
}

func orcaTitle(n Notice) string {
	label := "ALERT"
	switch orcaEventType(n) {
	case orcaEventRecovered:
		label = "RECOVERED"
	case orcaEventCleared:
		label = "WINDOW CLEARED"
	}
	return fmt.Sprintf("RSS Pal [%s] %s %s", n.Process, label, n.Alert.Code)
}

func orcaMessage(n Notice) string {
	s := n.current.samples
	switch orcaEventType(n) {
	case orcaEventCleared:
		return "统计窗口已清空（0/0，无新样本），不代表服务恢复已验证；上次告警：" + n.Alert.Message
	case orcaEventRecovered:
		if s != nil {
			return fmt.Sprintf("已恢复：%s（失败 %d / %s %d）", n.Alert.Message, s.failed, s.unit, s.completed)
		}
		return "已恢复：" + n.Alert.Message
	default:
		return n.Alert.Message
	}
}

// ruleFamily groups the alert codes so an automation can match a class of
// signals ("db_pool", "disk", "quota") instead of every individual code.
func ruleFamily(code string) string {
	prefixes := []struct{ prefix, family string }{
		{"ai_failure_", "ai_failure"},
		{"ai_terminal_", "ai_terminal"},
		{"ai_metrics_", "ai_metrics"},
		{"db_pool_", "db_pool"},
		{"disk_", "disk"},
		{"memory_", "memory"},
		{"quota_", "quota"},
		{"explore_", "explore"},
		{"captcha_", "captcha"},
		{"limit_", "limit"},
		{"estimated_", "cost"},
		{"monitor_", "monitor"},
		{"feishu_", "test"},
	}
	for _, entry := range prefixes {
		if strings.HasPrefix(code, entry.prefix) {
			return entry.family
		}
	}
	return code
}

type orcaWebhookPayload struct {
	Schema     string  `json:"schema"`
	Source     string  `json:"source"`
	Kind       string  `json:"kind"`
	ChatID     string  `json:"chat_id"`
	ChatName   string  `json:"chat_name,omitempty"`
	EventType  string  `json:"event_type"`
	Rule       string  `json:"rule"`
	RuleFamily string  `json:"rule_family"`
	Severity   string  `json:"severity"`
	Process    string  `json:"process"`
	Title      string  `json:"title"`
	Message    string  `json:"message"`
	Value      float64 `json:"value"`
	Threshold  float64 `json:"threshold"`
	DedupeKey  string  `json:"dedupe_key"`
	OccurredAt string  `json:"occurred_at"`
	Text       string  `json:"text"`
}

func (o *OrcaWebhookChannel) payload(target FeishuTarget, n Notice) orcaWebhookPayload {
	return orcaWebhookPayload{
		Schema:     "rsspal.ops_alert.v1",
		Source:     "rss-pal",
		Kind:       orcaWebhookKind,
		ChatID:     strings.TrimSpace(target.ReceiveID),
		ChatName:   strings.TrimSpace(target.TargetName),
		EventType:  orcaEventType(n),
		Rule:       n.Alert.Code,
		RuleFamily: ruleFamily(n.Alert.Code),
		Severity:   n.Alert.Severity,
		Process:    n.Process,
		Title:      orcaTitle(n),
		Message:    orcaMessage(n),
		Value:      n.Alert.Value,
		Threshold:  n.Alert.Threshold,
		DedupeKey:  n.Process + ":" + n.Alert.Code,
		OccurredAt: n.At.UTC().Format(time.RFC3339),
		Text:       n.text(),
	}
}

// Send posts one notice. Errors are fixed strings: the webhook URL carries a
// key, so it must never appear in logs or returned errors.
func (o *OrcaWebhookChannel) Send(ctx context.Context, n Notice) error {
	if o == nil || o.URL == "" {
		return nil
	}
	target, ok := o.gate(ctx, n)
	if !ok {
		// Same gate as Applies: a direct Send of a foreign or suspended
		// notice is a no-op rather than a delivery failure.
		return nil
	}
	body, err := json.Marshal(o.payload(target, n))
	if err != nil {
		err = errors.New("Orca webhook payload failed")
		o.record(err)
		return err
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = orcaWebhookTimeout
	}
	sendCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(sendCtx, http.MethodPost, o.URL, bytes.NewReader(body))
	if err != nil {
		err = errors.New("Orca webhook request failed")
		o.record(err)
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", orcaWebhookUserAgent)
	client := o.Client
	if client == nil {
		client = &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	res, err := client.Do(req)
	if err != nil {
		err = errors.New("Orca webhook request failed")
		o.record(err)
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 8<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		err = fmt.Errorf("Orca webhook HTTP %d", res.StatusCode)
		o.record(err)
		return err
	}
	o.record(nil)
	return nil
}
