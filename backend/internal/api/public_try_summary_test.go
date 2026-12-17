package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/gin-gonic/gin"
)

type stubPublicFetcher struct {
	result rss.ContentResult
	err    error
	calls  atomic.Int32
}

func (s *stubPublicFetcher) FetchContentWithMetadata(ctx context.Context, rawURL string) (rss.ContentResult, error) {
	s.calls.Add(1)
	return s.result, s.err
}

type stubPublicSummarizer struct {
	brief    string
	detailed string
	err      error
	calls    atomic.Int32
}

func (s *stubPublicSummarizer) Summarize(ctx context.Context, article *model.Article) (string, string, error) {
	s.calls.Add(1)
	return s.brief, s.detailed, s.err
}

type memoryAttemptStore struct {
	mu     sync.Mutex
	counts map[string]int
}

func (m *memoryAttemptStore) Allow(_ context.Context, key string, limit int, _ time.Duration) (bool, time.Duration, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.counts == nil {
		m.counts = make(map[string]int)
	}
	if m.counts[key] >= limit {
		return false, time.Hour, nil
	}
	m.counts[key]++
	return true, 0, nil
}

func TestValidatePublicTryURL(t *testing.T) {
	valid := []string{
		"https://lilianweng.github.io/posts/2023-06-23-agent/",
		"http://paulgraham.com/read.html#top",
	}
	for _, raw := range valid {
		canonical, host, ok := validatePublicTryURL(raw)
		if !ok || canonical == "" || host == "" || strings.Contains(canonical, "#") {
			t.Fatalf("expected valid URL for %q, got canonical=%q host=%q ok=%v", raw, canonical, host, ok)
		}
	}

	invalid := []string{
		"",
		"javascript:alert(1)",
		"ftp://example.com/a",
		"http://localhost:8080/secret",
		"http://127.0.0.1/admin",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/internal",
		"http://[::1]/",
		"https://user:pass@example.com/post",
		"https://service.internal/post",
		"https://singlelabel/post",
		"//example.com/post",
	}
	for _, raw := range invalid {
		if _, _, ok := validatePublicTryURL(raw); ok {
			t.Fatalf("expected invalid URL for %q", raw)
		}
	}
}

func TestPublicTrySummarySuccessCacheAndRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	fetcher := &stubPublicFetcher{
		result: rss.ContentResult{
			Title:   "LLM Powered Autonomous Agents",
			Content: strings.Repeat("Building agents with LLM as core controller involves planning, memory, and tool use. ", 8),
		},
	}
	summarizer := &stubPublicSummarizer{
		brief:    "核心结论：LLM Agent 由规划、记忆与工具调用三大模块组成。",
		detailed: "- 规划：任务拆解与反思\n- 记忆：短期上下文与长期向量检索\n- 工具：外部 API 扩展能力边界",
	}
	store := &memoryAttemptStore{}
	handler := NewPublicTrySummaryHandler(fetcher, summarizer, store, "test-secret")
	handler.ipDaily = 2

	router := gin.New()
	router.POST("/api/public/try-summary", handler.Handle)

	call := func(rawURL string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"url": rawURL})
		req := httptest.NewRequest(http.MethodPost, "/api/public/try-summary", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.10:12345"
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// 1st call: fetches & summarizes
	w1 := call("https://lilianweng.github.io/posts/2023-06-23-agent/#section")
	if w1.Code != http.StatusOK {
		t.Fatalf("first call status=%d body=%s", w1.Code, w1.Body.String())
	}
	var res1 PublicTrySummaryResult
	if err := json.Unmarshal(w1.Body.Bytes(), &res1); err != nil {
		t.Fatal(err)
	}
	if res1.Cached || res1.Title != "LLM Powered Autonomous Agents" || res1.SourceHost != "lilianweng.github.io" {
		t.Fatalf("unexpected res1: %+v", res1)
	}

	// 2nd call to same URL (without fragment): hits cache, does NOT re-call fetcher/summarizer or consume rate limit
	w2 := call("https://lilianweng.github.io/posts/2023-06-23-agent/")
	if w2.Code != http.StatusOK {
		t.Fatalf("second cached call status=%d", w2.Code)
	}
	var res2 PublicTrySummaryResult
	if err := json.Unmarshal(w2.Body.Bytes(), &res2); err != nil {
		t.Fatal(err)
	}
	if !res2.Cached {
		t.Fatalf("expected cached=true on second call")
	}
	if fetcher.calls.Load() != 1 || summarizer.calls.Load() != 1 {
		t.Fatalf("expected 1 fetch and 1 summarize, got fetch=%d sum=%d", fetcher.calls.Load(), summarizer.calls.Load())
	}

	// 2nd uncached URL succeeds (consumes 2/2 daily IP quota)
	w3 := call("https://simonwillison.net/2026/Dec/1/example/")
	if w3.Code != http.StatusOK {
		t.Fatalf("third call status=%d body=%s", w3.Code, w3.Body.String())
	}

	// 3rd uncached URL hits IP daily limit (429)
	w4 := call("https://paulgraham.com/read.html")
	if w4.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 3rd uncached URL, got %d body=%s", w4.Code, w4.Body.String())
	}
}

func TestPublicTrySummaryRejectsShortContentAndFetchErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	shortHandler := NewPublicTrySummaryHandler(
		&stubPublicFetcher{result: rss.ContentResult{Title: "Too short", Content: "hello"}},
		&stubPublicSummarizer{},
		&memoryAttemptStore{},
		"secret",
	)
	router.POST("/short", shortHandler.Handle)

	errHandler := NewPublicTrySummaryHandler(
		&stubPublicFetcher{err: errors.New("403 forbidden")},
		&stubPublicSummarizer{},
		&memoryAttemptStore{},
		"secret",
	)
	router.POST("/err", errHandler.Handle)

	for _, path := range []string{"/short", "/err"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"url":"https://example.com/post"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: expected 422, got %d body=%s", path, w.Code, w.Body.String())
		}
	}
}

func TestPublicTrySummaryLookupCached(t *testing.T) {
	now := time.Date(2026, 12, 17, 4, 0, 0, 0, time.UTC)
	h := NewPublicTrySummaryHandler(
		&stubPublicFetcher{},
		&stubPublicSummarizer{},
		&memoryAttemptStore{},
		"secret",
	)
	h.now = func() time.Time { return now }
	h.putCached("https://example.com/deep-post", PublicTrySummaryResult{
		URL:            "https://example.com/deep-post",
		Title:          "Deep Post",
		SummaryBrief:   "核心要点",
		SummaryDetails: "详细要点",
	})

	got, ok := h.LookupCached("https://EXAMPLE.com/deep-post#section-2")
	if !ok {
		t.Fatalf("expected LookupCached to hit canonicalized URL")
	}
	if !got.Cached || got.SummaryBrief != "核心要点" || got.SummaryDetails != "详细要点" {
		t.Fatalf("unexpected cached lookup result: %+v", got)
	}

	if _, ok := h.LookupCached("http://127.0.0.1/private"); ok {
		t.Fatalf("expected LookupCached to reject non-public URL")
	}

	now = now.Add(publicTryCacheTTL + time.Minute)
	if _, ok := h.LookupCached("https://example.com/deep-post"); ok {
		t.Fatalf("expected LookupCached to miss after TTL expiry")
	}
}
