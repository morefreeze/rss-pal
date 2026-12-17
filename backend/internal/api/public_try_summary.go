package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/rss"
	"github.com/gin-gonic/gin"
)

const (
	publicTryMaxBodyBytes       = 4 << 10
	publicTryMaxURLLength       = 2048
	publicTryMinContentRunes    = 120
	publicTryMaxContentRunes    = 24000
	publicTryFetchTimeout       = 18 * time.Second
	publicTryTotalTimeout       = 50 * time.Second
	publicTryCacheTTL           = 6 * time.Hour
	publicTryCacheMaxEntries    = 256
	publicTryDefaultIPDaily     = 3
	publicTryDefaultGlobalDaily = 120
	publicTryDefaultConcurrency = 2
)

type PublicContentFetcher interface {
	FetchContentWithMetadata(ctx context.Context, rawURL string) (rss.ContentResult, error)
}

type PublicArticleSummarizer interface {
	Summarize(ctx context.Context, article *model.Article) (brief, detailed string, err error)
}

type PublicTrySummaryResult struct {
	URL            string `json:"url"`
	Title          string `json:"title"`
	SourceHost     string `json:"source_host"`
	SummaryBrief   string `json:"summary_brief"`
	SummaryDetails string `json:"summary_detailed"`
	WordCount      int    `json:"word_count"`
	ReadingMinutes int    `json:"reading_minutes"`
	Cached         bool   `json:"cached"`
}

type publicTryCacheEntry struct {
	result    PublicTrySummaryResult
	expiresAt time.Time
}

type publicTryInflight struct {
	done   chan struct{}
	result PublicTrySummaryResult
	err    error
	status int
	msg    string
}

type PublicTrySummaryHandler struct {
	fetcher     PublicContentFetcher
	summarizer  PublicArticleSummarizer
	limiter     AuthAttemptStore
	secret      []byte
	now         func() time.Time
	ipDaily     int
	globalDaily int
	slots       chan struct{}

	mu       sync.Mutex
	cache    map[string]publicTryCacheEntry
	inflight map[string]*publicTryInflight
}

func NewPublicTrySummaryHandler(
	fetcher PublicContentFetcher,
	summarizer PublicArticleSummarizer,
	limiter AuthAttemptStore,
	secret string,
) *PublicTrySummaryHandler {
	return &PublicTrySummaryHandler{
		fetcher:     fetcher,
		summarizer:  summarizer,
		limiter:     limiter,
		secret:      []byte(secret),
		now:         time.Now,
		ipDaily:     publicTryDefaultIPDaily,
		globalDaily: publicTryDefaultGlobalDaily,
		slots:       make(chan struct{}, publicTryDefaultConcurrency),
		cache:       make(map[string]publicTryCacheEntry),
		inflight:    make(map[string]*publicTryInflight),
	}
}

func validatePublicTryURL(raw string) (canonical string, host string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > publicTryMaxURLLength || strings.HasPrefix(trimmed, "//") {
		return "", "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed == nil {
		return "", "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", false
	}
	if parsed.User != nil {
		return "", "", false
	}
	hostname := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if hostname == "" || hostname == "localhost" || strings.HasSuffix(hostname, ".localhost") || !strings.Contains(hostname, ".") {
		return "", "", false
	}
	if strings.HasSuffix(hostname, ".local") || strings.HasSuffix(hostname, ".internal") || strings.HasSuffix(hostname, ".arpa") {
		return "", "", false
	}
	if _, err := netip.ParseAddr(hostname); err == nil {
		return "", "", false
	}
	parsed.Fragment = ""
	parsed.Scheme = scheme
	parsed.Host = strings.ToLower(parsed.Host)
	return parsed.String(), hostname, true
}

func (h *PublicTrySummaryHandler) getCached(key string) (PublicTrySummaryResult, bool) {
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.cache[key]
	if !ok {
		return PublicTrySummaryResult{}, false
	}
	if !now.Before(entry.expiresAt) {
		delete(h.cache, key)
		return PublicTrySummaryResult{}, false
	}
	res := entry.result
	res.Cached = true
	return res, true
}

// LookupCached returns a fresh cached try-summary for rawURL without triggering
// any network or AI calls. Used when a visitor signs up right after trying an
// article on the landing page so their saved clip immediately includes it.
func (h *PublicTrySummaryHandler) LookupCached(rawURL string) (PublicTrySummaryResult, bool) {
	canonical, _, ok := validatePublicTryURL(rawURL)
	if !ok {
		return PublicTrySummaryResult{}, false
	}
	return h.getCached(canonical)
}

func (h *PublicTrySummaryHandler) putCached(key string, res PublicTrySummaryResult) {
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.cache) >= publicTryCacheMaxEntries {
		var oldestKey string
		var oldestExp time.Time
		for k, v := range h.cache {
			if !now.Before(v.expiresAt) {
				delete(h.cache, k)
				continue
			}
			if oldestKey == "" || v.expiresAt.Before(oldestExp) {
				oldestKey = k
				oldestExp = v.expiresAt
			}
		}
		if len(h.cache) >= publicTryCacheMaxEntries && oldestKey != "" {
			delete(h.cache, oldestKey)
		}
	}
	stored := res
	stored.Cached = false
	h.cache[key] = publicTryCacheEntry{
		result:    stored,
		expiresAt: now.Add(publicTryCacheTTL),
	}
}

func (h *PublicTrySummaryHandler) allowRate(ctx context.Context, scope, value string, limit int, window time.Duration) (bool, time.Duration, error) {
	if h.limiter == nil {
		return true, 0, nil
	}
	mac := hmac.New(sha256.New, h.secret)
	_, _ = mac.Write([]byte(scope + "\x00" + value))
	checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return h.limiter.Allow(checkCtx, hex.EncodeToString(mac.Sum(nil)), limit, window)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx]
		}
		count++
	}
	return s
}

func estimatePublicReadingStats(content string) (wordCount int, readingMinutes int) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return 0, 1
	}
	nonSpace := 0
	for _, r := range trimmed {
		if r != ' ' && r != '\n' && r != '\t' && r != '\r' {
			nonSpace++
		}
	}
	mins := int(math.Ceil(float64(nonSpace) / 450.0))
	if mins < 1 {
		mins = 1
	}
	return nonSpace, mins
}

func (h *PublicTrySummaryHandler) Handle(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.fetcher == nil || h.summarizer == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "试读服务暂时不可用"})
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, publicTryMaxBodyBytes))
	if err != nil {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "请求内容过大"})
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请输入合法的文章链接"})
		return
	}

	canonicalURL, host, ok := validatePublicTryURL(req.URL)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅支持公开可访问的 http / https 文章网址"})
		return
	}

	if cached, hit := h.getCached(canonicalURL); hit {
		c.JSON(http.StatusOK, cached)
		return
	}

	// Join an in-flight generation for the exact same URL without spending extra LLM budget.
	h.mu.Lock()
	if flight, exists := h.inflight[canonicalURL]; exists {
		h.mu.Unlock()
		select {
		case <-flight.done:
			if flight.err != nil {
				c.JSON(flight.status, gin.H{"error": flight.msg})
				return
			}
			res := flight.result
			res.Cached = true
			c.JSON(http.StatusOK, res)
			return
		case <-c.Request.Context().Done():
			c.Status(http.StatusRequestTimeout)
			return
		}
	}
	h.mu.Unlock()

	// Check IP & global budgets before claiming a generation slot.
	ip := authClientNetwork(c.ClientIP())
	if allowed, retry, err := h.allowRate(c.Request.Context(), "public-try-ip", ip, h.ipDaily, 24*time.Hour); err != nil {
		c.Header("Retry-After", "5")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "试读服务暂时繁忙，请稍后重试"})
		return
	} else if !allowed {
		c.Header("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()))))
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": "今日免登录试读次数已用完（每日 3 次），免费注册后即可无限订阅与提炼长文。",
			"code":  "ip_daily_limit",
		})
		return
	}

	if allowed, retry, err := h.allowRate(c.Request.Context(), "public-try-global", "all", h.globalDaily, 24*time.Hour); err != nil {
		c.Header("Retry-After", "5")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "试读服务暂时繁忙，请稍后重试"})
		return
	} else if !allowed {
		c.Header("Retry-After", strconv.Itoa(max(1, int(retry.Seconds()))))
		c.JSON(http.StatusTooManyRequests, gin.H{
			"error": "今日公开试读名额已满，免费注册即可立即在个人阅读台无限制体验。",
			"code":  "global_daily_limit",
		})
		return
	}

	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		c.Header("Retry-After", "5")
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "当前试读人数较多，请 5 秒后重试"})
		return
	}

	// Re-check cache and register singleflight under lock.
	h.mu.Lock()
	if entry, hit := h.cache[canonicalURL]; hit && h.now().Before(entry.expiresAt) {
		h.mu.Unlock()
		res := entry.result
		res.Cached = true
		c.JSON(http.StatusOK, res)
		return
	}
	flight := &publicTryInflight{done: make(chan struct{})}
	h.inflight[canonicalURL] = flight
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.inflight, canonicalURL)
		h.mu.Unlock()
		close(flight.done)
	}()

	totalCtx, cancelTotal := context.WithTimeout(c.Request.Context(), publicTryTotalTimeout)
	defer cancelTotal()

	fetchCtx, cancelFetch := context.WithTimeout(totalCtx, publicTryFetchTimeout)
	fetched, err := h.fetcher.FetchContentWithMetadata(fetchCtx, canonicalURL)
	cancelFetch()
	if err != nil {
		flight.err = err
		flight.status = http.StatusUnprocessableEntity
		flight.msg = "无法抓取该网页正文（可能需要登录或存在访问限制），请换一篇公开博客文章试试。"
		c.JSON(flight.status, gin.H{"error": flight.msg})
		return
	}

	content := strings.TrimSpace(fetched.Content)
	if utf8.RuneCountInString(content) < publicTryMinContentRunes {
		flight.err = errors.New("content too short")
		flight.status = http.StatusUnprocessableEntity
		flight.msg = "该网页正文过短或暂不支持抓取，建议试试英文技术博客或长文专栏链接。"
		c.JSON(flight.status, gin.H{"error": flight.msg})
		return
	}

	title := strings.TrimSpace(fetched.Title)
	if title == "" {
		title = host
	}
	wordCount, readingMinutes := estimatePublicReadingStats(content)
	trimmedForAI := truncateRunes(content, publicTryMaxContentRunes)

	brief, detailed, err := h.summarizer.Summarize(totalCtx, &model.Article{
		Title:   title,
		URL:     canonicalURL,
		Content: trimmedForAI,
	})
	if err != nil {
		flight.err = err
		flight.status = http.StatusBadGateway
		flight.msg = "AI 要点提炼暂时超时或繁忙，请稍后重试，或直接免费注册体验。"
		c.JSON(flight.status, gin.H{"error": flight.msg})
		return
	}

	result := PublicTrySummaryResult{
		URL:            canonicalURL,
		Title:          title,
		SourceHost:     host,
		SummaryBrief:   strings.TrimSpace(brief),
		SummaryDetails: strings.TrimSpace(detailed),
		WordCount:      wordCount,
		ReadingMinutes: readingMinutes,
		Cached:         false,
	}
	h.putCached(canonicalURL, result)
	flight.result = result
	c.JSON(http.StatusOK, result)
}
