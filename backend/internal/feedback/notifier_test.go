package feedback

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/model"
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
	n := NewNotifier(config.FeedbackConfig{FeishuEnabled: true, FeishuWebhookURL: "https://open.feishu.cn/test"})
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
		disabled := NewNotifier(cfg)
		disabled.NotifyAsync(item)
		if disabled.sender != nil {
			t.Fatal("unsafe sender")
		}
	}
}
