package opsmonitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// FeishuAppChannel is independent of the custom-bot webhook channel. Configuration
// is immutable after construction; the tenant token cache is shared by all sends.
type FeishuAppChannel struct {
	AppID, AppSecret, ReceiveID, ReceiveIDType, BaseURL string
	Client                                              *http.Client
	mu                                                  sync.Mutex
	token                                               string
	refreshAt                                           time.Time
	refreshing                                          chan struct{}
}

func validFeishuAppConfig(f *FeishuAppChannel) bool {
	switch f.ReceiveIDType {
	case "open_id", "user_id", "union_id", "email", "chat_id":
	default:
		return false
	}
	u, err := url.Parse(f.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	// Plain HTTP is permitted only for loopback stubs, never remote credentials.
	ip := net.ParseIP(u.Hostname())
	return u.Scheme == "https" || (u.Scheme == "http" && ip != nil && ip.IsLoopback())
}

type feishuAppReply struct {
	Code   *int   `json:"code"`
	Token  string `json:"tenant_access_token"`
	Expire int64  `json:"expire"`
}

// Never return response bodies, transport errors or URLs: any of them may echo
// app_secret or tenant_access_token into the caller's notification error log.
func (f *FeishuAppChannel) post(ctx context.Context, path, token, stage string, payload any) (feishuAppReply, error) {
	var reply feishuAppReply
	body, err := json.Marshal(payload)
	if err != nil {
		return reply, fmt.Errorf("Feishu app %s payload invalid", stage)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(f.BaseURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return reply, errors.New("invalid Feishu app endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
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
		return reply, fmt.Errorf("Feishu app %s request failed", stage)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return reply, fmt.Errorf("Feishu app %s HTTP %d", stage, res.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&reply) != nil || reply.Code == nil {
		return reply, fmt.Errorf("invalid Feishu app %s response", stage)
	}
	if *reply.Code != 0 {
		return reply, fmt.Errorf("Feishu app %s rejected (code %d)", stage, *reply.Code)
	}
	return reply, nil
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
	token, err := f.tenantToken(ctx)
	if err != nil {
		return err
	}
	content, _ := json.Marshal(map[string]string{"text": n.text()})
	_, err = f.post(ctx, "/open-apis/im/v1/messages?receive_id_type="+url.QueryEscape(f.ReceiveIDType), token, "message", map[string]string{
		"receive_id": f.ReceiveID, "msg_type": "text", "content": string(content),
	})
	return err
}
