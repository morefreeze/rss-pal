package opsmonitor

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

const (
	feishuActionSelectTarget = "select_target"
	feishuActionRefresh      = "refresh"
	feishuActionSendTest     = "send_test"
	feishuOptionDefault      = "default"
	feishuOptionChatPrefix   = "chat:"
	feishuMaxDropdownChats   = 95
	feishuDedupTTL           = 10 * time.Minute
	feishuDedupMaxEntries    = 512
)

// FeishuAlertBot handles /setting and /mihomo commands and interactive card
// callbacks over Feishu's WebSocket long connection.
type FeishuAlertBot struct {
	Channel                                    *FeishuAppChannel
	Store                                      FeishuTargetStore
	ReviewInboxDir, ReviewChatID, ReviewOpenID string
	AdminOpenIDs                               map[string]struct{}
	MihomoGuardStateFile                       string
	Now                                        func() time.Time

	dedupMu sync.Mutex
	seen    map[string]time.Time
}

func parseFeishuAdminOpenIDs(rawAdmins string) map[string]struct{} {
	admins := map[string]struct{}{}
	for _, part := range strings.Split(rawAdmins, ",") {
		if id := strings.TrimSpace(part); id != "" {
			admins[id] = struct{}{}
		}
	}
	return admins
}

func (b *FeishuAlertBot) now() time.Time {
	if b != nil && b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *FeishuAlertBot) isAdmin(openID string) bool {
	if len(b.AdminOpenIDs) == 0 {
		// Rely on the Feishu app's own visibility scope unless an explicit
		// OPS_ALERT_FEISHU_ADMIN_OPEN_IDS allowlist is configured.
		return true
	}
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return false
	}
	_, ok := b.AdminOpenIDs[openID]
	return ok
}

func (b *FeishuAlertBot) markSeen(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" {
		return false
	}
	now := b.now()
	b.dedupMu.Lock()
	defer b.dedupMu.Unlock()
	if b.seen == nil {
		b.seen = map[string]time.Time{}
	}
	if exp, ok := b.seen[key]; ok && now.Before(exp) {
		return true
	}
	for k, exp := range b.seen {
		if !now.Before(exp) {
			delete(b.seen, k)
		}
	}
	if len(b.seen) >= feishuDedupMaxEntries {
		b.seen = map[string]time.Time{}
	}
	b.seen[key] = now.Add(feishuDedupTTL)
	return false
}

func isFeishuSettingCommand(rawContent string) bool {
	var body struct {
		Text string `json:"text"`
	}
	if json.Unmarshal([]byte(rawContent), &body) != nil {
		return false
	}
	cmd := strings.ToLower(strings.TrimSpace(body.Text))
	return cmd == "/setting" || cmd == "/settings"
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func stringValue(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// HandleMessageEvent processes im.message.receive_v1 events:
// - p2p /setting opens the interactive alert routing card.
// - p2p or group /mihomo (including @bot /mihomo) returns the live Mihomo quota status card.
func (b *FeishuAlertBot) HandleMessageEvent(ctx context.Context, event *larkim.P2MessageReceiveV1) error {
	if b == nil || b.Channel == nil || event == nil || event.Event == nil || event.Event.Message == nil || event.Event.Sender == nil {
		return nil
	}
	msg := event.Event.Message
	sender := event.Event.Sender
	if derefString(sender.SenderType) != "user" {
		return nil
	}
	chatType := derefString(msg.ChatType)
	content := derefString(msg.Content)

	kind := derefString(msg.MessageType)
	settingCommand := kind == "text" && isFeishuSettingCommand(content)
	isSetting := chatType == "p2p" && settingCommand
	isMihomo := kind == "text" && (chatType == "p2p" || chatType == "group") && isFeishuMihomoCommand(content)
	reviewReply := !settingCommand && !isMihomo && chatType == "group" && (kind == "text" || kind == "post") && derefString(msg.RootId) != ""
	if !isSetting && !isMihomo && !reviewReply {
		return nil
	}
	dedupKey := derefString(msg.MessageId)
	if dedupKey == "" && event.EventV2Base != nil && event.EventV2Base.Header != nil {
		dedupKey = strings.TrimSpace(event.EventV2Base.Header.EventID)
	}
	if reviewReply {
		now := b.now()
		b.dedupMu.Lock()
		seen := now.Before(b.seen[dedupKey])
		b.dedupMu.Unlock()
		if seen {
			return nil
		}
		saved, err := recordGrowthReviewReply(ctx, b.Channel, event, b.reviewInboxDir(), b.reviewChatID(), b.reviewOpenID())
		if saved && err == nil {
			b.markSeen(dedupKey)
		}
		return err
	}
	if b.markSeen(dedupKey) {
		return nil
	}
	chatID := derefString(msg.ChatId)
	if chatID == "" {
		return nil
	}
	var openID string
	if sender.SenderId != nil {
		openID = derefString(sender.SenderId.OpenId)
	}
	if !b.isAdmin(openID) {
		if isMihomo {
			return b.Channel.SendText(ctx, "chat_id", chatID, "无权限查询 Mihomo 限流状态。")
		}
		return b.Channel.SendText(ctx, "chat_id", chatID, "无权限修改告警发送设置。")
	}
	if isMihomo {
		card := BuildMihomoStatusCard(b.mihomoStatePath(), b.now())
		return b.Channel.SendCard(ctx, "chat_id", chatID, card)
	}
	card, _ := b.renderSettingCard(ctx, "")
	return b.Channel.SendCard(ctx, "chat_id", chatID, card)
}

func (b *FeishuAlertBot) mihomoStatePath() string {
	if b != nil && strings.TrimSpace(b.MihomoGuardStateFile) != "" {
		return strings.TrimSpace(b.MihomoGuardStateFile)
	}
	return defaultMihomoGuardStateFile
}

// HandleCardAction processes card.action.trigger callbacks from the /setting card.
func (b *FeishuAlertBot) HandleCardAction(ctx context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
	if b == nil || b.Channel == nil || event == nil || event.Event == nil || event.Event.Action == nil || event.Event.Operator == nil {
		return nil, nil
	}
	if stringValue(event.Event.Action.Value["action"]) == "growth_review" {
		return recordGrowthReview(event.Event, b.reviewInboxDir(), b.reviewChatID(), b.reviewOpenID()), nil
	}
	openID := strings.TrimSpace(event.Event.Operator.OpenID)
	if !b.isAdmin(openID) {
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "error", Content: "无权限修改告警发送设置"},
		}, nil
	}

	actionCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	action := stringValue(event.Event.Action.Value["action"])
	switch action {
	case feishuActionSelectTarget:
		return b.handleSelectTarget(actionCtx, openID, strings.TrimSpace(event.Event.Action.Option)), nil
	case feishuActionRefresh:
		card, chatsErr := b.renderSettingCard(actionCtx, "")
		if chatsErr != nil {
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "error", Content: "刷新群列表失败，请检查机器人权限"},
				Card:  &callback.Card{Type: "raw", Data: card},
			}, nil
		}
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "info", Content: "已刷新机器人群列表"},
			Card:  &callback.Card{Type: "raw", Data: card},
		}, nil
	case feishuActionSendTest:
		return b.handleSendTest(actionCtx), nil
	case feishuActionMihomoRefresh:
		card := BuildMihomoStatusCard(b.mihomoStatePath(), b.now())
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "info", Content: "已刷新 Mihomo 限流状态"},
			Card:  &callback.Card{Type: "raw", Data: card},
		}, nil
	default:
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "warning", Content: "不支持的操作"},
		}, nil
	}
}

func (b *FeishuAlertBot) handleSelectTarget(ctx context.Context, openID, option string) *callback.CardActionTriggerResponse {
	if option == feishuOptionDefault {
		if !b.Channel.FallbackTarget().Configured() {
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "error", Content: "未配置默认目标，请选择具体群聊"},
			}
		}
		if b.Store == nil {
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "error", Content: "配置存储不可用"},
			}
		}
		if err := b.Store.Clear(ctx, openID); err != nil {
			return &callback.CardActionTriggerResponse{
				Toast: &callback.Toast{Type: "error", Content: "保存默认目标失败，请稍后重试"},
			}
		}
		card, _ := b.renderSettingCard(ctx, "已切换为默认目标（.env 配置）")
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "success", Content: "已切回默认发送目标"},
			Card:  &callback.Card{Type: "raw", Data: card},
		}
	}
	if !strings.HasPrefix(option, feishuOptionChatPrefix) {
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "error", Content: "无效的发送目标选项"},
		}
	}
	chatID := strings.TrimSpace(strings.TrimPrefix(option, feishuOptionChatPrefix))
	if chatID == "" {
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "error", Content: "无效的群聊 ID"},
		}
	}
	if b.Store == nil {
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "error", Content: "配置存储不可用"},
		}
	}
	chats, err := b.Channel.ListJoinedChats(ctx)
	if err != nil {
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "error", Content: "校验群列表失败，请稍后重试"},
		}
	}
	var matched *FeishuChat
	for i := range chats {
		if chats[i].ChatID == chatID {
			matched = &chats[i]
			break
		}
	}
	if matched == nil {
		card := b.buildSettingCard(ctx, chats, nil, "机器人当前不在所选群聊中，列表已刷新。")
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "warning", Content: "机器人当前不在该群聊中，已刷新列表"},
			Card:  &callback.Card{Type: "raw", Data: card},
		}
	}
	if err := b.Store.Save(ctx, FeishuTarget{
		ReceiveIDType: "chat_id",
		ReceiveID:     matched.ChatID,
		TargetName:    matched.Name,
		UpdatedBy:     openID,
	}); err != nil {
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "error", Content: "保存群聊目标失败，请稍后重试"},
		}
	}
	note := fmt.Sprintf("已更新为群聊「%s」，api 与 worker 下次告警将自动生效。", matched.Name)
	card := b.buildSettingCard(ctx, chats, nil, note)
	return &callback.CardActionTriggerResponse{
		Toast: &callback.Toast{Type: "success", Content: fmt.Sprintf("告警将发送至群聊「%s」", matched.Name)},
		Card:  &callback.Card{Type: "raw", Data: card},
	}
}

func (b *FeishuAlertBot) handleSendTest(ctx context.Context) *callback.CardActionTriggerResponse {
	target, isOverride, err := b.Channel.ResolveTarget(ctx)
	if err != nil {
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "error", Content: "当前未配置有效发送目标，请先选择群聊"},
		}
	}
	notice := Notice{
		Process: "api",
		Alert: Alert{
			Code:      "feishu_setting_test",
			Severity:  "info",
			Message:   "告警路由测试消息（由 /setting 卡片触发）",
			Value:     1,
			Threshold: 1,
		},
		At: b.now(),
	}
	if err := b.Channel.SendText(ctx, target.ReceiveIDType, target.ReceiveID, notice.text()); err != nil {
		card, _ := b.renderSettingCard(ctx, "测试消息发送失败，请确认机器人在目标会话中具有发言权限。")
		return &callback.CardActionTriggerResponse{
			Toast: &callback.Toast{Type: "error", Content: "测试消息发送失败"},
			Card:  &callback.Card{Type: "raw", Data: card},
		}
	}
	label := describeFeishuTarget(target, isOverride)
	note := fmt.Sprintf("测试消息已发送至 %s（%s）。", label, b.now().UTC().Format("15:04:05 UTC"))
	card, _ := b.renderSettingCard(ctx, note)
	return &callback.CardActionTriggerResponse{
		Toast: &callback.Toast{Type: "success", Content: "测试消息已发送"},
		Card:  &callback.Card{Type: "raw", Data: card},
	}
}

func (b *FeishuAlertBot) renderSettingCard(ctx context.Context, statusNote string) (map[string]any, error) {
	chats, chatsErr := b.Channel.ListJoinedChats(ctx)
	return b.buildSettingCard(ctx, chats, chatsErr, statusNote), chatsErr
}

func (b *FeishuAlertBot) buildSettingCard(ctx context.Context, chats []FeishuChat, chatsErr error, statusNote string) map[string]any {
	target, isOverride, resolveErr := b.Channel.ResolveTarget(ctx)
	fallback := b.Channel.FallbackTarget()

	chatByID := make(map[string]FeishuChat, len(chats))
	nameCounts := make(map[string]int, len(chats))
	for _, chat := range chats {
		chatByID[chat.ChatID] = chat
		nameCounts[chat.Name]++
	}

	var currentLine string
	switch {
	case resolveErr != nil:
		currentLine = "**当前发送目标：** 未配置（请先从下方选择群聊）"
	case isOverride && target.ReceiveIDType == "chat_id":
		name := target.TargetName
		if live, ok := chatByID[target.ReceiveID]; ok && live.Name != "" {
			name = live.Name
		}
		if name == "" {
			name = "未命名群聊"
		}
		currentLine = fmt.Sprintf("**当前发送目标：** 群聊「%s」（`%s`）", name, target.ReceiveID)
		if chatsErr == nil {
			if _, ok := chatByID[target.ReceiveID]; !ok {
				currentLine += "\n⚠️ 提示：机器人当前不在该群聊中，请重新选择目标群。"
			}
		}
	case isOverride:
		currentLine = fmt.Sprintf("**当前发送目标：** %s（`%s`）", target.ReceiveIDType, target.ReceiveID)
	default:
		currentLine = fmt.Sprintf("**当前发送目标：** 默认配置（`%s`: `%s`）", target.ReceiveIDType, target.ReceiveID)
	}

	summaryLines := []string{
		currentLine,
		"**生效范围：** `api` 与 `worker` 进程实时读取，修改后无需重启。",
	}
	if chatsErr != nil {
		summaryLines = append(summaryLines, "⚠️ 获取机器人已加入群列表失败，请确认飞书后台已开通 `im:chat:readonly` 权限并发布应用版本。")
	} else {
		summaryLines = append(summaryLines, fmt.Sprintf("**已加入群聊数：** %d 个", len(chats)))
	}
	if statusNote != "" {
		summaryLines = append(summaryLines, "**最近状态：** "+statusNote)
	}

	elements := []any{
		map[string]any{
			"tag":     "markdown",
			"content": strings.Join(summaryLines, "\n"),
		},
	}

	limit := len(chats)
	truncated := false
	if limit > feishuMaxDropdownChats {
		limit = feishuMaxDropdownChats
		truncated = true
	}

	options := make([]map[string]any, 0, limit+1)
	optionSet := map[string]struct{}{}
	for i := 0; i < limit; i++ {
		chat := chats[i]
		label := "群聊：" + chat.Name
		if nameCounts[chat.Name] > 1 {
			label = fmt.Sprintf("群聊：%s (%s)", chat.Name, shortFeishuID(chat.ChatID))
		}
		val := feishuOptionChatPrefix + chat.ChatID
		options = append(options, map[string]any{
			"text": map[string]any{
				"tag":     "plain_text",
				"content": label,
			},
			"value": val,
		})
		optionSet[val] = struct{}{}
	}
	if fallback.Configured() {
		options = append(options, map[string]any{
			"text": map[string]any{
				"tag":     "plain_text",
				"content": "默认目标（.env 配置）",
			},
			"value": feishuOptionDefault,
		})
		optionSet[feishuOptionDefault] = struct{}{}
	}

	if len(options) > 0 {
		selectEl := map[string]any{
			"tag":  "select_static",
			"name": "alert_target_select",
			"placeholder": map[string]any{
				"tag":     "plain_text",
				"content": "选择告警发送目标群聊",
			},
			"options": options,
			"behaviors": []map[string]any{
				{
					"type": "callback",
					"value": map[string]any{
						"action": feishuActionSelectTarget,
					},
				},
			},
		}
		initialOption := ""
		if resolveErr == nil {
			if isOverride && target.ReceiveIDType == "chat_id" {
				initialOption = feishuOptionChatPrefix + target.ReceiveID
			} else if !isOverride {
				initialOption = feishuOptionDefault
			}
		}
		if _, ok := optionSet[initialOption]; ok {
			selectEl["initial_option"] = initialOption
		}
		elements = append(elements, selectEl)
		if truncated {
			elements = append(elements, map[string]any{
				"tag":     "markdown",
				"content": fmt.Sprintf("注：下拉列表最多展示前 %d 个群聊。", feishuMaxDropdownChats),
			})
		}
	} else if chatsErr == nil {
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": "机器人暂未加入任何群聊，请先将 `rss-pal-warning` 拉入目标群后点击「刷新群列表」。",
		})
	}

	elements = append(elements, map[string]any{
		"tag":       "column_set",
		"flex_mode": "none",
		"columns": []map[string]any{
			{
				"tag":            "column",
				"width":          "auto",
				"vertical_align": "top",
				"elements": []map[string]any{
					{
						"tag":  "button",
						"type": "default",
						"text": map[string]any{
							"tag":     "plain_text",
							"content": "刷新群列表",
						},
						"behaviors": []map[string]any{
							{
								"type": "callback",
								"value": map[string]any{
									"action": feishuActionRefresh,
								},
							},
						},
					},
				},
			},
			{
				"tag":            "column",
				"width":          "auto",
				"vertical_align": "top",
				"elements": []map[string]any{
					{
						"tag":  "button",
						"type": "primary",
						"text": map[string]any{
							"tag":     "plain_text",
							"content": "发送测试消息",
						},
						"behaviors": []map[string]any{
							{
								"type": "callback",
								"value": map[string]any{
									"action": feishuActionSendTest,
								},
							},
						},
					},
				},
			},
		},
	})

	return map[string]any{
		"schema": "2.0",
		"config": map[string]any{
			"wide_screen_mode": true,
			"update_multi":     true,
		},
		"header": map[string]any{
			"title": map[string]any{
				"tag":     "plain_text",
				"content": "RSS Pal 告警发送设置",
			},
			"template": "blue",
		},
		"body": map[string]any{
			"direction": "vertical",
			"elements":  elements,
		},
	}
}

func describeFeishuTarget(t FeishuTarget, isOverride bool) string {
	if isOverride && t.ReceiveIDType == "chat_id" {
		if t.TargetName != "" {
			return fmt.Sprintf("群聊「%s」", t.TargetName)
		}
		return fmt.Sprintf("群聊（`%s`）", t.ReceiveID)
	}
	if !isOverride {
		return "默认目标"
	}
	return fmt.Sprintf("%s（`%s`）", t.ReceiveIDType, t.ReceiveID)
}

func shortFeishuID(id string) string {
	if len(id) <= 10 {
		return id
	}
	return id[len(id)-6:]
}

type feishuWSLogger struct {
	secret string
}

func (feishuWSLogger) Debug(context.Context, ...interface{}) {}
func (feishuWSLogger) Info(context.Context, ...interface{})  {}
func (l feishuWSLogger) Warn(_ context.Context, args ...interface{}) {
	log.Printf("feishu alert bot ws warn: %s", redactFeishuWSLog(l.secret, args...))
}
func (l feishuWSLogger) Error(_ context.Context, args ...interface{}) {
	log.Printf("feishu alert bot ws error: %s", redactFeishuWSLog(l.secret, args...))
}

func redactFeishuWSLog(secret string, args ...interface{}) string {
	msg := strings.TrimSpace(fmt.Sprint(args...))
	if secret != "" {
		msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
	}
	if len(msg) > 240 {
		msg = msg[:240] + "..."
	}
	return msg
}

func feishuBotEnabledEnv() bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("OPS_ALERT_FEISHU_BOT_ENABLED")))
	return raw != "false" && raw != "0" && raw != "no"
}

// StartFeishuAlertBot starts the Feishu WebSocket long-connection listener in
// the API process so administrators can configure the alert destination via
// /setting interactive cards. Startup errors never prevent the API from running.
func StartFeishuAlertBot(db *sql.DB) func() {
	if !feishuBotEnabledEnv() {
		return func() {}
	}
	appID := strings.TrimSpace(os.Getenv("OPS_ALERT_FEISHU_APP_ID"))
	appSecret := strings.TrimSpace(os.Getenv("OPS_ALERT_FEISHU_APP_SECRET"))
	if appID == "" || appSecret == "" {
		return func() {}
	}
	baseURL := strings.TrimRight(envDefault("OPS_ALERT_FEISHU_BASE_URL", "https://open.feishu.cn"), "/")
	if !validFeishuBaseURL(baseURL) {
		log.Print("feishu alert bot disabled: invalid OPS_ALERT_FEISHU_BASE_URL")
		return func() {}
	}
	defaultReceiveID := strings.TrimSpace(os.Getenv("OPS_ALERT_FEISHU_RECEIVE_ID"))
	defaultReceiveIDType := envDefault("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "open_id")

	store := NewSQLFeishuTargetStore(db)
	channel := &FeishuAppChannel{
		AppID:         appID,
		AppSecret:     appSecret,
		ReceiveID:     defaultReceiveID,
		ReceiveIDType: defaultReceiveIDType,
		BaseURL:       baseURL,
		TargetStore:   store,
	}
	bot := &FeishuAlertBot{
		Channel:              channel,
		Store:                store,
		AdminOpenIDs:         parseFeishuAdminOpenIDs(os.Getenv("OPS_ALERT_FEISHU_ADMIN_OPEN_IDS")),
		MihomoGuardStateFile: envDefault("MIHOMO_GUARD_STATE_FILE", defaultMihomoGuardStateFile),
	}

	ctx, cancel := context.WithCancel(context.Background())
	var handlersWG sync.WaitGroup
	var clientMu sync.Mutex
	var activeClient *larkws.Client
	done := make(chan struct{})

	eventDispatcher := dispatcher.NewEventDispatcher("", "").
		OnP2MessageReceiveV1(func(_ context.Context, event *larkim.P2MessageReceiveV1) error {
			handlersWG.Add(1)
			go func() {
				defer handlersWG.Done()
				msgCtx, stop := context.WithTimeout(ctx, 10*time.Second)
				defer stop()
				if err := bot.HandleMessageEvent(msgCtx, event); err != nil {
					log.Printf("feishu alert bot message handling failed: %v", err)
				}
			}()
			return nil
		}).
		OnP2MessageReadV1(func(context.Context, *larkim.P2MessageReadV1) error {
			return nil
		}).
		OnP2CardActionTrigger(func(cbCtx context.Context, event *callback.CardActionTriggerEvent) (*callback.CardActionTriggerResponse, error) {
			return bot.HandleCardAction(cbCtx, event)
		})

	go func() {
		defer close(done)
		backoff := 5 * time.Second
		for {
			if ctx.Err() != nil {
				return
			}
			cli := larkws.NewClient(
				appID,
				appSecret,
				larkws.WithDomain(baseURL),
				larkws.WithEventHandler(eventDispatcher),
				larkws.WithAutoReconnect(true),
				larkws.WithLogLevel(larkcore.LogLevelWarn),
				larkws.WithLogger(feishuWSLogger{secret: appSecret}),
				larkws.WithOnReady(func() {
					log.Print("feishu alert bot long connection ready")
				}),
				larkws.WithOnReconnected(func() {
					log.Print("feishu alert bot long connection reconnected")
				}),
				larkws.WithOnDisconnected(func() {
					log.Print("feishu alert bot long connection disconnected")
				}),
			)
			clientMu.Lock()
			activeClient = cli
			clientMu.Unlock()

			started := time.Now()
			err := cli.Start(ctx)
			if ctx.Err() != nil {
				return
			}
			if time.Since(started) > time.Minute {
				backoff = 5 * time.Second
			}
			if err != nil {
				log.Printf("feishu alert bot long connection stopped; retrying in %s", backoff)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < time.Minute {
				backoff = min(backoff*2, time.Minute)
			}
		}
	}()

	return func() {
		cancel()
		clientMu.Lock()
		cli := activeClient
		clientMu.Unlock()
		if cli != nil {
			closeCtx, stopClose := context.WithTimeout(context.Background(), 3*time.Second)
			_ = cli.CloseAndWait(closeCtx)
			stopClose()
		}
		<-done
		handlersWG.Wait()
	}
}

func (b *FeishuAlertBot) reviewInboxDir() string {
	if value := strings.TrimSpace(b.ReviewInboxDir); value != "" {
		return value
	}
	if dir := strings.TrimSpace(os.Getenv("REVIEW_INBOX_DIR")); dir != "" {
		return dir
	}
	return "/review-inbox"
}

func (b *FeishuAlertBot) reviewChatID() string {
	if value := strings.TrimSpace(b.ReviewChatID); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("REVIEW_CHAT_ID"))
}

func (b *FeishuAlertBot) reviewOpenID() string {
	if value := strings.TrimSpace(b.ReviewOpenID); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("REVIEW_OPEN_ID"))
}
