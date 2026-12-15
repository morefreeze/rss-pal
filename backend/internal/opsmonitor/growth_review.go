package opsmonitor

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

var reviewVersion = regexp.MustCompile("^[a-f0-9]{64}$")

// Persist only the first decision for a particular card revision. The dashboard
// verifies message ID and current queue version before applying the decision.
func recordGrowthReview(e *callback.CardActionTriggerRequest, dir, chat, reviewer string) *callback.CardActionTriggerResponse {
	started := time.Now()
	defer func() { log.Printf("growth review callback handled in %s", time.Since(started)) }()
	toast := func(kind, text string) *callback.CardActionTriggerResponse {
		return &callback.CardActionTriggerResponse{Toast: &callback.Toast{Type: kind, Content: text}}
	}
	if chat == "" || reviewer == "" || e.Operator.OpenID != reviewer || e.Context == nil || e.Context.OpenChatID != chat || e.Context.OpenMessageID == "" {
		return toast("error", "无权审核此稿件")
	}
	version := stringValue(e.Action.Value["version"])
	decision := stringValue(e.Action.Value["decision"])
	if !reviewVersion.MatchString(version) || (decision != "approved" && decision != "rejected") {
		return toast("error", "审核参数无效")
	}
	failure := toast("error", "审核未保存，请稍后重试")
	f, err := os.CreateTemp(dir, ".decision-*")
	if err != nil {
		return failure
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(map[string]string{"message": e.Context.OpenMessageID, "decision": decision})
	if err == nil {
		err = f.Chmod(0644)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return failure
	}
	if err = os.Link(f.Name(), filepath.Join(dir, version+".json")); os.IsExist(err) {
		return toast("info", "此版本已提交，请查看卡片状态")
	} else if err != nil {
		return failure
	}
	label, color := "通过", "green"
	if decision == "rejected" {
		label, color = "驳回", "red"
	}
	// Acknowledge on the existing card immediately. The dashboard will restore
	// the full post and close the review only after its version check.
	resp := toast("success", "已收到"+label+"操作")
	title := stringValue(e.Action.Value["title"])
	if title == "" {
		title = "稿件审核"
	}
	resp.Card = &callback.Card{Type: "raw", Data: map[string]any{
		"config":   map[string]bool{"wide_screen_mode": true, "update_multi": true, "enable_forward": false},
		"header":   map[string]any{"template": color, "title": map[string]string{"tag": "plain_text", "content": label + " · 正在同步  " + title}},
		"elements": []any{map[string]any{"tag": "div", "text": map[string]string{"tag": "plain_text", "content": "已收到" + label + "操作，正在核对稿件版本。"}}},
	}}
	return resp
}

const growthReviewReplyEmoji = "OnIt"

var reviewMessageID = regexp.MustCompile("^[A-Za-z0-9_.-]{1,128}$")

type growthReviewReplyRecord struct {
	MessageID    string `json:"message_id"`
	RootID       string `json:"root_id"`
	ParentID     string `json:"parent_id"`
	ThreadID     string `json:"thread_id,omitempty"`
	ChatID       string `json:"chat_id"`
	SenderOpenID string `json:"sender_open_id"`
	Text         string `json:"text"`
	MentionedBot bool   `json:"mentioned_bot"`
	CreateTime   string `json:"create_time,omitempty"`
}

type reviewPost struct {
	Title   string `json:"title"`
	Content [][]struct {
		Tag      string `json:"tag"`
		Text     string `json:"text"`
		UserID   string `json:"user_id"`
		UserName string `json:"user_name"`
	} `json:"content"`
}

func extractGrowthReviewReplyText(msgType, rawContent string, mentions []*larkim.MentionEvent) (text string, mentionedBot bool) {
	keys := map[string]bool{}
	for _, m := range mentions {
		if m == nil {
			continue
		}
		kind, key := derefString(m.MentionedType), derefString(m.Key)
		if strings.EqualFold(kind, "bot") {
			mentionedBot = true
			if key != "" {
				keys[key] = true
			}
			if m.Id != nil && derefString(m.Id.OpenId) != "" {
				keys[derefString(m.Id.OpenId)] = true
			}
		}
	}
	switch msgType {
	case "text":
		var body struct{ Text string }
		if json.Unmarshal([]byte(rawContent), &body) != nil {
			return "", false
		}
		text = body.Text
	case "post":
		var body reviewPost
		var locales map[string]json.RawMessage
		if json.Unmarshal([]byte(rawContent), &locales) != nil {
			return "", false
		}
		for _, locale := range []string{"zh_cn", "en_us"} {
			if data := locales[locale]; len(data) > 0 {
				rawContent = string(data)
				break
			}
		}
		if json.Unmarshal([]byte(rawContent), &body) != nil {
			return "", false
		}
		lines := []string{strings.TrimSpace(body.Title)}
		for _, row := range body.Content {
			var line strings.Builder
			for _, node := range row {
				switch node.Tag {
				case "text", "a":
					line.WriteString(node.Text)
				case "at":
					if keys[node.UserID] {
						continue
					}
					if node.Text != "" {
						line.WriteString(node.Text)
					} else if node.UserName != "" {
						line.WriteString("@" + node.UserName)
					}
				}
			}
			lines = append(lines, strings.TrimSpace(line.String()))
		}
		text = strings.Join(lines, "\n")
	default:
		return "", false
	}
	// Match longer placeholders first so @_user_1 cannot consume @_user_10.
	var placeholders []string
	for _, m := range mentions {
		if m != nil && derefString(m.Key) != "" {
			placeholders = append(placeholders, derefString(m.Key))
		}
	}
	if mentionedBot && len(placeholders) > 0 {
		sort.Slice(placeholders, func(i, j int) bool { return len(placeholders[i]) > len(placeholders[j]) })
		var pairs []string
		for _, key := range placeholders {
			replacement := key
			if keys[key] {
				replacement = ""
			}
			pairs = append(pairs, key, replacement)
		}
		text = strings.NewReplacer(pairs...).Replace(text)
	}
	return strings.TrimSpace(text), mentionedBot
}

func recordGrowthReviewReply(ctx context.Context, ch *FeishuAppChannel, event *larkim.P2MessageReceiveV1, dir, chat, reviewer string) (bool, error) {
	if chat == "" || reviewer == "" || event == nil || event.Event == nil {
		return false, nil
	}
	msg, sender := event.Event.Message, event.Event.Sender
	if msg == nil || sender == nil || derefString(sender.SenderType) != "user" || sender.SenderId == nil || derefString(sender.SenderId.OpenId) != reviewer || derefString(msg.ChatType) != "group" || derefString(msg.ChatId) != chat {
		return false, nil
	}
	root, id := derefString(msg.RootId), derefString(msg.MessageId)
	if root == "" || !reviewMessageID.MatchString(id) {
		return false, nil
	}
	text, mentioned := extractGrowthReviewReplyText(derefString(msg.MessageType), derefString(msg.Content), msg.Mentions)
	if text == "" {
		return false, nil
	}
	parent := derefString(msg.ParentId)
	if parent == "" {
		parent = root
	}
	if !mentioned {
		if ch == nil {
			return false, nil
		}
		self, err := ch.IsMessageFromSelf(ctx, parent)
		if err != nil && ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(250 * time.Millisecond):
				self, err = ch.IsMessageFromSelf(ctx, parent)
			}
		}
		if err != nil {
			log.Printf("growth review parent lookup failed: %v", err)
			return false, err
		}
		if !self {
			return false, nil
		}
	}
	record := growthReviewReplyRecord{MessageID: id, RootID: root, ParentID: parent, ThreadID: derefString(msg.ThreadId), ChatID: chat, SenderOpenID: reviewer, Text: text, MentionedBot: mentioned, CreateTime: derefString(msg.CreateTime)}
	replies := filepath.Join(dir, "replies")
	if err := os.MkdirAll(replies, 0755); err != nil {
		return false, err
	}
	// The host bridge runs as a different user. Repair older root-only directories too.
	if err := os.Chmod(replies, 0755); err != nil {
		log.Printf("growth review replies chmod failed: %v", err)
	}
	f, err := os.CreateTemp(replies, ".reply-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(record)
	if err == nil {
		err = f.Chmod(0644)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return false, err
	}
	if closeErr != nil {
		return false, closeErr
	}
	if err = os.Link(f.Name(), filepath.Join(replies, id+".json")); os.IsExist(err) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	if ch != nil {
		if err := ch.AddMessageReaction(ctx, id, growthReviewReplyEmoji); err != nil {
			log.Printf("growth review reaction failed for %s: %v", id, err)
		}
	}
	return true, nil
}
