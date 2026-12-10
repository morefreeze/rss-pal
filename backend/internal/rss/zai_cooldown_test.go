package rss

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestZAIReader429StopsRepeatedRequests(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	reader := newZAIReader("key", server.URL, server.Client())
	for range 2 {
		if _, err := reader.fetch(context.Background(), "https://example.com", false); err == nil {
			t.Fatal("expected failure")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("cooling reader made %d requests, want 1", calls.Load())
	}
}

func TestZAIReaderCooldownClassificationAndSafeLogs(t *testing.T) {
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(old)
	const secret = "VERY_SECRET_BODY Authorization secret-key Mcp-Session-Id secret-session"
	for _, tt := range []struct {
		name                 string
		status               int
		rpcCode              int
		message, kind, class string
	}{
		{name: "429", status: 429, class: "rate_limit"},
		{name: "402", status: 402, class: "quota_or_auth"},
		{name: "401", status: 401, class: "quota_or_auth"},
		{name: "403", status: 403, class: "quota_or_auth"},
		{name: "http body code", status: 400, message: `{"code":"1308"}`, class: "quota_or_auth"},
		{name: "rpc initialize", kind: "initialize", rpcCode: 1113, class: "quota_or_auth"},
		{name: "rpc tool code", kind: "rpc", rpcCode: 1302, class: "rate_limit"},
		{name: "rpc message", kind: "rpc", rpcCode: -32000, message: "QUOTA EXCEEDED", class: "quota_or_auth"},
		{name: "tool error", kind: "tool", message: "余额不足", class: "quota_or_auth"},
		{name: "nested code", kind: "nested", message: "error code 1308", class: "quota_or_auth"},
		{name: "nested generic rate is ambiguous", kind: "nested", message: "请求过于频繁"},
		{name: "target 403", kind: "nested", message: "failed to fetch target url: 403 Forbidden"},
		{name: "target 404", kind: "nested", message: "target site returned 404"},
		{name: "target 429", kind: "nested", message: "target site returned 429"},
		{name: "target rate phrase", kind: "nested", message: "failed to fetch target url: 429 Too Many Requests"},
		{name: "network target", kind: "nested", message: "target network timeout"},
		{name: "http 500", status: 500, message: "quota exceeded"},
		{name: "empty", kind: "empty"},
		{name: "malformed", kind: "malformed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var request struct {
					Method string `json:"method"`
				}
				_ = json.NewDecoder(r.Body).Decode(&request)
				if tt.status != 0 {
					w.WriteHeader(tt.status)
					var body map[string]any
					if json.Unmarshal([]byte(tt.message), &body) == nil && body != nil {
						body["detail"] = secret
						_ = json.NewEncoder(w).Encode(body)
					} else {
						_, _ = fmt.Fprint(w, tt.message+" "+secret)
					}
					return
				}
				if request.Method == "initialize" && tt.kind != "initialize" {
					w.Header().Set("Mcp-Session-Id", "secret-session")
					writeSSE(t, w, map[string]any{"result": map[string]any{}})
					return
				}
				if request.Method == "notifications/initialized" {
					w.WriteHeader(202)
					return
				}
				switch tt.kind {
				case "initialize", "rpc":
					writeSSE(t, w, map[string]any{"error": map[string]any{"code": tt.rpcCode, "message": tt.message + " " + secret}})
				case "empty":
					writeSSE(t, w, toolResult(false, `{"content":" "}`))
				case "malformed":
					writeSSE(t, w, toolResult(false, secret))
				default:
					body, _ := json.Marshal(map[string]any{"error": tt.message + " " + secret})
					writeSSE(t, w, toolResult(tt.kind == "tool", string(body)))
				}
			}))
			defer server.Close()
			reader := newZAIReader("secret-key", server.URL, server.Client())
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			reader.cooldown.now = func() time.Time { return now }
			_, err := reader.fetch(context.Background(), "https://example.com", false)
			if err == nil {
				t.Fatal("expected failure")
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "VERY_SECRET") {
				t.Fatalf("unsafe error: %v", err)
			}
			available := reader.isAvailable()
			if available != (tt.class == "") {
				t.Fatalf("available=%t, expected class %q", available, tt.class)
			}
			if tt.class != "" {
				var failure *zaiReaderFailure
				if !errors.As(err, &failure) || failure.class != tt.class {
					t.Fatalf("class mismatch: %#v", err)
				}
				want := time.Hour
				if tt.class == "rate_limit" {
					want = 10 * time.Minute
				}
				if reader.cooldown.cooldownUntil.Sub(now) != want {
					t.Fatalf("cooldown=%s", reader.cooldown.cooldownUntil.Sub(now))
				}
			}
			before := calls.Load()
			_, _ = reader.fetch(context.Background(), "https://example.com", false)
			if (calls.Load() == before) != !available {
				t.Fatalf("unexpected second request count: %d -> %d", before, calls.Load())
			}
		})
	}
	for _, forbidden := range []string{"secret-key", "secret-session", "VERY_SECRET_BODY", "Authorization", "Mcp-Session-Id"} {
		if strings.Contains(logs.String(), forbidden) {
			t.Fatalf("logs leaked %q", forbidden)
		}
	}
}

func TestZAIReaderControlledClassification(t *testing.T) {
	for _, code := range []int{1302, 1303, 1305, 1111, 1112, 1113, 1308, 1309, 1310} {
		want := "quota_or_auth"
		if code == 1302 || code == 1303 || code == 1305 {
			want = "rate_limit"
		}
		for _, tt := range []struct {
			code    int
			message string
		}{{code: code}, {message: fmt.Sprintf(`{"code":"%d"}`, code)}} {
			if got := classifyZAIReaderFailure("tool call", 0, tt.code, tt.message); got.class != want {
				t.Errorf("code %d class=%s", code, got.class)
			}
		}
	}
	for _, message := range []string{"rate limit", "too many requests", "concurrency limit", "qps limit", "频率限制", "请求过于频繁", "触发限流"} {
		if got := classifyZAIReaderFailure("tool call", 0, 0, strings.ToUpper(message)); got.class != "rate_limit" {
			t.Errorf("rate keyword %q missed", message)
		}
	}
	for _, message := range []string{"insufficient balance", "quota exceeded", "quota exhausted", "out of quota", "usage limit", "plan limit", "package expired", "billing limit", "billing quota", "billing hard limit", "credit exhausted", "余额不足", "额度不足", "额度已用完", "配额已用完", "配额超限", "套餐已到期", "欠费", "次数已用完", `"\u4f59\u989d\u4e0d\u8db3"`} {
		if got := classifyZAIReaderFailure("tool call", 0, 0, message); got.class != "quota_or_auth" {
			t.Errorf("quota keyword %q missed", message)
		}
	}
	for _, message := range []string{"11308", "13080", "page 403 Forbidden", "page 429", "target site: too many requests"} {
		if got := classifyZAIReaderToolFailure("tool call", message); got.class != "" {
			t.Errorf("false positive %q", message)
		}
	}
}

func TestZAIReaderRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		value string
		want  time.Duration
	}{
		{"1200", 20 * time.Minute}, {now.Add(2 * time.Hour).Format(http.TimeFormat), 2 * time.Hour},
		{"9999999999", 24 * time.Hour}, {now.Add(48 * time.Hour).Format(http.TimeFormat), 24 * time.Hour},
		{"-100", 0}, {"bad", 0}, {"0", 0}, {now.Add(-time.Hour).Format(http.TimeFormat), 0},
	} {
		t.Run(tt.value, func(t *testing.T) {
			if got := parseZAIReaderRetryAfter(tt.value, now); got != tt.want {
				t.Fatalf("parsed %s want %s", got, tt.want)
			}
			reader := newZAIReader("key", "https://reader.invalid", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				resp := contentBudgetResponse(429, "")
				resp.Header.Set("Retry-After", tt.value)
				return resp, nil
			})})
			reader.cooldown.now = func() time.Time { return now }
			_, _ = reader.fetch(context.Background(), "https://example.com", false)
			if got := reader.cooldown.cooldownUntil.Sub(now); got != max(10*time.Minute, tt.want) {
				t.Fatalf("cooldown=%s", got)
			}
		})
	}
}

func TestZAIReaderCooldownBackoffAndEpoch(t *testing.T) {
	for _, class := range []string{"rate_limit", "quota_or_auth"} {
		t.Run(class, func(t *testing.T) {
			now := time.Now()
			c := &zaiReaderCooldown{now: func() time.Time { return now }}
			want := []time.Duration{10 * time.Minute, 20 * time.Minute, 40 * time.Minute, time.Hour, time.Hour}
			if class == "quota_or_auth" {
				want = []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 6 * time.Hour}
			}
			old, _ := c.acquire()
			for _, duration := range want {
				epoch, err := c.acquire()
				if err != nil {
					t.Fatal(err)
				}
				c.finish(epoch, false, &zaiReaderFailure{class: class, stage: "test"})
				c.finish(old, true, nil) // a pre-cooldown success must not clear newer state
				c.finish(old, false, &zaiReaderFailure{class: class, stage: "old"})
				if c.cooldownUntil.Sub(now) != duration {
					t.Fatalf("backoff=%s want %s", c.cooldownUntil.Sub(now), duration)
				}
				if _, err := c.acquire(); !errors.Is(err, errZAIReaderCooling) {
					t.Fatalf("open acquired: %v", err)
				}
				now = c.cooldownUntil
			}
			epoch, err := c.acquire()
			if err != nil {
				t.Fatal(err)
			}
			c.finish(epoch, false, context.Canceled)
			if c.probing || c.cooldownUntil.IsZero() || !c.cooldownUntil.Equal(now) {
				t.Fatal("cancel altered cooldown")
			}
			epoch, err = c.acquire()
			if err != nil {
				t.Fatal(err)
			}
			c.finish(epoch, true, nil)
			if c.probing || !c.cooldownUntil.IsZero() || c.streak != 0 {
				t.Fatal("probe did not recover")
			}
		})
	}
}

func TestZAIReaderHalfOpenSingleProbe(t *testing.T) {
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	reader := newZAIReader("key", "https://reader.invalid", &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		n := calls.Add(1)
		if n == 1 {
			close(entered)
			<-release
			resp := contentBudgetResponse(200, `{"result":{}}`)
			resp.Header.Set("Mcp-Session-Id", "session")
			return resp, nil
		}
		var call struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(req.Body).Decode(&call)
		if call.Method == "initialize" {
			resp := contentBudgetResponse(200, `{"result":{}}`)
			resp.Header.Set("Mcp-Session-Id", "session")
			return resp, nil
		}
		if call.Method == "notifications/initialized" {
			return contentBudgetResponse(202, ""), nil
		}
		return contentBudgetResponse(200, `{"result":{"content":[{"type":"text","text":"{\"content\":\"Recovered article\"}"}]}}`), nil
	})})
	reader.cooldown.cooldownUntil = time.Now().Add(-time.Second)
	reader.cooldown.streak = 1
	done := make(chan error, 1)
	go func() { _, err := reader.fetch(context.Background(), "https://example.com", false); done <- err }()
	<-entered
	if reader.isAvailable() {
		t.Fatal("probe must be unavailable")
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := reader.fetch(context.Background(), "https://example.com", false)
			if !errors.Is(err, errZAIReaderCooling) {
				t.Errorf("contender: %v", err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent calls=%d", calls.Load())
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !reader.isAvailable() || !reader.cooldown.cooldownUntil.IsZero() || reader.cooldown.streak != 0 {
		t.Fatal("successful probe did not clear cooldown")
	}
	if got, err := reader.fetch(context.Background(), "https://example.com", false); err != nil || got.Content != "Recovered article" || calls.Load() != 6 {
		t.Fatalf("normal requests not restored: result=%#v err=%v calls=%d", got, err, calls.Load())
	}
}

func TestZAIReaderProbeReleaseOnFailureAndPanic(t *testing.T) {
	for _, kind := range []string{"cancel", "network", "panic", "empty"} {
		t.Run(kind, func(t *testing.T) {
			reader := newZAIReader("key", "https://reader.invalid", &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch kind {
				case "panic":
					panic("test panic")
				case "cancel":
					return nil, context.Canceled
				case "network":
					return nil, errors.New("Authorization secret-key Mcp-Session-Id secret-session")
				default:
					return contentBudgetResponse(200, `{}`), nil
				}
			})})
			until := time.Now().Add(-time.Second)
			reader.cooldown.cooldownUntil = until
			reader.cooldown.streak = 2
			func() {
				defer func() {
					if kind == "panic" && recover() == nil {
						t.Error("expected panic")
					}
				}()
				_, err := reader.fetch(context.Background(), "https://example.com", false)
				if err == nil || strings.Contains(err.Error(), "secret") {
					t.Errorf("unsafe or missing error: %v", err)
				}
			}()
			if !reader.isAvailable() || reader.cooldown.probing || !reader.cooldown.cooldownUntil.Equal(until) || reader.cooldown.streak != 2 {
				t.Fatal("probe stuck or cooldown changed")
			}
		})
	}
}

func TestZAIReaderProbeCancellationWhileWaitingForSlot(t *testing.T) {
	{
		// Non-parallel test: hold the production semaphore to exercise the actual
		// admission wait and its deferred probe release, without replacing globals.
		for range cap(zaiReaderSlots) {
			zaiReaderSlots <- struct{}{}
		}
		defer func() {
			for range cap(zaiReaderSlots) {
				<-zaiReaderSlots
			}
		}()
		reader := newZAIReader("key", "https://reader.invalid", &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Error("waiting probe reached transport")
			return nil, errors.New("unexpected request")
		})})
		until := time.Now().Add(-time.Second)
		reader.cooldown.cooldownUntil = until
		acquiring := make(chan struct{}, 1)
		reader.cooldown.now = func() time.Time {
			select {
			case acquiring <- struct{}{}:
			default:
			}
			return time.Now()
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { _, err := reader.fetch(ctx, "https://example.com", false); done <- err }()
		<-acquiring
		if reader.isAvailable() {
			t.Fatal("waiting probe did not acquire permit")
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("wait error: %v", err)
		}
		if !reader.isAvailable() || !reader.cooldown.cooldownUntil.Equal(until) {
			t.Fatal("cancelled waiter stuck probe")
		}
		// An open circuit returns without waiting for the still-full semaphore.
		reader.cooldown.cooldownUntil = time.Now().Add(time.Hour)
		if _, err := reader.fetch(context.Background(), "https://example.com", false); !errors.Is(err, errZAIReaderCooling) {
			t.Fatalf("open fetch: %v", err)
		}
	}
}

func TestZAIReaderInflightSuccessCannotClearNewCooldown(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var initializations atomic.Int32
	reader := newZAIReader("key", "https://reader.invalid", &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var call struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(req.Body).Decode(&call)
		switch call.Method {
		case "initialize":
			if initializations.Add(1) == 1 {
				close(entered)
				<-release
			} else {
				return contentBudgetResponse(429, ""), nil
			}
			response := contentBudgetResponse(200, `{"result":{}}`)
			response.Header.Set("Mcp-Session-Id", "session")
			return response, nil
		case "notifications/initialized":
			return contentBudgetResponse(202, ""), nil
		default:
			return contentBudgetResponse(200, `{"result":{"content":[{"type":"text","text":"{\"content\":\"Old successful article\"}"}]}}`), nil
		}
	})})
	done := make(chan error, 1)
	go func() { _, err := reader.fetch(context.Background(), "https://example.com", false); done <- err }()
	<-entered
	_, err := reader.fetch(context.Background(), "https://example.com", false)
	if err == nil || reader.isAvailable() {
		t.Fatal("concurrent failure did not open cooldown")
	}
	until := reader.cooldown.cooldownUntil
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if reader.isAvailable() || !reader.cooldown.cooldownUntil.Equal(until) || reader.cooldown.streak != 1 {
		t.Fatal("old success reset new cooldown")
	}
}

func TestZAIReaderSharedProductionAndIsolatedTestState(t *testing.T) {
	endpoint := "https://" + strings.ToLower(t.Name()) + ".invalid/mcp"
	t.Setenv("ZAI_READER_MCP_URL", endpoint)
	for _, key := range []string{"key-a", "key-b"} {
		id := sha256.Sum256([]byte(endpoint + "\x00" + key))
		t.Cleanup(func() { zaiReaderCooldowns.Delete(id) })
	}
	t.Setenv("ZAI_READER_API_KEY", " key-a ")
	a := NewContentFetcher().reader
	b := NewContentFetcher().reader
	if a.cooldown != b.cooldown {
		t.Fatal("production state not shared")
	}
	epoch, _ := a.cooldown.acquire()
	a.cooldown.finish(epoch, false, &zaiReaderFailure{class: "rate_limit", stage: "test"})
	if b.isAvailable() {
		t.Fatal("shared reader did not cool")
	}
	t.Setenv("ZAI_READER_API_KEY", "key-b")
	if !NewContentFetcher().reader.isAvailable() {
		t.Fatal("new key inherited cooldown")
	}
	t.Setenv("ZAI_READER_MCP_URL", endpoint+"/other")
	id := sha256.Sum256([]byte(endpoint + "/other\x00key-b"))
	t.Cleanup(func() { zaiReaderCooldowns.Delete(id) })
	if NewContentFetcher().reader.cooldown == a.cooldown {
		t.Fatal("endpoint inherited state")
	}
	x := newZAIReader("key-a", endpoint, nil)
	y := newZAIReader("key-a", endpoint, nil)
	if x.cooldown == y.cooldown || !x.isAvailable() || !y.isAvailable() {
		t.Fatal("test constructor not isolated")
	}
	var nilReader *zaiReader
	if nilReader.isAvailable() || newZAIReader(" ", endpoint, nil).isAvailable() {
		t.Fatal("unconfigured reader available")
	}
	if (&zaiReaderCooldown{}).clock().IsZero() {
		t.Fatal("default clock missing")
	}
}
