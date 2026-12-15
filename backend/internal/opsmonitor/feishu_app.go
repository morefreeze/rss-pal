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
	"sort"
	"strings"
	"sync"
	"time"
)

// FeishuChat describes a group chat that the Feishu app bot has joined.
type FeishuChat struct {
	ChatID     string
	Name       string
	ChatStatus string
}

// FeishuAppChannel is independent of the custom-bot webhook channel. Static
// credentials and fallback target are immutable after construction; the tenant
// token cache is shared by all sends. When TargetStore is set, Send resolves
// the latest dynamic target from the store before falling back to ReceiveID.
type FeishuAppChannel struct {
	AppID, AppSecret, ReceiveID, ReceiveIDType, BaseURL string
	TargetStore                                         FeishuTargetStore
	Client                                              *http.Client
	mu                                                  sync.Mutex
	token                                               string
	refreshAt                                           time.Time
	refreshing                                          chan struct{}
}

func validFeishuBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	// Plain HTTP is permitted only for loopback stubs, never remote credentials.
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "https" || (u.Scheme == "http" && ip != nil && ip.IsLoopback())
}

func validFeishuAppConfig(f *FeishuAppChannel) bool {
	if !validFeishuBaseURL(f.BaseURL) {
		return false
	}
	if strings.TrimSpace(f.ReceiveID) == "" && f.TargetStore != nil {
		return f.ReceiveIDType == "" || validFeishuReceiveIDType(f.ReceiveIDType)
	}
	return validFeishuReceiveIDType(f.ReceiveIDType)
}

func (f *FeishuAppChannel) FallbackTarget() FeishuTarget {
	t := FeishuTarget{
		ReceiveIDType: strings.TrimSpace(f.ReceiveIDType),
		ReceiveID:     strings.TrimSpace(f.ReceiveID),
	}
	if !t.Configured() {
		return FeishuTarget{}
	}
	return t
}

// ResolveTarget returns the effective recipient and whether it came from the
// dynamic TargetStore (true) or the static environment fallback (false).
func (f *FeishuAppChannel) ResolveTarget(ctx context.Context) (FeishuTarget, bool, error) {
	if f.TargetStore != nil {
		stored, err := f.TargetStore.Load(ctx)
		if err == nil && stored.Configured() {
			return stored, true, nil
		}
		if err != nil {
			if fb := f.FallbackTarget(); fb.Configured() {
				log.Print("ops alert Feishu target lookup failed; falling back to default recipient")
				return fb, false, nil
			}
			return FeishuTarget{}, false, errors.New("Feishu app target lookup failed")
		}
	}
	if fb := f.FallbackTarget(); fb.Configured() {
		return fb, false, nil
	}
	return FeishuTarget{}, false, errors.New("Feishu app recipient not configured")
}

type feishuAppReply struct {
	Code   *int   `json:"code"`
	Token  string `json:"tenant_access_token"`
	Expire int64  `json:"expire"`
}

// Never return response bodies, transport errors or URLs: any of them may echo
// app_secret or tenant_access_token into the caller's notification error log.
func (f *FeishuAppChannel) doJSON(ctx context.Context, method, path, token, stage string, payload any, maxBytes int64, dst any) error {
	var bodyReader io.Reader
	if payload != nil {
		body, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("Feishu app %s payload invalid", stage)
		}
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(f.BaseURL, "/")+path, bodyReader)
	if err != nil {
		return errors.New("invalid Feishu app endpoint")
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := http.Client{Timeout: 10 * time.Second}
	if f.Client != nil {
		client = *f.Client
	}
	// Do not let redirects forward either the credential-bearing body or token.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Feishu app %s request failed", stage)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("Feishu app %s HTTP %d", stage, res.StatusCode)
	}
	if maxBytes <= 0 {
		maxBytes = 64 << 10
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes))
	if err != nil {
		return fmt.Errorf("invalid Feishu app %s response", stage)
	}
	var envelope struct {
		Code *int `json:"code"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Code == nil {
		return fmt.Errorf("invalid Feishu app %s response", stage)
	}
	if *envelope.Code != 0 {
		return fmt.Errorf("Feishu app %s rejected (code %d)", stage, *envelope.Code)
	}
	if dst != nil && json.Unmarshal(raw, dst) != nil {
		return fmt.Errorf("invalid Feishu app %s response", stage)
	}
	return nil
}

func (f *FeishuAppChannel) post(ctx context.Context, path, token, stage string, payload any) (feishuAppReply, error) {
	var reply feishuAppReply
	err := f.doJSON(ctx, http.MethodPost, path, token, stage, payload, 64<<10, &reply)
	return reply, err
}

func (f *FeishuAppChannel) tenantToken(ctx context.Context) (string, error) {
	for {
		if ctx.Err() != nil {
			return "", errors.New("Feishu app token request canceled")
		}
		f.mu.Lock()
		if f.token != "" && time.Now().Before(f.refreshAt) {
			token := f.token
			f.mu.Unlock()
			return token, nil
		}
		if done := f.refreshing; done != nil {
			f.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return "", errors.New("Feishu app token wait canceled")
			}
		}
		f.refreshing = make(chan struct{})
		f.mu.Unlock()
		started := time.Now()
		reply, err := f.post(ctx, "/open-apis/auth/v3/tenant_access_token/internal", "", "token", map[string]string{"app_id": f.AppID, "app_secret": f.AppSecret})
		if err == nil && (reply.Token == "" || reply.Expire <= 0) {
			err = errors.New("invalid Feishu app token lifetime or token")
		}
		f.mu.Lock()
		if err == nil {
			// Cap before duration conversion to avoid overflow on malformed expiry.
			lifetime := time.Duration(min(reply.Expire, 86400)) * time.Second
			f.token = reply.Token
			f.refreshAt = started.Add(lifetime - min(time.Minute, lifetime/10))
		}
		close(f.refreshing)
		f.refreshing = nil
		f.mu.Unlock()
		if err != nil {
			return "", err
		}
		return reply.Token, nil
	}
}

func (f *FeishuAppChannel) Send(ctx context.Context, n Notice) error {
	target, _, err := f.ResolveTarget(ctx)
	if err != nil {
		return err
	}
	return f.SendText(ctx, target.ReceiveIDType, target.ReceiveID, n.text())
}

// SendResolvedText sends plain text to the effective recipient: the dynamic
// TargetStore target when present, otherwise the static environment fallback.
func (f *FeishuAppChannel) SendResolvedText(ctx context.Context, text string) error {
	target, _, err := f.ResolveTarget(ctx)
	if err != nil {
		return err
	}
	if !target.Configured() {
		return errors.New("Feishu app recipient not configured")
	}
	return f.SendText(ctx, target.ReceiveIDType, target.ReceiveID, text)
}

func (f *FeishuAppChannel) SendText(ctx context.Context, receiveIDType, receiveID, text string) error {
	receiveIDType = strings.TrimSpace(receiveIDType)
	receiveID = strings.TrimSpace(receiveID)
	if receiveID == "" || !validFeishuReceiveIDType(receiveIDType) {
		return errors.New("invalid Feishu app recipient")
	}
	token, err := f.tenantToken(ctx)
	if err != nil {
		return err
	}
	content, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return errors.New("Feishu app message payload invalid")
	}
	_, err = f.post(ctx, "/open-apis/im/v1/messages?receive_id_type="+url.QueryEscape(receiveIDType), token, "message", map[string]string{
		"receive_id": receiveID, "msg_type": "text", "content": string(content),
	})
	return err
}

func (f *FeishuAppChannel) SendCard(ctx context.Context, receiveIDType, receiveID string, card map[string]any) error {
	receiveIDType = strings.TrimSpace(receiveIDType)
	receiveID = strings.TrimSpace(receiveID)
	if receiveID == "" || !validFeishuReceiveIDType(receiveIDType) {
		return errors.New("invalid Feishu app recipient")
	}
	token, err := f.tenantToken(ctx)
	if err != nil {
		return err
	}
	content, err := json.Marshal(card)
	if err != nil {
		return errors.New("Feishu app card payload invalid")
	}
	_, err = f.post(ctx, "/open-apis/im/v1/messages?receive_id_type="+url.QueryEscape(receiveIDType), token, "card", map[string]string{
		"receive_id": receiveID, "msg_type": "interactive", "content": string(content),
	})
	return err
}

// ListJoinedChats lists group chats the Feishu app bot currently belongs to.
func (f *FeishuAppChannel) ListJoinedChats(ctx context.Context) ([]FeishuChat, error) {
	token, err := f.tenantToken(ctx)
	if err != nil {
		return nil, err
	}
	const maxPages = 5
	seen := map[string]FeishuChat{}
	pageToken := ""
	for page := 0; page < maxPages; page++ {
		path := "/open-apis/im/v1/chats?page_size=100"
		if pageToken != "" {
			path += "&page_token=" + url.QueryEscape(pageToken)
		}
		var reply struct {
			Data struct {
				Items []struct {
					ChatID     string `json:"chat_id"`
					Name       string `json:"name"`
					ChatStatus string `json:"chat_status"`
					ChatMode   string `json:"chat_mode"`
				} `json:"items"`
				PageToken string `json:"page_token"`
				HasMore   bool   `json:"has_more"`
			} `json:"data"`
		}
		if err := f.doJSON(ctx, http.MethodGet, path, token, "chats", nil, 1<<20, &reply); err != nil {
			return nil, err
		}
		for _, item := range reply.Data.Items {
			id := strings.TrimSpace(item.ChatID)
			if id == "" || item.ChatMode == "p2p" {
				continue
			}
			if item.ChatStatus != "" && item.ChatStatus != "normal" {
				continue
			}
			name := strings.TrimSpace(item.Name)
			if name == "" {
				name = "未命名群聊"
			}
			seen[id] = FeishuChat{
				ChatID:     id,
				Name:       name,
				ChatStatus: item.ChatStatus,
			}
		}
		if !reply.Data.HasMore || strings.TrimSpace(reply.Data.PageToken) == "" {
			break
		}
		pageToken = strings.TrimSpace(reply.Data.PageToken)
	}
	chats := make([]FeishuChat, 0, len(seen))
	for _, chat := range seen {
		chats = append(chats, chat)
	}
	sort.Slice(chats, func(i, j int) bool {
		li, lj := strings.ToLower(chats[i].Name), strings.ToLower(chats[j].Name)
		if li != lj {
			return li < lj
		}
		if chats[i].Name != chats[j].Name {
			return chats[i].Name < chats[j].Name
		}
		return chats[i].ChatID < chats[j].ChatID
	})
	return chats, nil
}

func (f *FeishuAppChannel) AddMessageReaction(ctx context.Context, messageID, emojiType string) error {
	messageID, emojiType = strings.TrimSpace(messageID), strings.TrimSpace(emojiType)
	if messageID == "" || emojiType == "" {
		return fmt.Errorf("missing message ID or emoji type")
	}
	token, err := f.tenantToken(ctx)
	if err != nil {
		return err
	}
	_, err = f.post(ctx, "/open-apis/im/v1/messages/"+url.PathEscape(messageID)+"/reactions", token, "reaction", map[string]any{"reaction_type": map[string]string{"emoji_type": emojiType}})
	return err
}

func (f *FeishuAppChannel) IsMessageFromSelf(ctx context.Context, messageID string) (bool, error) {
	messageID = strings.TrimSpace(messageID)
	if messageID == "" {
		return false, fmt.Errorf("missing message ID")
	}
	token, err := f.tenantToken(ctx)
	if err != nil {
		return false, err
	}
	var reply struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Items []struct {
				Sender struct {
					ID         string `json:"id"`
					IDType     string `json:"id_type"`
					SenderType string `json:"sender_type"`
				} `json:"sender"`
			} `json:"items"`
		} `json:"data"`
	}
	if err = f.doJSON(ctx, http.MethodGet, "/open-apis/im/v1/messages/"+url.PathEscape(messageID), token, "message_get", nil, 64<<10, &reply); err != nil {
		return false, err
	}
	if reply.Code != 0 {
		return false, fmt.Errorf("Feishu message_get rejected (code %d)", reply.Code)
	}
	if len(reply.Data.Items) == 0 {
		return false, nil
	}
	sender := reply.Data.Items[0].Sender
	return sender.SenderType == "app" && sender.ID == strings.TrimSpace(f.AppID), nil
}
