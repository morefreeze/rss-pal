package rss

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

func TestBestBlogsNewsletterIncludesIntroductionAndRecommendations(t *testing.T) {
	html, err := os.ReadFile("testdata/bestblogs-newsletter.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, threshold := range []int{50, 200} {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(html)))
		if err != nil {
			t.Fatal(err)
		}
		RemoveArticleChrome(doc)
		_, got := SelectArticleContent(doc, threshold)
		for _, want := range []string{"# BestBlogs.dev 第 114 期", "大家好！", "## ", "Amjad Masad", "\n\n", "适合谁", "同一夜三款模型落地", "年轻人在社会中的效用", "https://mp.weixin.qq.com/"} {
			if !strings.Contains(got, want) {
				t.Errorf("threshold %d: missing %q", threshold, want)
			}
		}
		if strings.Count(got, "\n## ") != 2 {
			t.Errorf("threshold %d: wanted both recommendation headings", threshold)
		}
		if strings.Contains(got, "Site navigation") {
			t.Error("included site navigation")
		}
	}
}

func TestBestBlogsNewsletterExtractionIsScoped(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://www.bestblogs.dev/en/newsletter/issue114", true},
		{"https://bestblogs.dev/zh/newsletter/issue114", true},
		{"https://example.com/newsletter/issue114", false},
		{"https://www.bestblogs.dev/article/114", false},
		{"", false},
	} {
		t.Run(tc.url, func(t *testing.T) {
			doc, err := goquery.NewDocumentFromReader(strings.NewReader(`<html><head><link rel="canonical" href="` + tc.url + `"></head><body><main><h1>Issue</h1><div class="markdown-content"><p>Introduction</p></div><article><h2>Recommendation</h2><div class="markdown-content"><p>Description</p></div></article><button>Subscribe</button></main></body></html>`))
			if err != nil {
				t.Fatal(err)
			}
			selection := bestBlogsNewsletterContent(doc)
			if (selection != nil) != tc.want {
				t.Fatalf("matched = %t, want %t", selection != nil, tc.want)
			}
			if selection != nil {
				got := ExtractMarkdown(selection)
				if strings.Count(got, "Description") != 1 || strings.Contains(got, "Subscribe") {
					t.Fatalf("duplicated description or included controls: %s", got)
				}
			}
		})
	}
}

func TestBestBlogsNewsletterHTTPExtractionRetainsResolvedLinks(t *testing.T) {
	html, err := os.ReadFile("testdata/bestblogs-newsletter.html")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(html) }))
	defer server.Close()
	fetcher := NewContentFetcher()
	fetcher.client = server.Client()
	got, status, err := fetcher.fetchDirect(context.Background(), server.URL+"/newsletter/issue114")
	if err != nil || status != http.StatusOK {
		t.Fatalf("status=%d error=%v", status, err)
	}
	for _, want := range []string{"大家好！", "年轻人在社会中的效用", server.URL + "/article/21ef025d3a?entry=newsletter_page", "[youtube.com](https://www.youtube.com/watch?v=Q8yFrGwIftE)"} {
		if !strings.Contains(got.Content, want) {
			t.Errorf("missing %q", want)
		}
	}
	if count := strings.Count(got.Content, "\n## "); count != 2 {
		t.Fatalf("recommendations = %d, want 2", count)
	}
}

func TestDujianWeeklyExtractsEntireIllustratedIssue(t *testing.T) {
	file, err := os.Open("testdata/dujian-weekly.html")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	result, err := NewContentFetcher().FetchContentWithMetadataFromReaderURL(file, "https://dujian.net/columns/ai-featured-weekly/issues/2026-W45")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# 把工作交出去", "![本期封面](https://dujian.net/covers/45.jpg)", "本期导语",
		"## 整期图文", "### 第一节", "第一段。\n\n第二段含有**重点**。", "条目一\n", "条目二",
		"![正文图片](https://dujian.net/images/full.jpg)",
		"### [第一篇推荐](https://dujian.net/content/one)", "### [第二篇推荐](https://dujian.net/content/two)",
		"![第二篇配图](https://dujian.net/images/second.jpg)",
	} {
		if !strings.Contains(result.Content, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, unwanted := range []string{"在新标签页打开", "查看往期", "本期播客", "已到本期末尾", "登录后订阅"} {
		if strings.Contains(result.Content, unwanted) {
			t.Errorf("included page chrome %q", unwanted)
		}
	}
}

func TestDujianWeeklyResolvesRelativeImagesAfterRedirect(t *testing.T) {
	html, err := os.ReadFile("testdata/dujian-weekly.html")
	if err != nil {
		t.Fatal(err)
	}
	html = []byte(strings.ReplaceAll(string(html), `src="/covers/`, `src="covers/`))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/newsletter/issue120" {
			http.Redirect(w, r, "/weekly/issue45", http.StatusFound)
			return
		}
		_, _ = w.Write(html)
	}))
	defer server.Close()
	got, status, err := extractArticleSource(t.Context(), server.URL+"/newsletter/issue120", server.Client())
	if err != nil || status != http.StatusOK {
		t.Fatalf("status=%d error=%v", status, err)
	}
	if want := server.URL + "/weekly/covers/45.jpg"; !strings.Contains(got.Content, want) {
		t.Errorf("missing cover resolved against redirect destination %q", want)
	}
}
