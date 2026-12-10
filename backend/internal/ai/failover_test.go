package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

const failoverResponse = `{"choices":[{"message":{"content":"ok"},"finish_reason":"stop"}]}`
const failoverRequest = `{"model":"primary-model","max_tokens":100,"messages":[{"role":"user","content":"hello"}]}`

func attempt(s *Summarizer) (string, error) {
	return s.doCall(context.Background(), []byte(failoverRequest), 100)
}

func fakeClock(s *Summarizer) *atomic.Int64 {
	now := &atomic.Int64{}
	now.Store(time.Now().UnixNano())
	s.resilience.now = func() time.Time { return time.Unix(0, now.Load()) }
	return now
}

func TestMultiKeyRotationConcurrent(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		fmt.Fprint(w, failoverResponse)
	}))
	defer srv.Close()
	s := NewSummarizer(" key-a, key-b, key-a, ,key-c ", srv.URL)
	for i := 0; i < 6; i++ {
		if _, err := attempt(s); err != nil {
			t.Fatal(err)
		}
	}
	for i, key := range seen {
		if key != "Bearer "+[]string{"key-a", "key-b", "key-c"}[i%3] {
			t.Fatalf("rotation %v", seen)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := attempt(s); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	counts := map[string]int{}
	for _, key := range seen {
		counts[key]++
	}
	for _, key := range []string{"key-a", "key-b", "key-c"} {
		if counts["Bearer "+key] != 22 {
			t.Fatalf("unbalanced rotation: %v", counts)
		}
	}
}

func TestKeyFailureRotatesSkipsCooldownAndRecovers(t *testing.T) {
	for _, status := range []int{429, 500, 503, 401, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var seen []string
			var bad atomic.Bool
			bad.Store(true)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := r.Header.Get("Authorization")
				seen = append(seen, key)
				if key == "Bearer bad" && bad.Load() {
					w.WriteHeader(status)
					return
				}
				fmt.Fprint(w, failoverResponse)
			}))
			defer srv.Close()
			s := NewSummarizer("bad,good", srv.URL)
			now := fakeClock(s)
			for i := 0; i < 3; i++ {
				if _, err := attempt(s); err != nil {
					t.Fatal(err)
				}
			}
			if strings.Join(seen, ",") != "Bearer bad,Bearer good,Bearer good,Bearer good" {
				t.Fatalf("requests %v", seen)
			}
			bad.Store(false)
			now.Add(int64(time.Minute))
			if _, err := attempt(s); err != nil {
				t.Fatal(err)
			}
			if seen[len(seen)-1] != "Bearer bad" {
				t.Fatalf("cooled key did not recover: %v", seen)
			}
		})
	}
}

func TestCircuitOpensAndHalfOpenHasOneProbe(t *testing.T) {
	var calls atomic.Int32
	var healthy atomic.Bool
	probeStarted, releaseProbe := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if !healthy.Load() {
			w.WriteHeader(503)
			return
		}
		if n == 4 {
			close(probeStarted)
			<-releaseProbe
		}
		fmt.Fprint(w, failoverResponse)
	}))
	defer srv.Close()
	s := NewSummarizer("a,b,c,d", srv.URL)
	now := fakeClock(s)
	if _, err := attempt(s); !isAvailabilityError(err) {
		t.Fatalf("want exhaustion, got %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("threshold calls=%d", calls.Load())
	}
	if _, err := attempt(s); !errors.Is(err, errCircuitOpen) {
		t.Fatalf("want circuit open: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatal("open circuit sent traffic")
	}
	healthy.Store(true)
	now.Add(int64(time.Minute))
	done := make(chan error, 1)
	go func() { _, err := attempt(s); done <- err }()
	<-probeStarted
	for i := 0; i < 10; i++ {
		if _, err := attempt(s); !errors.Is(err, errCircuitOpen) {
			t.Errorf("concurrent probe: %v", err)
		}
	}
	close(releaseProbe)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := attempt(s); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 5 {
		t.Fatalf("recovered calls=%d", calls.Load())
	}
}

func TestFailedHalfOpenProbeReopens(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(429) }))
	defer srv.Close()
	s := NewSummarizer("a,b,c,d", srv.URL)
	now := fakeClock(s)
	attempt(s)
	now.Add(int64(time.Minute))
	attempt(s)
	if calls.Load() != 4 {
		t.Fatalf("failed probe should reopen after one request, calls=%d", calls.Load())
	}
	if _, err := attempt(s); !errors.Is(err, errCircuitOpen) {
		t.Fatalf("got %v", err)
	}
}

func TestFallbackProtocolModelUsageAndAdmission(t *testing.T) {
	for _, protocol := range []string{"openai-compatible", "anthropic"} {
		t.Run(protocol, func(t *testing.T) {
			var calls atomic.Int32
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
			defer primary.Close()
			fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]any
				json.NewDecoder(r.Body).Decode(&payload)
				if payload["model"] != "backup-model" || payload["messages"] == nil {
					t.Errorf("bad fallback payload %v", payload)
				}
				if protocol == "anthropic" {
					if r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "backup-key" || r.Header.Get("Authorization") != "" {
						t.Error("bad native fallback routing")
					}
					fmt.Fprint(w, `{"type":"message","model":"backup-model","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5}}`)
				} else {
					if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer backup-key" {
						t.Error("bad compatible routing")
					}
					fmt.Fprint(w, failoverResponse)
				}
			}))
			defer fallback.Close()
			s := NewSummarizer("primary-key", primary.URL)
			if err := s.ConfigureFailover(config.FailoverConfig{Provider: protocol, BaseURL: fallback.URL + "/v1", APIKey: "backup-key", Model: "backup-model", FailureThreshold: 1}); err != nil {
				t.Fatal(err)
			}
			var active, admitted int
			s.SetAdmission(func(context.Context) (func(), error) {
				if active != 0 {
					t.Error("previous lease still held")
				}
				active++
				admitted++
				return func() { active-- }, nil
			})
			var records []aiusage.Record
			s.usageRecorder = func(r aiusage.Record) { records = append(records, r) }
			s = s.beginSummary("title", "article", "", "")
			if out, err := attempt(s); err != nil || out != "ok" {
				t.Fatalf("out=%q err=%v", out, err)
			}
			s.recordSummaryRequest(nil)
			if len(s.generation.Stages) != 1 || s.generation.Stages[0].Model != "backup-model" {
				t.Fatalf("wrong lineage %+v", s.generation)
			}
			if active != 0 || admitted != 2 || len(records) != 2 || records[1].Model != "backup-model" {
				t.Fatalf("active=%d admitted=%d records=%+v", active, admitted, records)
			}
			if _, err := attempt(s); err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 {
				t.Fatal("fallback did not skip open primary")
			}
		})
	}
}

func TestFailureDoesNotLeakKeysInLogs(t *testing.T) {
	for _, status := range []int{400, 401, 429, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			const secrets = "secret-primary-a secret-primary-b secret-backup-a secret-backup-b"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status); fmt.Fprint(w, secrets) }))
			defer srv.Close()
			s := NewSummarizer("secret-primary-a,secret-primary-b", srv.URL)
			if err := s.ConfigureFailover(config.FailoverConfig{Provider: "openai", BaseURL: srv.URL, APIKey: "secret-backup-a,secret-backup-b", Model: "backup"}); err != nil {
				t.Fatal(err)
			}
			_, err := attempt(s)
			if err == nil {
				t.Fatal("expected failure")
			}
			var output bytes.Buffer
			logger := log.New(&output, "", 0)
			logger.Printf("summary failed: %+v", err)
			for _, key := range strings.Fields(secrets) {
				if strings.Contains(output.String(), key) {
					t.Fatal("error log exposed API key")
				}
			}
		})
	}
}

func TestNetworkFailureSwitchesKey(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") == "Bearer broken" {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		fmt.Fprint(w, failoverResponse)
	}))
	defer srv.Close()
	s := NewSummarizer("broken,working", srv.URL)
	if _, err := attempt(s); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls %d", calls.Load())
	}
}

func TestFailoverDoesNotBypassQuotaOrCancellation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	s := NewSummarizer("a,b", srv.URL)
	if err := s.ConfigureFailover(config.FailoverConfig{Provider: "openai", BaseURL: srv.URL, APIKey: "c", Model: "backup"}); err != nil {
		t.Fatal(err)
	}
	s.SetAdmission(func(context.Context) (func(), error) { return nil, taskbudget.ErrExceeded })
	if _, err := s.call(context.Background(), "prompt", 100); !errors.Is(err, taskbudget.ErrExceeded) {
		t.Fatalf("quota error %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL, strings.NewReader(failoverRequest))
	if _, err := s.doAdmitted(req); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation %v", err)
	}
	if calls.Load() != 0 {
		t.Fatal("denied request sent upstream")
	}
}

func TestRoutedCopiesShareKeyCooldown(t *testing.T) {
	var badCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer bad" {
			badCalls.Add(1)
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, failoverResponse)
	}))
	defer srv.Close()
	s := NewSummarizer("original", "https://unused.invalid")
	s.SetArticleResolver(func(context.Context, int) (airouting.Target, error) {
		return airouting.Target{APIKey: "bad,good", BaseURL: srv.URL, Model: "routed"}, nil
	})
	for i := 0; i < 3; i++ {
		if _, err := attempt(s.forArticle(context.Background(), "article")); err != nil {
			t.Fatal(err)
		}
	}
	if badCalls.Load() != 1 {
		t.Fatalf("cooldown reset across copies: %d", badCalls.Load())
	}
}

func TestStreamingFallbackAndNoReplayAfterDelta(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	var fallbackCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"backup\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer backup.Close()
	s := NewSummarizer("primary", primary.URL)
	s.ConfigureFailover(config.FailoverConfig{Provider: "openai", BaseURL: backup.URL, APIKey: "backup", Model: "backup-model"})
	now := fakeClock(s)
	var deltas strings.Builder
	out, err := s.callStream(context.Background(), "hello", 100, func(d string) { deltas.WriteString(d) })
	if err != nil || out != "backup" || deltas.String() != "backup" {
		t.Fatalf("%q %v", out, err)
	}
	fail.Store(false)
	now.Add(int64(time.Minute))
	deltas.Reset()
	out, err = s.callStream(context.Background(), "hello", 100, func(d string) { deltas.WriteString(d) })
	if err == nil || out != "partial" || fallbackCalls.Load() != 1 {
		t.Fatalf("unexpected replay: %q %v count=%d", out, err, fallbackCalls.Load())
	}
}

func TestSingleKeyWithoutFallbackKeepsTransportBehavior(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(503)
		fmt.Fprint(w, "single-secret")
	}))
	defer srv.Close()
	s := NewSummarizer("single-secret", srv.URL)
	for i := 0; i < 4; i++ {
		_, err := attempt(s)
		if err == nil || strings.Contains(err.Error(), "single-secret") {
			t.Fatalf("unsafe error %v", err)
		}
	}
	if calls.Load() != 4 {
		t.Fatal("unconfigured single key was cooled or circuit opened")
	}
}

func TestStaleSuccessCannotCloseNewlyOpenedCircuit(t *testing.T) {
	p := &providerState{keys: []string{"a", "b"}, cooling: make([]time.Time, 2)}
	c := config.FailoverConfig{FailureThreshold: 1, Cooldown: time.Minute, KeyCooldown: time.Minute}
	now := time.Now()
	k, epoch, _ := p.acquire(now, nil)
	p.finish(k, epoch, now, c, true, true, false)
	p.finish(1, epoch, now, c, false, false, true)
	if _, _, err := p.acquire(now, nil); !errors.Is(err, errCircuitOpen) {
		t.Fatalf("stale response closed circuit: %v", err)
	}
}

func TestFallbackRotatesItsOwnKeys(t *testing.T) {
	var primaryCalls, badBackupCalls, goodBackupCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		w.WriteHeader(429)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer backup-bad":
			badBackupCalls.Add(1)
			w.WriteHeader(401)
		case "Bearer backup-good":
			goodBackupCalls.Add(1)
			fmt.Fprint(w, failoverResponse)
		default:
			t.Error("primary credential leaked to fallback")
			w.WriteHeader(400)
		}
	}))
	defer backup.Close()
	s := NewSummarizer("primary", primary.URL)
	if err := s.ConfigureFailover(config.FailoverConfig{Provider: "openai", BaseURL: backup.URL, APIKey: "backup-bad,backup-good", Model: "backup"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := attempt(s); err != nil {
			t.Fatal(err)
		}
	}
	if primaryCalls.Load() != 1 || badBackupCalls.Load() != 1 || goodBackupCalls.Load() != 2 {
		t.Fatal("fallback key cooldown was not retained")
	}
}

func TestContentFilterHTTP400FailsOverWithoutTrippingPrimaryBreaker(t *testing.T) {
	var primaryCalls, backupCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := primaryCalls.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"contentFilter":[{"level":1,"role":"user"}],"error":{"code":"1301","message":"sensitive"}}`)
			return
		}
		fmt.Fprint(w, failoverResponse)
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupCalls.Add(1)
		fmt.Fprint(w, failoverResponse)
	}))
	defer backup.Close()

	s := NewSummarizer("primary-a,primary-b", primary.URL)
	if err := s.ConfigureFailover(config.FailoverConfig{Provider: "openai", BaseURL: backup.URL, APIKey: "backup-key", Model: "backup", FailureThreshold: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := attempt(s); err != nil {
		t.Fatalf("expected fallback to succeed on primary content filter: %v", err)
	}
	// Primary should not rotate to second key on content filter, and backup should handle it.
	if primaryCalls.Load() != 1 || backupCalls.Load() != 1 {
		t.Fatalf("primary=%d backup=%d want 1, 1", primaryCalls.Load(), backupCalls.Load())
	}
	// Next benign request must still hit primary (breaker was not tripped).
	if _, err := attempt(s); err != nil {
		t.Fatalf("subsequent primary call failed: %v", err)
	}
	if primaryCalls.Load() != 2 {
		t.Fatalf("primaryCalls=%d want 2 (breaker must stay closed)", primaryCalls.Load())
	}
}

func TestAllNetworkFailuresOpenCircuit(t *testing.T) {
	for _, protocol := range []string{"openai", "anthropic"} {
		t.Run(protocol, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					conn.Close()
				}
			}))
			defer srv.Close()
			s := NewSummarizer("a,b,c,d", srv.URL)
			s.providerProtocol = protocol
			if _, err := attempt(s); !isAvailabilityError(err) {
				t.Fatalf("not exhausted: %v", err)
			} else if isTransientNetErr(err) {
				t.Fatal("exhausted keys must not enter the outer vision retry loop")
			}
			if _, err := attempt(s); !errors.Is(err, errCircuitOpen) {
				t.Fatalf("not open: %v", err)
			}
			if calls.Load() != 3 {
				t.Fatalf("network failures did not trip breaker at threshold: %d", calls.Load())
			}
		})
	}
}

func TestTerminalBadRequestDoesNotFallback(t *testing.T) {
	var backupCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(400) }))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { backupCalls.Add(1) }))
	defer backup.Close()
	s := NewSummarizer("a,b", primary.URL)
	s.ConfigureFailover(config.FailoverConfig{Provider: "openai", BaseURL: backup.URL, APIKey: "backup", Model: "backup"})
	if _, err := attempt(s); err == nil {
		t.Fatal("bad request should fail")
	}
	if backupCalls.Load() != 0 {
		t.Fatal("invalid request was retried against fallback")
	}
}

func TestPersonalClientDoesNotInheritPlatformFallback(t *testing.T) {
	var backupCalls atomic.Int32
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { backupCalls.Add(1) }))
	defer backup.Close()
	t.Setenv("AI_FALLBACK_PROVIDER", "openai")
	t.Setenv("AI_FALLBACK_BASE_URL", backup.URL)
	t.Setenv("AI_FALLBACK_API_KEY", "platform-secret")
	t.Setenv("AI_FALLBACK_MODEL", "backup")
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429) }))
	defer primary.Close()
	personal := NewSummarizer("personal-a,personal-b", primary.URL)
	if _, err := attempt(personal); err == nil {
		t.Fatal("personal request should fail")
	}
	if backupCalls.Load() != 0 {
		t.Fatal("personal client used platform fallback")
	}
}

func TestFallbackExhaustionDoesNotRepeatOuterRetryLoop(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer srv.Close()
	s := NewSummarizer("a,b", srv.URL)
	s.ConfigureFailover(config.FailoverConfig{Provider: "openai", BaseURL: srv.URL, APIKey: "c,d", Model: "backup"})
	if _, err := s.call(context.Background(), "hello", 100); !isAvailabilityError(err) {
		t.Fatalf("got %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("retry cycle repeated: %d", calls.Load())
	}
}

func TestCompletionErrorsRedactIndividualFallbackKeys(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"choices":[{"message":{"content":""},"finish_reason":"backup-key-b"}]}`)
	}))
	defer backup.Close()
	s := NewSummarizer("a,b", primary.URL)
	s.ConfigureFailover(config.FailoverConfig{Provider: "openai", BaseURL: backup.URL, APIKey: "backup-key-a,backup-key-b", Model: "backup"})
	_, err := attempt(s)
	if err == nil || strings.Contains(err.Error(), "backup-key-b") || !isCompletionError(err) {
		t.Fatalf("unsafe or misclassified completion error: %v", err)
	}
}

func TestSameProviderAliasesCannotBypassOpenCircuit(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer srv.Close()
	s := NewSummarizer("key", srv.URL)
	s.ConfigureFailover(config.FailoverConfig{Provider: "openai", BaseURL: srv.URL + "/", APIKey: " key , key ", Model: "other-model", FailureThreshold: 1})
	if _, err := attempt(s); !errors.Is(err, errCircuitOpen) {
		t.Fatalf("got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatal("protocol alias or model change bypassed provider circuit")
	}
}

// Compile-time reminder that providerBody retains the streaming body contract.
var _ io.ReadCloser = (*providerBody)(nil)
