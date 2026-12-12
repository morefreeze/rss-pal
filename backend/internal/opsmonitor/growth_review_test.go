package opsmonitor

import (
	"encoding/json"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGrowthReview(t *testing.T) {
	dir := t.TempDir()
	v := strings.Repeat("a", 64)
	e := &callback.CardActionTriggerRequest{Operator: &callback.Operator{OpenID: "owner"}, Context: &callback.Context{OpenChatID: "group", OpenMessageID: "msg"}, Action: &callback.CallBackAction{Value: map[string]any{"version": v, "decision": "approved", "action": "growth_review"}}}
	for _, pair := range [][2]string{{"group", "other"}, {"other", "owner"}, {"", ""}} {
		if recordGrowthReview(e, dir, pair[0], pair[1]).Toast.Type != "error" {
			t.Fatal("unauthorized")
		}
	}
	call := func() string { return recordGrowthReview(e, dir, "group", "owner").Toast.Type }
	e.Action.Value["version"] = "../bad"
	if call() != "error" {
		t.Fatal("path")
	}
	e.Action.Value["version"] = v
	if call() != "success" {
		t.Fatal("approval")
	}
	e.Action.Value["decision"] = "rejected"
	if call() != "info" {
		t.Fatal("duplicate")
	}
	b, err := os.ReadFile(filepath.Join(dir, v+".json"))
	if err != nil || !strings.Contains(string(b), "approved") || !strings.Contains(string(b), "msg") {
		t.Fatal(err, string(b))
	}
}

func TestReviewImmediateCard(t *testing.T) {
	for decision, color := range map[string]string{"approved": "green", "rejected": "red"} {
		e := &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "owner"},
			Context:  &callback.Context{OpenChatID: "group", OpenMessageID: "msg"},
			Action:   &callback.CallBackAction{Value: map[string]any{"version": strings.Repeat("b", 64), "decision": decision, "action": "growth_review", "title": "test title"}},
		}
		dir := t.TempDir()
		response := recordGrowthReview(e, dir, "group", "owner")
		raw, err := json.Marshal(response)
		if err != nil || response.Card == nil || response.Card.Type != "raw" || response.Toast.Type != "success" || !strings.Contains(string(raw), color) || !strings.Contains(string(raw), "test title") || strings.Contains(string(raw), "button") {
			t.Fatalf("unexpected response %s", raw)
		}
		if recordGrowthReview(e, dir, "group", "owner").Card != nil {
			t.Fatal("duplicate replaced final card")
		}
	}
}
