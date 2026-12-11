package zaiquota

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/airouting"
)

type stubRouting struct {
	mu   sync.Mutex
	cred airouting.ProviderCredential
	err  error
}

func (s *stubRouting) ProviderCredential(_ context.Context, _ string) (airouting.ProviderCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cred, s.err
}

func (s *stubRouting) Set(cred airouting.ProviderCredential) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cred = cred
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestMaskKeyAndKeyID(t *testing.T) {
	if got := MaskKey("abcd12345678wxyz"); got != "abcd...wxyz" {
		t.Fatalf("MaskKey(>=12) = %q, want abcd...wxyz", got)
	}
	if got := MaskKey("12345678"); got != "***5678" {
		t.Fatalf("MaskKey(8) = %q, want ***5678", got)
	}
	if got := MaskKey("1234"); got != "***" {
		t.Fatalf("MaskKey(4) = %q, want ***", got)
	}

	sum := sha256.Sum256([]byte("https://api.z.ai:secret-key-12345"))
	wantID := hex.EncodeToString(sum[:])[:8]
	if got := KeyID(OriginGlobal, "secret-key-12345"); got != wantID {
		t.Fatalf("KeyID = %q, want %q", got, wantID)
	}
}

func TestParseQuotaResponse_TokensAndMCP(t *testing.T) {
	now := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	weeklyReset := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC).UnixMilli()
	fiveHourReset := now.Add(4*time.Hour + 30*time.Minute).UnixMilli()
	mcpReset := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()

	// Intentionally put limits in reverse order to prove matching never uses array index.
	payload := map[string]any{
		"code":    200,
		"msg":     "操作成功",
		"success": true,
		"data": map[string]any{
			"level": "pro",
			"limits": []any{
				map[string]any{
					"type":          "TIME_LIMIT",
					"unit":          5,
					"number":        1,
					"percentage":    5,
					"usage":         1000,
					"currentValue":  50,
					"remaining":     950,
					"nextResetTime": mcpReset,
					"usageDetails": []any{
						map[string]any{"modelCode": "web-reader", "usage": 50},
						map[string]any{"modelCode": "search-prime", "usage": 0},
					},
				},
				map[string]any{
					"type":          "TOKENS_LIMIT",
					"unit":          3,
					"number":        5,
					"percentage":    18,
					"nextResetTime": fiveHourReset,
				},
				map[string]any{
					"type":          "TOKENS_LIMIT",
					"unit":          6,
					"number":        1,
					"percentage":    42,
					"usage":         40000000,
					"currentValue":  16800000,
					"remaining":     23200000,
					"nextResetTime": weeklyReset,
				},
			},
		},
	}
	raw, _ := json.Marshal(payload)

	got := ParseQuotaResponse(KeyQuota{ID: "a1b2c3d4", MaskedKey: "abcd...wxyz", Origin: OriginGlobal}, 200, raw, "abcd1234wxyz", now)
	if got.Status != StatusOK || got.Error != "" {
		t.Fatalf("unexpected status=%q error=%q", got.Status, got.Error)
	}
	if got.PlanLevel != "pro" {
		t.Fatalf("plan_level = %q, want pro", got.PlanLevel)
	}
	if got.Weekly == nil || got.Weekly.Percentage != 42 || got.Weekly.Usage == nil || *got.Weekly.Usage != 40000000 || got.Weekly.NextResetAt != "2026-12-17T00:00:00Z" {
		t.Fatalf("unexpected weekly: %+v", got.Weekly)
	}
	if got.FiveHour == nil || got.FiveHour.Percentage != 18 || got.FiveHour.Usage != nil || got.FiveHour.NextResetAt != "2026-12-11T07:30:00Z" {
		t.Fatalf("unexpected five_hour: %+v", got.FiveHour)
	}
	if got.MCPMonthly == nil || got.MCPMonthly.Percentage != 5 || len(got.MCPMonthly.Details) != 2 || got.MCPMonthly.Details[0].ModelCode != "web-reader" || got.MCPMonthly.Details[0].Usage != 50 {
		t.Fatalf("unexpected mcp_monthly: %+v", got.MCPMonthly)
	}
}

func TestParseQuotaResponse_CreditLimitAndFiveHourResetGuard(t *testing.T) {
	now := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	tooFarReset := now.Add(5*time.Hour + 2*time.Minute).UnixMilli()

	body := `{
		"code": 200,
		"success": true,
		"data": {
			"packageName": "max-credit",
			"limits": [
				{"type": "CREDIT_LIMIT", "unit": 6, "number": 1, "percentage": 73.4},
				{"type": "CREDIT_LIMIT", "unit": 3, "number": 5, "percentage": 25, "nextResetTime": ` + jsonInt(tooFarReset) + `},
				{"type": "UNKNOWN_LIMIT", "unit": 9, "number": 9, "percentage": 99}
			]
		}
	}`

	got := ParseQuotaResponse(KeyQuota{}, 200, []byte(body), "raw-key", now)
	if got.Status != StatusOK {
		t.Fatalf("status = %q, want ok", got.Status)
	}
	if got.PlanLevel != "max-credit" {
		t.Fatalf("plan_level = %q, want max-credit", got.PlanLevel)
	}
	if got.Weekly == nil || got.Weekly.Percentage != 73 {
		t.Fatalf("weekly = %+v, want percentage 73", got.Weekly)
	}
	if got.FiveHour == nil || got.FiveHour.Percentage != 25 || got.FiveHour.NextResetAt != "" {
		t.Fatalf("five_hour = %+v, want percentage 25 with omitted next_reset_at", got.FiveHour)
	}
}

func TestParseQuotaResponse_EdgeStatusesAndSanitization(t *testing.T) {
	now := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)

	t.Run("empty limits -> unavailable", func(t *testing.T) {
		body := `{"code":200,"success":true,"data":{"level":"team","limits":[]}}`
		got := ParseQuotaResponse(KeyQuota{}, 200, []byte(body), "k", now)
		if got.Status != StatusUnavailable {
			t.Fatalf("status = %q, want unavailable", got.Status)
		}
		if got.Weekly != nil || got.FiveHour != nil || got.MCPMonthly != nil {
			t.Fatalf("expected all windows nil, got %+v", got)
		}
	})

	t.Run("PAYG coding plan missing -> no_coding_plan", func(t *testing.T) {
		body := `{"code":500,"success":false,"msg":"当前用户不存在coding plan"}`
		got := ParseQuotaResponse(KeyQuota{}, 200, []byte(body), "k", now)
		if got.Status != StatusNoCodingPlan || got.Error != "" {
			t.Fatalf("got status=%q err=%q, want no_coding_plan", got.Status, got.Error)
		}
		// Also when returned with HTTP 500.
		got500 := ParseQuotaResponse(KeyQuota{}, 500, []byte(body), "k", now)
		if got500.Status != StatusNoCodingPlan {
			t.Fatalf("HTTP 500 PAYG got status=%q, want no_coding_plan", got500.Status)
		}
	})

	t.Run("upstream error message redacts raw API key", func(t *testing.T) {
		secret := "super-secret-zai-key-9999"
		body := `{"code":401,"success":false,"msg":"invalid token: ` + secret + `\nplease retry"}`
		got := ParseQuotaResponse(KeyQuota{}, 200, []byte(body), secret, now)
		if got.Status != StatusError {
			t.Fatalf("status = %q, want error", got.Status)
		}
		if strings.Contains(got.Error, secret) {
			t.Fatalf("raw key leaked in error: %q", got.Error)
		}
		if strings.Contains(got.Error, "\n") {
			t.Fatalf("newline not sanitized in error: %q", got.Error)
		}
	})

	t.Run("non-200 HTTP status sanitized", func(t *testing.T) {
		got := ParseQuotaResponse(KeyQuota{}, 502, []byte("<html>secret-leak</html>"), "secret-leak", now)
		if got.Status != StatusError || got.Error != "Z.AI 配额接口返回 HTTP 502" {
			t.Fatalf("got status=%q err=%q", got.Status, got.Error)
		}
	})
}

func TestKeyDiscoveryAndDeduplication(t *testing.T) {
	routing := &stubRouting{
		cred: airouting.ProviderCredential{
			Provider:     "zai",
			Endpoint:     "coding",
			EndpointName: "Z.AI Coding Plan",
			BaseURL:      "https://api.z.ai/api/coding/paas/v4",
			APIKey:       "shared-key-11112222,routing-only-33334444",
			Revision:     7,
		},
	}
	env := EnvConfig{
		ClaudeAPIKey:    "shared-key-11112222,env-only-55556666",
		ClaudeBaseURL:   "https://api.z.ai/api/coding/paas/v4",
		FailoverAPIKey:  "shared-key-11112222,china-key-77778888",
		FailoverBaseURL: "https://open.bigmodel.cn/api/paas/v4",
		ReaderAPIKey:    "shared-key-11112222",
		ReaderMCPURL:    "https://api.z.ai/api/mcp/web_reader/mcp",
	}

	keys, rev := discoverKeys(context.Background(), routing, env)
	if rev != 7 {
		t.Fatalf("rev = %d, want 7", rev)
	}
	// Expect 5 distinct (origin, key) pairs:
	// 1. (api.z.ai, shared-key-11112222) -> merged sources: AI 路由, 主环境变量, Web Reader
	// 2. (api.z.ai, routing-only-33334444)
	// 3. (api.z.ai, env-only-55556666)
	// 4. (open.bigmodel.cn, shared-key-11112222) -> different origin!
	// 5. (open.bigmodel.cn, china-key-77778888)
	if len(keys) != 5 {
		t.Fatalf("len(keys) = %d, want 5: %+v", len(keys), keys)
	}
	if len(keys[0].Sources) != 3 {
		t.Fatalf("keys[0].Sources = %v, want 3 merged sources", keys[0].Sources)
	}
	if keys[0].EndpointLabel != "Z.AI Coding Plan (api.z.ai)" {
		t.Fatalf("keys[0].EndpointLabel = %q", keys[0].EndpointLabel)
	}
	if keys[3].Origin != OriginChina || keys[3].ID == keys[0].ID {
		t.Fatalf("same key on different origins must have distinct IDs: %+v vs %+v", keys[0], keys[3])
	}

	// Non-Z.AI URLs should be ignored.
	nonZAI, _ := discoverKeys(context.Background(), nil, EnvConfig{
		ClaudeAPIKey:    "sk-ant-1234567890",
		ClaudeBaseURL:   "https://api.anthropic.com",
		FailoverAPIKey:  "sk-openai-1234567890",
		FailoverBaseURL: "https://api.openai.com/v1",
	})
	if len(nonZAI) != 0 {
		t.Fatalf("expected 0 keys for non-Z.AI URLs, got %d", len(nonZAI))
	}
}

func TestServiceCachingRefreshRevisionAndCoalescing(t *testing.T) {
	var upstreamCalls atomic.Int32
	gate := make(chan struct{})
	var useGate atomic.Bool

	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != quotaLimitPath {
				t.Errorf("unexpected path: %s", r.URL.Path)
			}
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				t.Errorf("missing bearer auth header")
			}
			if useGate.Load() {
				<-gate
			}
			n := upstreamCalls.Add(1)
			body := `{"code":200,"success":true,"data":{"level":"pro","limits":[{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":` + jsonInt(int64(n*10)) + `}]}}`
			return jsonHTTPResponse(200, body), nil
		}),
	}

	now := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	routing := &stubRouting{
		cred: airouting.ProviderCredential{
			Provider:     "zai",
			Endpoint:     "coding",
			EndpointName: "Z.AI Coding Plan",
			BaseURL:      "https://api.z.ai/api/coding/paas/v4",
			APIKey:       "test-zai-key-12345678",
			Revision:     1,
		},
	}

	svc := NewService(routing, EnvConfig{}).WithHTTPClient(hc).WithClock(clock).WithTTL(120 * time.Second)

	// 1. Cold fetch -> cached: false, 1 upstream call.
	snap1, err := svc.GetQuota(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if snap1.Cached || snap1.CacheTTLSeconds != 120 || len(snap1.Keys) != 1 || snap1.Keys[0].Weekly.Percentage != 10 {
		t.Fatalf("unexpected snap1: %+v", snap1)
	}
	if upstreamCalls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", upstreamCalls.Load())
	}

	// 2. Second fetch within TTL -> cached: true, still 1 upstream call.
	advance(30 * time.Second)
	snap2, err := svc.GetQuota(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !snap2.Cached || snap2.Keys[0].Weekly.Percentage != 10 {
		t.Fatalf("expected cached snap2: %+v", snap2)
	}
	if upstreamCalls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", upstreamCalls.Load())
	}

	// 3. Force refresh -> bypasses cache, 2 upstream calls.
	snap3, err := svc.GetQuota(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if snap3.Cached || snap3.Keys[0].Weekly.Percentage != 20 {
		t.Fatalf("expected fresh snap3: %+v", snap3)
	}
	if upstreamCalls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", upstreamCalls.Load())
	}

	// 4. Config revision change within TTL -> invalidates cache automatically, 3 upstream calls.
	routing.Set(airouting.ProviderCredential{
		Provider:     "zai",
		Endpoint:     "coding",
		EndpointName: "Z.AI Coding Plan",
		BaseURL:      "https://api.z.ai/api/coding/paas/v4",
		APIKey:       "test-zai-key-12345678",
		Revision:     2,
	})
	snap4, err := svc.GetQuota(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if snap4.Cached || snap4.Keys[0].Weekly.Percentage != 30 {
		t.Fatalf("expected revision-invalidated snap4: %+v", snap4)
	}
	if upstreamCalls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", upstreamCalls.Load())
	}

	// 5. TTL expiry + in-flight coalescing: 5 concurrent callers share 1 upstream call.
	advance(121 * time.Second)
	useGate.Store(true)
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.GetQuota(context.Background(), false)
			if err != nil {
				errs <- err
			}
		}()
	}
	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("coalesced fetch error: %v", err)
	}
	if upstreamCalls.Load() != 4 {
		t.Fatalf("calls after 5 coalesced callers = %d, want 4", upstreamCalls.Load())
	}
}

func TestServiceEmptyKeysSerializesAsEmptyArray(t *testing.T) {
	svc := NewService(nil, EnvConfig{})
	snap, err := svc.GetQuota(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"keys":[]`) {
		t.Fatalf("expected empty JSON array for keys, got %s", raw)
	}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
