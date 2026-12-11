package rss

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdaptJinaResponseStripsEnvelopeAndExtractsMetadata(t *testing.T) {
	raw := "Title: Socialhome\r\n\r\n" +
		"URL Source: https://socialhome.network/content/31594834\r\n\r\n" +
		"Published Time: Sun, 24 May 2026 12:38:32 GMT\r\n\r\n" +
		"Markdown Content:\r\n" +
		"## THE LAST THING THEY SAID\r\n\r\n" +
		"The first warning came from a phone.\r\n"

	got, err := adaptJinaResponse(raw)
	if err != nil {
		t.Fatalf("adaptJinaResponse: %v", err)
	}
	if got.Title != "THE LAST THING THEY SAID" {
		t.Fatalf("Title = %q, want %q", got.Title, "THE LAST THING THEY SAID")
	}
	if got.PublishedAt == nil {
		t.Fatal("PublishedAt = nil, want parsed date")
	}
	wantTime := time.Date(2026, 5, 24, 12, 38, 32, 0, time.UTC)
	if !got.PublishedAt.Equal(wantTime) {
		t.Fatalf("PublishedAt = %s, want %s", got.PublishedAt, wantTime)
	}
	wantContent := "## THE LAST THING THEY SAID\n\nThe first warning came from a phone."
	if got.Content != wantContent {
		t.Fatalf("Content = %q, want %q", got.Content, wantContent)
	}
}

func TestAdaptJinaResponseGenericSiteTitleWithoutHeadingClearsShellTitle(t *testing.T) {
	raw := "Title: Socialhome\n\n" +
		"URL Source: https://socialhome.network/content/1\n\n" +
		"Markdown Content:\n" +
		"Just a plain paragraph without any markdown heading."

	got, err := adaptJinaResponse(raw)
	if err != nil {
		t.Fatalf("adaptJinaResponse: %v", err)
	}
	if got.Title != "" {
		t.Fatalf("Title = %q, want empty when only generic site name is present", got.Title)
	}
}

func TestIsGenericSiteTitle(t *testing.T) {
	cases := []struct {
		title string
		url   string
		want  bool
	}{
		{"Socialhome", "https://socialhome.network/content/31594834", true},
		{"socialhome.network", "https://socialhome.network/content/31594834", true},
		{"OpenAI", "https://openai.com/index/post", true},
		{"GitHub", "https://www.github.com/org/repo", true},
		{"OpenAI releases new model", "https://openai.com/index/post", false},
		{"数字战争的一种起源", "https://socialhome.network/content/31594834", false},
		{"THE LAST THING THEY SAID", "https://socialhome.network/content/31594834", false},
	}
	for _, tc := range cases {
		if got := IsGenericSiteTitle(tc.title, tc.url); got != tc.want {
			t.Errorf("IsGenericSiteTitle(%q, %q) = %t, want %t", tc.title, tc.url, got, tc.want)
		}
	}
}

func TestAdaptJinaResponseStripsFinalURLAndRFC3339PublishedTime(t *testing.T) {
	raw := "Title: Private equity is making pet care worse\n\n" +
		"URL Source: https://example.org/pet-care\n\n" +
		"Final URL: https://example.org/pet-care/\n\n" +
		"Published Time: 2026-12-07T20:41:11+00:00\n\n" +
		"Markdown Content:\n" +
		"[Skip to main content](https://example.org/pet-care/#main)\n\n" +
		"[](https://example.org/)\n\n" +
		"![Image 1](https://example.org/dog.jpg)\n\n\n\n" +
		"Real paragraph here.\n"

	got, err := adaptJinaResponse(raw)
	if err != nil {
		t.Fatalf("adaptJinaResponse: %v", err)
	}
	if got.Title != "Private equity is making pet care worse" {
		t.Fatalf("Title = %q", got.Title)
	}
	wantTime := time.Date(2026, 12, 7, 20, 41, 11, 0, time.UTC)
	if got.PublishedAt == nil || !got.PublishedAt.Equal(wantTime) {
		t.Fatalf("PublishedAt = %v, want %s", got.PublishedAt, wantTime)
	}
	wantContent := "![Image 1](https://example.org/dog.jpg)\n\nReal paragraph here."
	if got.Content != wantContent {
		t.Fatalf("Content = %q, want %q", got.Content, wantContent)
	}
}

func TestAdaptJinaResponsePreservesPlainMarkdownAndCodeFences(t *testing.T) {
	plain := "# Plain Article\n\nMarkdown Content: mentioned inside prose.\n\n```md\n[Skip to main content](https://example.org/#main)\n\n\nTitle: inside code fence\n```"
	got, err := adaptJinaResponse(plain)
	if err != nil {
		t.Fatalf("adaptJinaResponse: %v", err)
	}
	if got.Title != "" || got.PublishedAt != nil {
		t.Fatalf("unexpected metadata from plain markdown: title=%q published=%v", got.Title, got.PublishedAt)
	}
	if got.Content != plain {
		t.Fatalf("plain markdown altered:\ngot:  %q\nwant: %q", got.Content, plain)
	}
}

func TestAdaptJinaResponseRejectsChallengesAndUpstreamErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "captcha warning",
			raw: "Title: Just a moment...\n\n" +
				"URL Source: https://www.science.org/content/article/example\n\n" +
				"Warning: This page maybe requiring CAPTCHA, please make sure you are authorized to access this page.\n\n" +
				"Markdown Content:\n" +
				"## www.science.org\n\n## Performing security verification\n\nThis website uses a security service to protect against malicious bots.",
		},
		{
			name: "cached cloudflare challenge",
			raw: "Title: Just a moment...\n\n" +
				"URL Source: https://conwaylife.com/wiki/Die_hard\n\n" +
				"Warning: Target URL returned error 403: Forbidden\n" +
				"Warning: This is a cached snapshot of the original page, consider retry with caching opt-out.\n\n" +
				"Markdown Content:\n" +
				"Enable JavaScript and cookies to continue",
		},
		{
			name: "live upstream 404",
			raw: "Title: OpenAI\n\n" +
				"URL Source: https://openai.com/index/missing\n\n" +
				"Warning: Target URL returned error 404: Not Found\n\n" +
				"Markdown Content:\n" +
				"Page not found.",
		},
		{
			name: "empty body after envelope",
			raw: "Title: Empty\n\n" +
				"URL Source: https://example.org/empty\n\n" +
				"Markdown Content:\n   \n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := adaptJinaResponse(tc.raw)
			if err == nil {
				t.Fatalf("expected error, got result %#v", got)
			}
			if !errors.Is(err, errJinaTargetRejected) {
				t.Fatalf("expected errJinaTargetRejected, got %v", err)
			}
		})
	}
}

func TestAdaptJinaResponseAllowsValidCachedSnapshotWithRealArticle(t *testing.T) {
	body := "## Real Cached Article\n\n" + strings.Repeat("Meaningful article prose about software engineering. ", 12)
	raw := "Title: Real Cached Article\n\n" +
		"URL Source: https://example.org/post\n\n" +
		"Warning: Target URL returned error 403: Forbidden\n" +
		"Warning: This is a cached snapshot of the original page, consider retry with caching opt-out.\n\n" +
		"Markdown Content:\n" + body

	got, err := adaptJinaResponse(raw)
	if err != nil {
		t.Fatalf("valid cached snapshot rejected: %v", err)
	}
	if got.Title != "Real Cached Article" {
		t.Fatalf("Title = %q", got.Title)
	}
	if !strings.HasPrefix(got.Content, "## Real Cached Article\n\n") || strings.Contains(got.Content, "URL Source:") {
		t.Fatalf("unexpected cleaned content: %q", got.Content)
	}
}

func TestContentFetcherJinaAdapterIntegrationAndNoCacheHeader(t *testing.T) {
	var jinaCalls atomic.Int32
	var sawNoCache atomic.Bool
	directServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>App Shell</title></head><body><div id="app"></div></body></html>`)
	}))
	defer directServer.Close()

	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jinaCalls.Add(1)
		if r.Header.Get("X-No-Cache") == "true" {
			sawNoCache.Store(true)
		}
		_, _ = io.WriteString(w, "Title: Adapted Story\n\nURL Source: "+directServer.URL+"\n\nPublished Time: Sun, 24 May 2026 12:38:32 GMT\n\nMarkdown Content:\n## Chapter 1\n\nClean story body.")
	}))
	defer jinaServer.Close()

	fetcher := &ContentFetcher{
		client:      &http.Client{},
		jinaAPIKey:  "test-jina-key",
		jinaBaseURL: jinaServer.URL + "/",
	}
	res, err := fetcher.FetchContentFreshWithMetadata(context.Background(), directServer.URL)
	if err != nil {
		t.Fatalf("FetchContentFreshWithMetadata: %v", err)
	}
	if !sawNoCache.Load() {
		t.Fatal("FetchContentFreshWithMetadata did not send X-No-Cache: true to Jina")
	}
	if res.Title != "Adapted Story" {
		t.Fatalf("Title = %q, want %q", res.Title, "Adapted Story")
	}
	if res.PublishedAt == nil || !res.PublishedAt.Equal(time.Date(2026, 5, 24, 12, 38, 32, 0, time.UTC)) {
		t.Fatalf("PublishedAt = %v", res.PublishedAt)
	}
	if res.Content != "## Chapter 1\n\nClean story body." {
		t.Fatalf("Content = %q", res.Content)
	}
	if jinaCalls.Load() != 1 {
		t.Fatalf("jinaCalls = %d, want 1", jinaCalls.Load())
	}
}

func TestFetchViaJinaDoesNotRetryAnonymouslyOnTargetRejection(t *testing.T) {
	var calls atomic.Int32
	jinaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, "Title: Just a moment...\n\nURL Source: https://example.org/x\n\nWarning: This page maybe requiring CAPTCHA\n\nMarkdown Content:\nPerforming security verification")
	}))
	defer jinaServer.Close()

	fetcher := &ContentFetcher{
		client:      jinaServer.Client(),
		jinaAPIKey:  "test-key",
		jinaBaseURL: jinaServer.URL + "/",
	}
	_, err := fetcher.fetchViaJina(context.Background(), "https://example.org/x", false)
	if !errors.Is(err, errJinaTargetRejected) {
		t.Fatalf("err = %v, want errJinaTargetRejected", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (must not retry anonymously on target rejection)", calls.Load())
	}
}
