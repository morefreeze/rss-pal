package feedback

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/opsmonitor"
)

type textSender interface {
	SendText(context.Context, string) error
}

// appTextSender adapts the Feishu app channel, which resolves its recipient
// from the shared alert TargetStore (or static env fallback) at send time.
type appTextSender struct{ ch *opsmonitor.FeishuAppChannel }

func (a appTextSender) SendText(ctx context.Context, text string) error {
	return a.ch.SendResolvedText(ctx, text)
}

type namedSender struct {
	name   string
	sender textSender
}

// multiSender delivers to every channel; one failing channel never suppresses
// the others. Errors carry only channel names, never URLs or credentials.
type multiSender []namedSender

func (m multiSender) SendText(ctx context.Context, text string) error {
	var failed []string
	for _, s := range m {
		if err := s.sender.SendText(ctx, text); err != nil {
			failed = append(failed, s.name)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("feedback notification failed on channels %v", failed)
	}
	return nil
}

type Notifier struct {
	sender      textSender
	channels    []string
	slots       chan struct{}
	mu          sync.Mutex
	windowStart time.Time
	attempts    int
	wg          sync.WaitGroup
}

// NewNotifier wires Feishu delivery for new feedback:
//   - disabled when FEEDBACK_FEISHU_ENABLED is false;
//   - only the dedicated FEEDBACK_FEISHU_WEBHOOK_URL when it is set;
//   - otherwise every configured ops alert Feishu channel: the custom-bot
//     webhook (OPS_ALERT_FEISHU_WEBHOOK_URL, already resolved into cfg) and the
//     Feishu app bot (OPS_ALERT_FEISHU_APP_*, recipient resolved via store).
//
// store may be nil (static OPS_ALERT_FEISHU_RECEIVE_ID only). The startup log
// lists channel names only and never prints URLs, secrets or app credentials.
func NewNotifier(cfg config.FeedbackConfig, store opsmonitor.FeishuTargetStore) *Notifier {
	n := &Notifier{slots: make(chan struct{}, 4)}
	if !cfg.FeishuEnabled {
		log.Print("feedback feishu notifier disabled")
		return n
	}
	var senders multiSender
	var issues []string
	if cfg.FeishuWebhookURL != "" {
		name := "feishu"
		if cfg.FeishuDedicated {
			name = "feedback_webhook"
		}
		if endpoint, err := opsmonitor.ValidateFeishuWebhookURL(cfg.FeishuWebhookURL); err != nil {
			issues = append(issues, "invalid "+name+" webhook configuration")
		} else {
			senders = append(senders, namedSender{name: name, sender: &opsmonitor.FeishuChannel{URL: endpoint, Secret: cfg.FeishuSecret}})
		}
	}
	if !cfg.FeishuDedicated {
		if app, issue := opsmonitor.NewFeishuAppChannelFromEnv(store); app != nil {
			senders = append(senders, namedSender{name: "feishu_app", sender: appTextSender{ch: app}})
		} else if issue != "" {
			issues = append(issues, issue)
		}
	}
	for _, s := range senders {
		n.channels = append(n.channels, s.name)
	}
	if len(senders) == 0 {
		log.Printf("feedback feishu notifier unconfigured: issues=%v", issues)
		return n
	}
	n.sender = senders
	if len(issues) > 0 {
		log.Printf("feedback feishu notifier enabled: channels=%v issues=%v", n.channels, issues)
	} else {
		log.Printf("feedback feishu notifier enabled: channels=%v", n.channels)
	}
	return n
}

// Channels reports the enabled delivery channel names (for logs and tests).
func (n *Notifier) Channels() []string {
	if n == nil {
		return nil
	}
	return append([]string(nil), n.channels...)
}

func (n *Notifier) NotifyAsync(item model.AdminFeedbackDTO) {
	if n == nil || n.sender == nil {
		return
	}
	select {
	case n.slots <- struct{}{}:
	default:
		log.Print("feedback: notification concurrency limit")
		return
	}
	n.mu.Lock()
	now := time.Now()
	if now.Sub(n.windowStart) >= 10*time.Minute {
		n.windowStart = now
		n.attempts = 0
	}
	if n.attempts >= 20 {
		n.mu.Unlock()
		<-n.slots
		log.Print("feedback: notification rate limit")
		return
	}
	n.attempts++
	n.mu.Unlock()
	text := notificationText(item)
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		defer func() { <-n.slots }()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := n.sender.SendText(ctx, text); err != nil {
			log.Printf("feedback: notification delivery failed: %v", err)
		}
	}()
}
func sanitizeText(text string, singleLine bool, limit int) string {
	text = strings.Map(func(r rune) rune {
		switch r {
		case '<':
			return '＜'
		case '>':
			return '＞'
		}
		if (r < 32 && r != '\n') || r == 127 {
			return -1
		}
		if singleLine && r == '\n' {
			return ' '
		}
		return r
	}, text)
	runes := []rune(text)
	if limit > 0 && len(runes) > limit {
		text = string(runes[:limit])
	}
	return text
}
func notificationText(item model.AdminFeedbackDTO) string {
	source := "匿名"
	if item.UserID != nil {
		source = fmt.Sprintf("用户 #%d %s %s", *item.UserID, sanitizeText(item.Username, true, 200), sanitizeText(item.Nickname, true, 200))
	}
	return fmt.Sprintf("RSS Pal 用户反馈 #%d [%s]\n%s\n%s\n%s\n联系：%s\n页面：%s\n管理：/admin/feedback", item.ID, sanitizeText(item.Category, true, 32), source, sanitizeText(item.Title, true, 200), sanitizeText(item.Content, false, 200), sanitizeText(item.Contact, true, 200), sanitizeText(RedactPageURL(item.PageURL), true, 500))
}
