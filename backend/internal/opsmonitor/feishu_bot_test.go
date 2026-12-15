package opsmonitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

type memoryFeishuTargetStore struct {
	mu      sync.Mutex
	target  FeishuTarget
	loadErr error
	saveErr error
}

func (m *memoryFeishuTargetStore) Load(context.Context) (FeishuTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.loadErr != nil {
		return FeishuTarget{}, m.loadErr
	}
	return m.target, nil
}

func (m *memoryFeishuTargetStore) Save(_ context.Context, target FeishuTarget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return m.saveErr
	}
	m.target = target
	m.target.UpdatedAt = time.Now()
	return nil
}

func (m *memoryFeishuTargetStore) Clear(_ context.Context, updatedBy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.saveErr != nil {
		return m.saveErr
	}
	m.target = FeishuTarget{UpdatedBy: updatedBy, UpdatedAt: time.Now()}
	return nil
}

type recordedFeishuMessage struct {
	ReceiveIDType string
	ReceiveID     string
	MsgType       string
	Content       string
}

func strPtr(s string) *string { return &s }

func makeMessageEvent(msgID, chatID, chatType, senderType, openID, text string) *larkim.P2MessageReceiveV1 {
	content, _ := json.Marshal(map[string]string{"text": text})
	return &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr(senderType),
				SenderId:   &larkim.UserId{OpenId: strPtr(openID)},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr(msgID),
				ChatId:      strPtr(chatID),
				ChatType:    strPtr(chatType),
				MessageType: strPtr("text"),
				Content:     strPtr(string(content)),
			},
		},
	}
}

func TestFeishuAppListJoinedChatsPaginationAndFiltering(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"token-never-log","expire":7200}`)
		case "/open-apis/im/v1/chats":
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer token-never-log" {
				t.Errorf("unexpected chats request: %s %s", r.Method, r.Header.Get("Authorization"))
			}
			switch r.URL.Query().Get("page_token") {
			case "":
				fmt.Fprint(w, `{"code":0,"data":{"has_more":true,"page_token":"p2","items":[
					{"chat_id":"oc_z","name":"运维告警群","chat_status":"normal","chat_mode":"group"},
					{"chat_id":"oc_p2p","name":"私聊","chat_status":"normal","chat_mode":"p2p"},
					{"chat_id":"oc_old","name":"已解散群","chat_status":"dissolved","chat_mode":"group"}
				]}}`)
			case "p2":
				fmt.Fprint(w, `{"code":0,"data":{"has_more":false,"items":[
					{"chat_id":"oc_a","name":"AI处理群","chat_status":"normal","chat_mode":"group"},
					{"chat_id":"oc_unnamed","name":"","chat_status":"normal","chat_mode":"group"}
				]}}`)
			default:
				t.Errorf("unexpected page_token %q", r.URL.Query().Get("page_token"))
				fmt.Fprint(w, `{"code":1}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ch := &FeishuAppChannel{
		AppID:     "cli_test",
		AppSecret: "secret-never-log",
		BaseURL:   srv.URL,
	}
	chats, err := ch.ListJoinedChats(context.Background())
	if err != nil {
		t.Fatalf("ListJoinedChats failed: %v", err)
	}
	if len(chats) != 3 {
		t.Fatalf("expected 3 active group chats, got %+v", chats)
	}
	if chats[0].ChatID != "oc_a" || chats[0].Name != "AI处理群" ||
		chats[1].ChatID != "oc_unnamed" || chats[1].Name != "未命名群聊" ||
		chats[2].ChatID != "oc_z" || chats[2].Name != "运维告警群" {
		t.Fatalf("unexpected chat order/normalization: %+v", chats)
	}
}

func TestFeishuAppDynamicTargetResolutionAndFallback(t *testing.T) {
	var mu sync.Mutex
	var sent []recordedFeishuMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"tok","expire":7200}`)
		case "/open-apis/im/v1/messages":
			var body struct {
				ReceiveID string `json:"receive_id"`
				MsgType   string `json:"msg_type"`
				Content   string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent = append(sent, recordedFeishuMessage{
				ReceiveIDType: r.URL.Query().Get("receive_id_type"),
				ReceiveID:     body.ReceiveID,
				MsgType:       body.MsgType,
				Content:       body.Content,
			})
			mu.Unlock()
			fmt.Fprint(w, `{"code":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store := &memoryFeishuTargetStore{}
	ch := &FeishuAppChannel{
		AppID:         "cli_test",
		AppSecret:     "sec",
		ReceiveID:     "ou_default_admin",
		ReceiveIDType: "open_id",
		BaseURL:       srv.URL,
		TargetStore:   store,
	}

	// 1. No DB override -> falls back to env open_id.
	if err := ch.Send(context.Background(), Notice{Process: "api", Alert: Alert{Code: "disk_free"}, At: time.Now()}); err != nil {
		t.Fatalf("send fallback: %v", err)
	}

	// 2. DB override saved -> sends to group chat_id immediately without restart.
	if err := store.Save(context.Background(), FeishuTarget{ReceiveIDType: "chat_id", ReceiveID: "oc_alert_group", TargetName: "告警群"}); err != nil {
		t.Fatal(err)
	}
	if err := ch.Send(context.Background(), Notice{Process: "worker", Alert: Alert{Code: "memory_usage"}, At: time.Now()}); err != nil {
		t.Fatalf("send override: %v", err)
	}

	// 3. Transient DB outage -> gracefully falls back to env default so DB alerts still deliver.
	store.mu.Lock()
	store.loadErr = errors.New("db connection exhausted")
	store.mu.Unlock()
	if err := ch.Send(context.Background(), Notice{Process: "api", Alert: Alert{Code: "db_pool"}, At: time.Now()}); err != nil {
		t.Fatalf("send during db outage: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(sent) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(sent))
	}
	if sent[0].ReceiveIDType != "open_id" || sent[0].ReceiveID != "ou_default_admin" {
		t.Fatalf("message 0 went to %+v", sent[0])
	}
	if sent[1].ReceiveIDType != "chat_id" || sent[1].ReceiveID != "oc_alert_group" {
		t.Fatalf("message 1 went to %+v", sent[1])
	}
	if sent[2].ReceiveIDType != "open_id" || sent[2].ReceiveID != "ou_default_admin" {
		t.Fatalf("message 2 went to %+v", sent[2])
	}
}

func TestFeishuAlertBotSettingCommandAndCardCallbacks(t *testing.T) {
	var mu sync.Mutex
	var sent []recordedFeishuMessage
	joinedChats := []map[string]string{
		{"chat_id": "oc_group_1", "name": "运维告警群", "chat_status": "normal", "chat_mode": "group"},
		{"chat_id": "oc_group_2", "name": "Bot联动群", "chat_status": "normal", "chat_mode": "group"},
	}
	failChats := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"tok","expire":7200}`)
		case "/open-apis/im/v1/chats":
			mu.Lock()
			shouldFail := failChats
			items := append([]map[string]string(nil), joinedChats...)
			mu.Unlock()
			if shouldFail {
				fmt.Fprint(w, `{"code":99991672}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"has_more": false,
					"items":    items,
				},
			})
		case "/open-apis/im/v1/messages":
			var body struct {
				ReceiveID string `json:"receive_id"`
				MsgType   string `json:"msg_type"`
				Content   string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sent = append(sent, recordedFeishuMessage{
				ReceiveIDType: r.URL.Query().Get("receive_id_type"),
				ReceiveID:     body.ReceiveID,
				MsgType:       body.MsgType,
				Content:       body.Content,
			})
			mu.Unlock()
			fmt.Fprint(w, `{"code":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store := &memoryFeishuTargetStore{}
	ch := &FeishuAppChannel{
		AppID:         "cli_test",
		AppSecret:     "secret-never-log",
		ReceiveID:     "ou_admin",
		ReceiveIDType: "open_id",
		BaseURL:       srv.URL,
		TargetStore:   store,
	}
	bot := &FeishuAlertBot{
		Channel:      ch,
		Store:        store,
		AdminOpenIDs: parseFeishuAdminOpenIDs("ou_admin, ou_admin_2"),
		Now:          func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) },
	}

	// 1. Group /setting and bot-sent /setting and ordinary text are ignored.
	if err := bot.HandleMessageEvent(context.Background(), makeMessageEvent("om_grp", "oc_group_1", "group", "user", "ou_admin", "/setting")); err != nil {
		t.Fatal(err)
	}
	if err := bot.HandleMessageEvent(context.Background(), makeMessageEvent("om_bot", "oc_p2p", "p2p", "bot", "ou_admin", "/setting")); err != nil {
		t.Fatal(err)
	}
	if err := bot.HandleMessageEvent(context.Background(), makeMessageEvent("om_txt", "oc_p2p", "p2p", "user", "ou_admin", "hello")); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 0 {
		t.Fatalf("expected 0 replies for ignored messages, got %d", len(sent))
	}

	// 2. Unauthorized user gets plain refusal text.
	if err := bot.HandleMessageEvent(context.Background(), makeMessageEvent("om_unauth", "oc_p2p_other", "p2p", "user", "ou_stranger", "/setting")); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].MsgType != "text" || !strings.Contains(sent[0].Content, "无权限") {
		t.Fatalf("expected unauthorized refusal text, got %+v", sent)
	}

	// 3. Authorized admin p2p /setting receives interactive Card JSON 2.0, and duplicate message_id is ignored.
	ev := makeMessageEvent("om_setting_1", "oc_p2p_admin", "p2p", "user", "ou_admin", " /SETTING ")
	if err := bot.HandleMessageEvent(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if err := bot.HandleMessageEvent(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[1].MsgType != "interactive" || sent[1].ReceiveID != "oc_p2p_admin" {
		t.Fatalf("expected one interactive card, got %+v", sent)
	}
	var card map[string]any
	if err := json.Unmarshal([]byte(sent[1].Content), &card); err != nil {
		t.Fatalf("invalid card json: %v", err)
	}
	if card["schema"] != "2.0" {
		t.Fatalf("expected card schema 2.0, got %v", card["schema"])
	}

	// 4. Unauthorized card callback is rejected without modifying store.
	unauthResp, err := bot.HandleCardAction(context.Background(), &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_stranger"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": feishuActionSelectTarget}, Option: "chat:oc_group_2"},
		},
	})
	if err != nil || unauthResp == nil || unauthResp.Toast == nil || unauthResp.Toast.Type != "error" || unauthResp.Card != nil {
		t.Fatalf("expected error toast without card update for unauthorized click, got %+v, err=%v", unauthResp, err)
	}
	if stored, _ := store.Load(context.Background()); stored.Configured() {
		t.Fatalf("unauthorized click mutated store: %+v", stored)
	}

	// 5. Forged chat_id not in joined chats is rejected.
	forgedResp, err := bot.HandleCardAction(context.Background(), &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_admin"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": feishuActionSelectTarget}, Option: "chat:oc_not_joined"},
		},
	})
	if err != nil || forgedResp == nil || forgedResp.Toast == nil || forgedResp.Toast.Type != "warning" {
		t.Fatalf("expected warning toast for unjoined chat, got %+v, err=%v", forgedResp, err)
	}
	if stored, _ := store.Load(context.Background()); stored.Configured() {
		t.Fatalf("unjoined chat should not be saved: %+v", stored)
	}

	// 6. Selecting joined group oc_group_2 persists target and updates card.
	selectResp, err := bot.HandleCardAction(context.Background(), &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_admin_2"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": feishuActionSelectTarget}, Option: "chat:oc_group_2"},
		},
	})
	if err != nil || selectResp == nil || selectResp.Toast == nil || selectResp.Toast.Type != "success" || selectResp.Card == nil || selectResp.Card.Type != "raw" {
		t.Fatalf("expected success toast and raw card update, got %+v, err=%v", selectResp, err)
	}
	stored, _ := store.Load(context.Background())
	if stored.ReceiveIDType != "chat_id" || stored.ReceiveID != "oc_group_2" || stored.TargetName != "Bot联动群" || stored.UpdatedBy != "ou_admin_2" {
		t.Fatalf("unexpected persisted target: %+v", stored)
	}

	// 7. Clicking send_test delivers plain text notice to selected group oc_group_2.
	testResp, err := bot.HandleCardAction(context.Background(), &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_admin"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": feishuActionSendTest}},
		},
	})
	if err != nil || testResp == nil || testResp.Toast == nil || testResp.Toast.Type != "success" {
		t.Fatalf("expected test send success, got %+v, err=%v", testResp, err)
	}
	if len(sent) != 3 || sent[2].ReceiveIDType != "chat_id" || sent[2].ReceiveID != "oc_group_2" || sent[2].MsgType != "text" || !strings.Contains(sent[2].Content, "feishu_setting_test") {
		t.Fatalf("unexpected test message delivery: %+v", sent[len(sent)-1])
	}

	// 8. Selecting "default" clears DB override and reverts to env fallback.
	defaultResp, err := bot.HandleCardAction(context.Background(), &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_admin"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": feishuActionSelectTarget}, Option: feishuOptionDefault},
		},
	})
	if err != nil || defaultResp == nil || defaultResp.Toast == nil || defaultResp.Toast.Type != "success" {
		t.Fatalf("expected default switch success, got %+v, err=%v", defaultResp, err)
	}
	if stored, _ := store.Load(context.Background()); stored.Configured() {
		t.Fatalf("expected cleared override, got %+v", stored)
	}

	// 9. When chat list API fails (e.g. missing im:chat:readonly), /setting still replies with an actionable card.
	mu.Lock()
	failChats = true
	mu.Unlock()
	if err := bot.HandleMessageEvent(context.Background(), makeMessageEvent("om_setting_2", "oc_p2p_admin", "p2p", "user", "ou_admin", "/setting")); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 4 || sent[3].MsgType != "interactive" || !strings.Contains(sent[3].Content, "im:chat:readonly") {
		t.Fatalf("expected actionable error card on chat list failure, got %+v", sent[len(sent)-1])
	}
}

func TestFeishuBotCardOmitsEmptySelectAndRedactsSecret(t *testing.T) {
	store := &memoryFeishuTargetStore{}
	ch := &FeishuAppChannel{
		AppID:       "cli_test",
		AppSecret:   "super-secret-value",
		BaseURL:     "https://open.feishu.cn",
		TargetStore: store,
	}
	bot := &FeishuAlertBot{Channel: ch, Store: store}

	card := bot.buildSettingCard(context.Background(), nil, nil, "")
	raw, _ := json.Marshal(card)
	if strings.Contains(string(raw), `"select_static"`) {
		t.Fatalf("card should not emit empty select_static: %s", raw)
	}
	if !strings.Contains(string(raw), "暂未加入任何群聊") {
		t.Fatalf("expected empty-group guidance in card: %s", raw)
	}

	if got := redactFeishuWSLog("super-secret-value", "failed with super-secret-value"); strings.Contains(got, "super-secret-value") || !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("secret not redacted: %q", got)
	}
}

func TestFeishuBotAllowsAnyVisibleUserWhenAdminAllowlistEmpty(t *testing.T) {
	var sent []recordedFeishuMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"tok","expire":7200}`)
		case "/open-apis/im/v1/chats":
			fmt.Fprint(w, `{"code":0,"data":{"has_more":false,"items":[{"chat_id":"oc_team","name":"告警群","chat_status":"normal","chat_mode":"group"}]}}`)
		case "/open-apis/im/v1/messages":
			var body struct {
				ReceiveID string `json:"receive_id"`
				MsgType   string `json:"msg_type"`
				Content   string `json:"content"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sent = append(sent, recordedFeishuMessage{
				ReceiveIDType: r.URL.Query().Get("receive_id_type"),
				ReceiveID:     body.ReceiveID,
				MsgType:       body.MsgType,
				Content:       body.Content,
			})
			fmt.Fprint(w, `{"code":0}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	store := &memoryFeishuTargetStore{}
	ch := &FeishuAppChannel{
		AppID:         "cli_test",
		AppSecret:     "sec",
		ReceiveID:     "ops@example.com",
		ReceiveIDType: "email",
		BaseURL:       srv.URL,
		TargetStore:   store,
	}
	bot := &FeishuAlertBot{
		Channel:      ch,
		Store:        store,
		AdminOpenIDs: parseFeishuAdminOpenIDs(""),
	}

	if err := bot.HandleMessageEvent(context.Background(), makeMessageEvent("om_open_1", "oc_p2p", "p2p", "user", "ou_visible_user", "/setting")); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].MsgType != "interactive" {
		t.Fatalf("expected interactive card without admin allowlist, got %+v", sent)
	}

	resp, err := bot.HandleCardAction(context.Background(), &callback.CardActionTriggerEvent{
		Event: &callback.CardActionTriggerRequest{
			Operator: &callback.Operator{OpenID: "ou_visible_user"},
			Action:   &callback.CallBackAction{Value: map[string]any{"action": feishuActionSelectTarget}, Option: "chat:oc_team"},
		},
	})
	if err != nil || resp == nil || resp.Toast == nil || resp.Toast.Type != "success" {
		t.Fatalf("expected card selection to succeed without allowlist, got %+v, err=%v", resp, err)
	}
	if stored, _ := store.Load(context.Background()); stored.ReceiveID != "oc_team" {
		t.Fatalf("expected oc_team saved, got %+v", stored)
	}
}

func TestReviewReplyRouting(t *testing.T) {
	ch, calls := reviewTestChannel(t)
	dir := t.TempDir()
	b := &FeishuAlertBot{Channel: ch, ReviewInboxDir: dir, ReviewChatID: "group", ReviewOpenID: "owner"}
	ctx := context.Background()
	for _, id := range []string{"text", "post", "direct", "reject", "other", "api", "stranger", "wrong", "top", "empty", "command", "../bad", "mentionSelf", "mentionOther"} {
		e := makeMessageEvent(id, "group", "group", "user", "owner", "@_user_1 change")
		m := e.Event.Message
		m.RootId = strPtr("self")
		m.Mentions = []*larkim.MentionEvent{{Key: strPtr("@_user_1"), MentionedType: strPtr("bot")}}
		switch id {
		case "post":
			m.MessageType = strPtr("post")
			m.Content = strPtr(`{"zh_cn":{"content":[[{"tag":"at","user_id":"@_user_1"},{"tag":"text","text":" change"}]]}}`)
		case "direct", "other", "api", "reject":
			m.Mentions = nil
			m.Content = strPtr(`{"text":"change"}`)
			if id != "reject" {
				m.RootId = strPtr("root")
				m.ParentId = strPtr("self")
			}
			if id == "other" || id == "api" {
				m.ParentId = strPtr(id)
			}
		case "stranger":
			e.Event.Sender.SenderId.OpenId = strPtr("stranger")
		case "wrong":
			m.ChatId = strPtr("other")
		case "top":
			m.RootId = nil
		case "empty":
			m.Content = strPtr(`{"text":" @_user_1 "}`)
		case "command":
			m.Content = strPtr(`{"text":"@_user_1 /mihomo"}`)
		case "mentionOther":
			m.Mentions[0].MentionedType = strPtr("")
			m.Mentions[0].Id = &larkim.UserId{OpenId: strPtr("other")}
			m.ParentId = strPtr("user")
		case "mentionSelf":
			m.Mentions[0].MentionedType = nil
			m.Mentions[0].Id = e.Event.Sender.SenderId
			m.ParentId = strPtr("user")
		}
		if err := b.HandleMessageEvent(ctx, e); (err != nil) != (id == "api") {
			t.Fatalf("%s: %v", id, err)
		}
		if id == "text" || id == "direct" {
			if err := b.HandleMessageEvent(ctx, e); err != nil {
				t.Fatal(err)
			}
			if id == "text" {
				if ok, err := recordGrowthReviewReply(ctx, ch, e, dir, "group", "owner"); !ok || err != nil {
					t.Fatalf("duplicate %v %v", ok, err)
				}
			}
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "replies"))
	if err != nil || len(entries) != 4 || calls.gets.Load() != 7 || calls.reactions.Load() != 4 || calls.cards.Load() != 1 {
		t.Fatalf("files %v err %v gets %d reactions %d cards %d", entries, err, calls.gets.Load(), calls.reactions.Load(), calls.cards.Load())
	}
	for _, id := range []string{"text", "post", "direct", "reject"} {
		data, err := os.ReadFile(filepath.Join(dir, "replies", id+".json"))
		var rec growthReviewReplyRecord
		if err != nil || json.Unmarshal(data, &rec) != nil || rec.MessageID != id || rec.Text != "change" || rec.ParentID != "self" || rec.MentionedBot != (id == "text" || id == "post") || rec.SenderOpenID != "owner" || rec.ChatID != "group" {
			t.Errorf("%s: %s %v", id, data, err)
		}
	}
}

func TestReviewRetryAndReplay(t *testing.T) {
	for _, parent := range []string{"retry", "replay"} {
		t.Run(parent, func(t *testing.T) {
			ch, calls := reviewTestChannel(t)
			dir := t.TempDir()
			replies := filepath.Join(dir, "replies")
			t.Setenv("REVIEW_INBOX_DIR", " "+dir+" ")
			t.Setenv("REVIEW_CHAT_ID", " group\n")
			t.Setenv("REVIEW_OPEN_ID", " owner ")
			bot := &FeishuAlertBot{Channel: ch}
			e := makeMessageEvent("reply", "group", "group", "user", "owner", "change")
			e.Event.Message.RootId = strPtr(parent)
			ctx := context.Background()
			wantGets := int32(2)
			if parent == "replay" {
				if err := bot.HandleMessageEvent(ctx, e); err == nil || calls.gets.Load() != 2 || calls.reactions.Load() != 0 {
					t.Fatalf("expected two failed attempts, got %v", err)
				}
				if _, err := os.Stat(replies); !os.IsNotExist(err) {
					t.Fatalf("unexpected inbox: %v", err)
				}
				if err := os.Mkdir(replies, 0700); err != nil {
					t.Fatal(err)
				}
				wantGets++
			}
			if err := bot.HandleMessageEvent(ctx, e); err != nil {
				t.Fatal(err)
			}
			if calls.gets.Load() != wantGets || calls.reactions.Load() != 1 {
				t.Fatalf("gets=%d reactions=%d", calls.gets.Load(), calls.reactions.Load())
			}
			for path, mode := range map[string]os.FileMode{replies: 0755, filepath.Join(replies, "reply.json"): 0644} {
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != mode {
					t.Errorf("%s mode=%o", path, info.Mode().Perm())
				}
			}
		})
	}
}
