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
type Notifier struct {
	sender      textSender
	slots       chan struct{}
	mu          sync.Mutex
	windowStart time.Time
	attempts    int
	wg          sync.WaitGroup
}

func NewNotifier(cfg config.FeedbackConfig) *Notifier {
	n := &Notifier{slots: make(chan struct{}, 4)}
	if !cfg.FeishuEnabled || cfg.FeishuWebhookURL == "" {
		return n
	}
	endpoint, err := opsmonitor.ValidateFeishuWebhookURL(cfg.FeishuWebhookURL)
	if err != nil {
		log.Print("feedback: invalid Feishu webhook configuration")
		return n
	}
	n.sender = &opsmonitor.FeishuChannel{URL: endpoint, Secret: cfg.FeishuSecret}
	return n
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
			log.Print("feedback: notification delivery failed")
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
	return fmt.Sprintf("RSS Pal 用户反馈 #%d [%s]\n%s\n%s\n%s\n联系：%s\n页面：%s\n管理：/admin/feedback", item.ID, sanitizeText(item.Category, true, 32), source, sanitizeText(item.Title, true, 200), sanitizeText(item.Content, false, 200), sanitizeText(item.Contact, true, 200), sanitizeText(item.PageURL, true, 500))
}
