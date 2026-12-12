package opsmonitor

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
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
