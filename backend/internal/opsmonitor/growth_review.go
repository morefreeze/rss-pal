package opsmonitor

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

var reviewVersion = regexp.MustCompile("^[a-f0-9]{64}$")

// Persist only the first decision for a particular card revision. The dashboard
// verifies message ID and current queue version before applying the decision.
func recordGrowthReview(e *callback.CardActionTriggerRequest, dir, chat, reviewer string) *callback.CardActionTriggerResponse {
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
	return toast("info", "已提交，审核结果以卡片同步状态为准")
}
