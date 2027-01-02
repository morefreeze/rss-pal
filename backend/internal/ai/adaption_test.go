package ai

import (
	"bytes"
	"context"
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

	"github.com/bytedance/rss-pal/internal/airouting"
	"github.com/bytedance/rss-pal/internal/aiusage"
	"github.com/bytedance/rss-pal/internal/config"
	"github.com/bytedance/rss-pal/internal/taskbudget"
)

func TestAdaptionDisabledWhenKeyUnset(t *testing.T) {
	var primaryCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer primary-key" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		fmt.Fprint(w, failoverResponse)
	}))
	defer primary.Close()

	s := NewSummarizerWithModel("primary-key", primary.URL, "glm-5.3")
	_, beforeKey, err := s.ForDefaultReuse(context.Background(), "hello")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  " , ",
		BaseURL: "https://unused.invalid/api/v1",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}
	if s.IsAdaptionDisabled() {
		t.Fatal("unset adaption should not report disabled")
	}
	_, afterKey, err := s.ForDefaultReuse(context.Background(), "hello")
	if err != nil || beforeKey != afterKey {
		t.Fatalf("unset adaption changed reuse identity: before=%s after=%s err=%v", beforeKey, afterKey, err)
	}
	if out, err := attempt(s); err != nil || out != "ok" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if primaryCalls.Load() != 1 {
		t.Fatalf("primaryCalls=%d want 1", primaryCalls.Load())
	}
}

func TestAdaptionRoutesFirstForSummaryStreamAndClassify(t *testing.T) {
	var adaptionCalls, primaryCalls atomic.Int32
	var seenModels []string
	var seenEfforts []string
	var mu sync.Mutex

	adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		adaptionCalls.Add(1)
		if r.URL.Path != "/api/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-adaption-key" {
			t.Errorf("unexpected auth: %q", r.Header.Get("Authorization"))
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		mu.Lock()
		seenModels = append(seenModels, fmt.Sprint(payload["model"]))
		seenEfforts = append(seenEfforts, fmt.Sprint(payload["reasoning_effort"]))
		mu.Unlock()

		if stream, _ := payload["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"model\":\"glm-5.3-flash\",\"choices\":[{\"delta\":{\"content\":\"adaption-stream\"}}]}\n\n")
			fmt.Fprint(w, "data: {\"model\":\"glm-5.3-flash\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20}}\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		if rf, ok := payload["response_format"].(map[string]any); ok && rf["type"] == "json_object" {
			fmt.Fprint(w, `{"model":"glm-5.3-flash","choices":[{"message":{"content":"{\"topic\":\"数据库\",\"tags\":[\"PostgreSQL\"],\"category\":\"enterprise\"}"},"finish_reason":"stop"}]}`)
			return
		}
		fmt.Fprint(w, `{"model":"glm-5.3-flash","choices":[{"message":{"content":"adaption-text"},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":10}}`)
	}))
	defer adaption.Close()

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer primary.Close()

	s := NewSummarizerWithModel("primary-key", primary.URL, "glm-5.3")
	if err := s.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  "test-adaption-key",
		BaseURL: adaption.URL + "/api/v1",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}
	var records []aiusage.Record
	s.usageRecorder = func(r aiusage.Record) { records = append(records, r) }

	res, err := s.Summarize(context.Background(), "标题", "测试文章正文内容")
	if err != nil {
		t.Fatalf("Summarize failed: %v", err)
	}
	if res.Brief != "adaption-text" || res.Detailed != "adaption-text" {
		t.Fatalf("unexpected summary: %+v", res)
	}
	if res.Generation == nil || len(res.Generation.Stages) != 2 || res.Generation.Stages[0].Model != "glm-5.3-flash" {
		t.Fatalf("unexpected generation lineage: %+v", res.Generation)
	}

	var briefStream, detailedStream strings.Builder
	streamRes, err := s.SummarizeStream(context.Background(), "标题", "测试文章正文内容",
		func(d string) { briefStream.WriteString(d) },
		func(d string) { detailedStream.WriteString(d) },
	)
	if err != nil {
		t.Fatalf("SummarizeStream failed: %v", err)
	}
	if streamRes.Brief != "adaption-stream" || briefStream.String() != "adaption-stream" || detailedStream.String() != "adaption-stream" {
		t.Fatalf("unexpected stream result: %+v", streamRes)
	}

	cls, err := s.ClassifyArticle(context.Background(), "标题", "测试文章正文内容", []string{"数据库"})
	if err != nil || cls.Category != "enterprise" {
		t.Fatalf("ClassifyArticle failed: cls=%+v err=%v", cls, err)
	}

	if primaryCalls.Load() != 0 {
		t.Fatalf("primary should not be called while adaption is healthy, got %d", primaryCalls.Load())
	}
	if adaptionCalls.Load() != 5 {
		t.Fatalf("adaptionCalls=%d want 5", adaptionCalls.Load())
	}
	for i, m := range seenModels {
		if m != "glm-5.3-flash" {
			t.Fatalf("call %d model=%q want glm-5.3-flash", i, m)
		}
		if seenEfforts[i] != "low" {
			t.Fatalf("call %d reasoning_effort=%q want low", i, seenEfforts[i])
		}
	}
	if len(records) != 5 || records[0].Model != "glm-5.3-flash" {
		t.Fatalf("unexpected usage records: %+v", records)
	}
}

func TestAdaptionQuotaExhaustionDisablesAndFallsBack(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "http_402_empty", status: http.StatusPaymentRequired, body: ""},
		{name: "http_402_json", status: http.StatusPaymentRequired, body: `{"statusCode":402,"error":"Payment Required","message":"Insufficient credits"}`},
		{name: "http_429_insufficient_quota", status: http.StatusTooManyRequests, body: `{"error":{"type":"insufficient_quota","code":"insufficient_credits","message":"Your account has insufficient credits"}}`},
		{name: "http_429_credits_exhausted_msg", status: http.StatusTooManyRequests, body: `{"statusCode":429,"error":"Too Many Requests","message":"Credits exhausted for this organization"}`},
		{name: "http_403_quota_exceeded", status: http.StatusForbidden, body: `{"error":{"code":"quota_exhausted","message":"Billing hard limit reached"}}`},
		{name: "http_400_insufficient_credits_obj", status: http.StatusBadRequest, body: `{"insufficientCredits":{"creditsRequired":10,"creditsAvailable":0}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var adaptionCalls, primaryCalls atomic.Int32
			adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				adaptionCalls.Add(1)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer adaption.Close()

			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				primaryCalls.Add(1)
				if r.Header.Get("Authorization") != "Bearer primary-key" {
					t.Errorf("wrong primary auth: %q", r.Header.Get("Authorization"))
				}
				fmt.Fprint(w, `{"choices":[{"message":{"content":"from-primary"},"finish_reason":"stop"}]}`)
			}))
			defer primary.Close()

			s := NewSummarizerWithModel("primary-key", primary.URL, "primary-model")
			if err := s.ConfigureAdaption(config.AdaptionConfig{
				APIKey:  "test-adaption-key",
				BaseURL: adaption.URL + "/api/v1",
				Model:   "glm-5.3-flash",
			}); err != nil {
				t.Fatal(err)
			}

			var active, admitted int
			s.SetAdmission(func(context.Context) (func(), error) {
				if active != 0 {
					t.Error("previous admission lease still held during fallback")
				}
				active++
				admitted++
				return func() { active-- }, nil
			})

			// First call hits Adaption, detects quota exhaustion, disables Adaption,
			// and smoothly falls back to primary on the very same request.
			out, err := attempt(s)
			if err != nil || out != "from-primary" {
				t.Fatalf("first call out=%q err=%v", out, err)
			}
			if !s.IsAdaptionDisabled() {
				t.Fatal("adaption should be permanently disabled after quota exhaustion")
			}
			if active != 0 || admitted != 2 {
				t.Fatalf("active=%d admitted=%d want 0, 2", active, admitted)
			}

			// Clear sequential lease guard before launching concurrent requests.
			s.SetAdmission(nil)

			// Subsequent requests (including routed copies and concurrent calls)
			// must never hit Adaption again.
			var wg sync.WaitGroup
			for i := 0; i < 10; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					copied := s.forArticle(context.Background(), "some article")
					if got, err := attempt(copied); err != nil || got != "from-primary" {
						t.Errorf("subsequent call got=%q err=%v", got, err)
					}
				}()
			}
			wg.Wait()

			if adaptionCalls.Load() != 1 {
				t.Fatalf("adaptionCalls=%d want 1 (must stop hitting adaption after exhaustion)", adaptionCalls.Load())
			}
			if primaryCalls.Load() != 11 {
				t.Fatalf("primaryCalls=%d want 11", primaryCalls.Load())
			}
		})
	}
}

func TestAdaptionExhaustionFallsBackToAnthropicAndStreaming(t *testing.T) {
	var adaptionCalls, anthropicCalls atomic.Int32
	adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		adaptionCalls.Add(1)
		w.WriteHeader(http.StatusPaymentRequired)
		fmt.Fprint(w, `{"error":{"code":"insufficient_credits","message":"out of credits"}}`)
	}))
	defer adaption.Close()

	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		anthropicCalls.Add(1)
		if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "claude-key" {
			t.Errorf("unexpected anthropic request: path=%s key=%q", r.URL.Path, r.Header.Get("x-api-key"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-sonnet-4-6\",\"usage\":{\"input_tokens\":10}}}\n\n")
		fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"claude-ok\"}}\n\n")
		fmt.Fprint(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\n")
		fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer anthropicSrv.Close()

	s := NewSummarizerWithModel("unused", "https://unused.invalid", "glm-5.3")
	s.SetArticleResolver(func(context.Context, int) (airouting.Target, error) {
		return airouting.Target{
			Provider: "anthropic",
			Model:    "claude-sonnet-4-6",
			APIKey:   "claude-key",
			BaseURL:  anthropicSrv.URL + "/v1",
			Protocol: "anthropic",
		}, nil
	})
	if err := s.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  "test-adaption-key",
		BaseURL: adaption.URL + "/api/v1",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}

	var briefDeltas, detailedDeltas strings.Builder
	res, err := s.SummarizeStream(context.Background(), "标题", "正文",
		func(d string) { briefDeltas.WriteString(d) },
		func(d string) { detailedDeltas.WriteString(d) },
	)
	if err != nil {
		t.Fatalf("SummarizeStream fallback to anthropic failed: %v", err)
	}
	if res.Brief != "claude-ok" || res.Detailed != "claude-ok" {
		t.Fatalf("unexpected result: %+v", res)
	}
	// Brief triggers 402 on Adaption -> disables Adaption -> falls back to Anthropic.
	// Detailed skips Adaption completely and hits Anthropic directly.
	if adaptionCalls.Load() != 1 || anthropicCalls.Load() != 2 {
		t.Fatalf("adaptionCalls=%d anthropicCalls=%d want 1, 2", adaptionCalls.Load(), anthropicCalls.Load())
	}
}

func TestAdaptionTransientRateLimitDoesNotPermanentlyDisable(t *testing.T) {
	var adaptionCalls, primaryCalls atomic.Int32
	var rateLimited atomic.Bool
	rateLimited.Store(true)

	adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		adaptionCalls.Add(1)
		if rateLimited.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"type":"rate_limit_exceeded","code":"rate_limit_exceeded","message":"Rate limit reached for requests. Please slow down."}}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"from-adaption"},"finish_reason":"stop"}]}`)
	}))
	defer adaption.Close()

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"from-primary"},"finish_reason":"stop"}]}`)
	}))
	defer primary.Close()

	s := NewSummarizerWithModel("primary-key", primary.URL, "primary-model")
	if err := s.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  "test-adaption-key",
		BaseURL: adaption.URL + "/api/v1",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}
	now := fakeClock(s)

	// Hit transient RPM 429 -> falls back to primary, but Adaption is NOT permanently disabled.
	if out, err := attempt(s); err != nil || out != "from-primary" {
		t.Fatalf("first call out=%q err=%v", out, err)
	}
	if s.IsAdaptionDisabled() {
		t.Fatal("transient rate limit must not permanently disable adaption")
	}

	// During cooldown, skips Adaption and serves from primary.
	if out, err := attempt(s); err != nil || out != "from-primary" {
		t.Fatalf("cooldown call out=%q err=%v", out, err)
	}
	if adaptionCalls.Load() != 1 || primaryCalls.Load() != 2 {
		t.Fatalf("during cooldown adaptionCalls=%d primaryCalls=%d want 1, 2", adaptionCalls.Load(), primaryCalls.Load())
	}

	// After cooldown expires and rate limit clears, Adaption resumes.
	rateLimited.Store(false)
	now.Add(int64(time.Minute))
	if out, err := attempt(s); err != nil || out != "from-adaption" {
		t.Fatalf("recovered call out=%q err=%v", out, err)
	}
	if adaptionCalls.Load() != 2 || primaryCalls.Load() != 2 {
		t.Fatalf("after recovery adaptionCalls=%d primaryCalls=%d want 2, 2", adaptionCalls.Load(), primaryCalls.Load())
	}
}

func TestAdaptionExhaustedWithNoOtherProviderReturnsCleanDisabledError(t *testing.T) {
	var adaptionCalls atomic.Int32
	var exhausted atomic.Bool

	adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		adaptionCalls.Add(1)
		if exhausted.Load() {
			w.WriteHeader(http.StatusPaymentRequired)
			fmt.Fprint(w, `{"error":{"message":"out of credits for key secret-adaption-token"}}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"adaption-ok"},"finish_reason":"stop"}]}`)
	}))
	defer adaption.Close()

	// Simulate Adaption-only deployment where CLAUDE_API_KEY is empty and
	// articleResolver reports no DB-configured provider.
	s := NewSummarizerWithModel("", "", "")
	s.SetArticleResolver(func(context.Context, int) (airouting.Target, error) {
		return airouting.Target{}, errors.New("所选 AI 公司尚未配置 API Key")
	})
	if err := s.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  "secret-adaption-token",
		BaseURL: adaption.URL + "/api/v1",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}

	// Capture standard log output to verify clear single disablement log without leaking key.
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	res, err := s.Summarize(context.Background(), "标题", "正文内容")
	if err != nil || res.Brief != "adaption-ok" {
		t.Fatalf("initial adaption-only summarize failed: res=%+v err=%v", res, err)
	}
	if adaptionCalls.Load() != 2 {
		t.Fatalf("adaptionCalls=%d want 2", adaptionCalls.Load())
	}

	exhausted.Store(true)
	_, err = s.Summarize(context.Background(), "标题", "正文内容")
	if !errors.Is(err, ErrAdaptionExhausted) {
		t.Fatalf("expected ErrAdaptionExhausted, got %v", err)
	}
	if !isAvailabilityError(err) {
		t.Fatalf("expected availabilityError wrapper to prevent retry sleeps, got %T: %v", err, err)
	}
	if strings.Contains(err.Error(), "secret-adaption-token") {
		t.Fatalf("error leaked API key: %v", err)
	}
	if !s.IsAdaptionDisabled() {
		t.Fatal("adaption should be disabled")
	}
	// Outer 3x retry loop in callWithSystem must NOT have retried.
	if adaptionCalls.Load() != 3 {
		t.Fatalf("adaptionCalls=%d want 3 (no retry loop on exhaustion)", adaptionCalls.Load())
	}

	// Subsequent calls fail immediately with zero network requests.
	for i := 0; i < 3; i++ {
		if _, err := s.Summarize(context.Background(), "标题", "正文内容"); !errors.Is(err, ErrAdaptionExhausted) {
			t.Fatalf("subsequent call %d expected ErrAdaptionExhausted, got %v", i, err)
		}
	}
	if adaptionCalls.Load() != 3 {
		t.Fatalf("subsequent calls hit adaption: calls=%d want 3", adaptionCalls.Load())
	}

	logged := logBuf.String()
	if !strings.Contains(logged, "adaption channel disabled") || !strings.Contains(logged, "no fallback provider configured") {
		t.Fatalf("expected clear disablement log, got %q", logged)
	}
	if strings.Contains(logged, "secret-adaption-token") {
		t.Fatalf("log leaked API key: %q", logged)
	}
}

func TestAdaptionMultiKeyExhaustsAllBeforeDisabling(t *testing.T) {
	var seen []string
	var mu sync.Mutex
	var key2Exhausted atomic.Bool

	adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		mu.Lock()
		seen = append(seen, auth)
		mu.Unlock()
		if auth == "Bearer key-1" {
			w.WriteHeader(http.StatusPaymentRequired)
			return
		}
		if key2Exhausted.Load() {
			w.WriteHeader(http.StatusPaymentRequired)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"from-key-2"},"finish_reason":"stop"}]}`)
	}))
	defer adaption.Close()

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":"from-primary"},"finish_reason":"stop"}]}`)
	}))
	defer primary.Close()

	s := NewSummarizerWithModel("primary-key", primary.URL, "primary-model")
	if err := s.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  "key-1, key-2",
		BaseURL: adaption.URL + "/api/v1",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}

	// key-1 hits 402 -> permanently retired; key-2 succeeds -> channel stays active.
	if out, err := attempt(s); err != nil || out != "from-key-2" {
		t.Fatalf("call 1 out=%q err=%v", out, err)
	}
	if s.IsAdaptionDisabled() {
		t.Fatal("channel disabled while key-2 still works")
	}

	// Call 2 skips exhausted key-1 and goes directly to key-2.
	if out, err := attempt(s); err != nil || out != "from-key-2" {
		t.Fatalf("call 2 out=%q err=%v", out, err)
	}

	// Now key-2 hits 402 -> all keys exhausted -> channel permanently disabled -> falls back to primary.
	key2Exhausted.Store(true)
	if out, err := attempt(s); err != nil || out != "from-primary" {
		t.Fatalf("call 3 out=%q err=%v", out, err)
	}
	if !s.IsAdaptionDisabled() {
		t.Fatal("channel should be disabled after all keys exhausted")
	}

	// Call 4 skips Adaption completely.
	if out, err := attempt(s); err != nil || out != "from-primary" {
		t.Fatalf("call 4 out=%q err=%v", out, err)
	}

	mu.Lock()
	gotSeen := strings.Join(seen, ",")
	mu.Unlock()
	if gotSeen != "Bearer key-1,Bearer key-2,Bearer key-2,Bearer key-2" {
		t.Fatalf("unexpected key sequence: %s", gotSeen)
	}
}

func TestAdaptionDoesNotLeakKeysOrFollowRedirects(t *testing.T) {
	var redirectTargetCalls atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetCalls.Add(1)
		fmt.Fprint(w, failoverResponse)
	}))
	defer redirectTarget.Close()

	adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect/chat/completions" {
			http.Redirect(w, r, redirectTarget.URL, http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, "echoed secret-adaption-key-xyz")
	}))
	defer adaption.Close()

	// Verify redirect is not followed (credentials never sent to another host).
	sRedirect := NewSummarizerWithModel("", "", "")
	if err := sRedirect.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  "secret-adaption-key-xyz",
		BaseURL: adaption.URL + "/redirect",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := attempt(sRedirect); err == nil {
		t.Fatal("redirect should not succeed")
	}
	if redirectTargetCalls.Load() != 0 {
		t.Fatal("adaption followed redirect and leaked credentials")
	}

	// Verify error body never leaks key.
	sErr := NewSummarizerWithModel("", "", "")
	if err := sErr.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  "secret-adaption-key-xyz",
		BaseURL: adaption.URL + "/api/v1",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}
	_, err := attempt(sErr)
	if err == nil || strings.Contains(err.Error(), "secret-adaption-key-xyz") {
		t.Fatalf("unsafe error: %v", err)
	}
}

func TestAdaptionDoesNotAffectPersonalClient(t *testing.T) {
	var adaptionCalls, personalCalls atomic.Int32
	adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		adaptionCalls.Add(1)
		fmt.Fprint(w, failoverResponse)
	}))
	defer adaption.Close()

	personalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		personalCalls.Add(1)
		fmt.Fprint(w, failoverResponse)
	}))
	defer personalSrv.Close()

	t.Setenv("ADAPTION_API_KEY", "platform-adaption-secret")
	t.Setenv("ADAPTION_BASE_URL", adaption.URL+"/api/v1")

	personal := NewSummarizer("personal-key", personalSrv.URL)
	if _, err := attempt(personal); err != nil {
		t.Fatal(err)
	}
	if adaptionCalls.Load() != 0 || personalCalls.Load() != 1 {
		t.Fatalf("personal client leaked to adaption: adaption=%d personal=%d", adaptionCalls.Load(), personalCalls.Load())
	}
}

func TestAdaptionReuseIdentitySwitchesOnDisable(t *testing.T) {
	adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusPaymentRequired)
	}))
	defer adaption.Close()

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, failoverResponse)
	}))
	defer primary.Close()

	s := NewSummarizerWithModel("primary-key", primary.URL, "glm-5.3")
	_, baselineKey, err := s.ForDefaultReuse(context.Background(), "body")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  "test-adaption-key",
		BaseURL: adaption.URL + "/api/v1",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}

	_, activeKey, err := s.ForDefaultReuse(context.Background(), "body")
	if err != nil || activeKey == baselineKey {
		t.Fatalf("active adaption reuse key should differ from baseline: active=%s baseline=%s err=%v", activeKey, baselineKey, err)
	}

	// Trigger exhaustion -> disable.
	if _, err := attempt(s); err != nil {
		t.Fatal(err)
	}
	if !s.IsAdaptionDisabled() {
		t.Fatal("expected adaption disabled")
	}

	_, afterDisableKey, err := s.ForDefaultReuse(context.Background(), "body")
	if err != nil || afterDisableKey != baselineKey {
		t.Fatalf("after disable reuse key should match baseline: after=%s baseline=%s err=%v", afterDisableKey, baselineKey, err)
	}
}

func TestAdaptionRespectsTaskBudgetAndCancellation(t *testing.T) {
	var adaptionCalls, primaryCalls atomic.Int32
	adaption := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		adaptionCalls.Add(1)
		fmt.Fprint(w, failoverResponse)
	}))
	defer adaption.Close()

	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		fmt.Fprint(w, failoverResponse)
	}))
	defer primary.Close()

	s := NewSummarizerWithModel("primary-key", primary.URL, "primary-model")
	if err := s.ConfigureAdaption(config.AdaptionConfig{
		APIKey:  "test-adaption-key",
		BaseURL: adaption.URL + "/api/v1",
		Model:   "glm-5.3-flash",
	}); err != nil {
		t.Fatal(err)
	}
	s.SetAdmission(func(context.Context) (func(), error) { return nil, taskbudget.ErrExceeded })

	if _, err := s.call(context.Background(), "prompt", 100); !errors.Is(err, taskbudget.ErrExceeded) {
		t.Fatalf("expected taskbudget.ErrExceeded, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.call(ctx, "prompt", 100); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	if adaptionCalls.Load() != 0 || primaryCalls.Load() != 0 || s.IsAdaptionDisabled() {
		t.Fatalf("unexpected calls or disable: adaption=%d primary=%d disabled=%v", adaptionCalls.Load(), primaryCalls.Load(), s.IsAdaptionDisabled())
	}
}
