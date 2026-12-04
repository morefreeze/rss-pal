package rss

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func clipTestFeed(site, article string) string {
	return fmt.Sprintf(`<rss version="2.0"><channel><title>作者的新文章</title><link>%s</link><description>test</description><item><title>Article</title><link>%s</link></item></channel></rss>`, site, article)
}
func TestClipDiscovery(t *testing.T) {
	for _, tc := range []struct{ name, page, html, feedSite, feedArticle, want string }{
		{"declared blog", "https://blog.example/post/one", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://blog.example", "https://blog.example/post/two", "https://blog.example/feed"},
		{"guessed feed contains article", "https://blog.example/post/one", `no declaration`, "https://blog.example", "https://blog.example/post/one", "https://blog.example/feed"},
		{"unrelated guessed feed", "https://blog.example/post/one", `no declaration`, "https://blog.example", "https://blog.example/post/two", ""},
		{"foreign declared site", "https://blog.example/post/one", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://other.example", "https://other.example/post/one", ""},
		{"comments", "https://blog.example/post/one", `<link rel="alternate" title="Comments" type="application/rss+xml" href="/comments/feed">`, "https://blog.example", "https://blog.example/post/two", ""},
		{"medium platform root", "https://medium.com/@alice/one", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://medium.com", "https://medium.com/@alice/one", ""},
		{"medium different author", "https://medium.com/@alice/one", `<link rel="alternate" type="application/rss+xml" href="/feed/@bob">`, "https://medium.com/@bob", "https://medium.com/@bob/one", ""},
		{"medium author", "https://medium.com/@alice/one", `<link rel="alternate" type="application/rss+xml" href="/feed/@alice">`, "https://medium.com/@alice", "https://medium.com/@alice/two", "https://medium.com/feed/@alice"},
		{"buttondown platform root", "https://buttondown.com/alice/archive/one", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://buttondown.com", "https://buttondown.com/alice/archive/one", ""},
		{"buttondown author", "https://buttondown.com/alice/archive/one", `<link rel="alternate" type="application/rss+xml" href="/alice/rss">`, "https://buttondown.com/alice", "https://buttondown.com/alice/archive/two", "https://buttondown.com/alice/rss"},
		{"wechat no identity", "https://mp.weixin.qq.com/s/opaque", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://mp.weixin.qq.com", "https://mp.weixin.qq.com/s/opaque", ""},
		{"hacker news platform", "https://news.ycombinator.com/item?id=123", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://news.ycombinator.com", "https://news.ycombinator.com/item?id=456", ""},
		{"unknown author homepage", "https://social.example/@alice", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://social.example", "https://social.example/@bob/post", ""},
		{"unknown named user homepage", "https://social.example/users/alice", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://social.example", "https://social.example/users/bob/post", ""},
		{"unknown author platform", "https://social.example/@alice/post", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://social.example", "https://social.example/@alice/post", ""},
		{"unknown named user platform", "https://social.example/users/alice/post", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://social.example", "https://social.example/users/alice/post", ""},
		{"unsupported platform", "https://www.zhihu.com/question/123/answer/456", `<link rel="alternate" type="application/rss+xml" href="/feed">`, "https://www.zhihu.com", "https://www.zhihu.com/question/123/answer/456", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				body := clipTestFeed(tc.feedSite, tc.feedArticle)
				status := 200
				ct := "application/rss+xml"
				if req.URL.String() == tc.page {
					body = tc.html
					ct = "text/html"
				} else if req.URL.Path != "/feed" && req.URL.Path != "/comments/feed" && req.URL.Path != "/feed/@alice" && req.URL.Path != "/feed/@bob" && req.URL.Path != "/alice/rss" {
					status = 404
					body = "not found"
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {ct}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})}
			f := newPublicFetcherWithClients("", client, client)
			got, err := f.DiscoverClipFeed(context.Background(), tc.page)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if got != nil {
					t.Fatalf("unsafe suggestion: %+v", got)
				}
			} else if got == nil || got.URL != tc.want {
				t.Fatalf("got %+v want %s", got, tc.want)
			}
			if calls > 8 {
				t.Fatalf("unbounded discovery: %d", calls)
			}
		})
	}
}
func TestClipDiscoveryTwitter(t *testing.T) {
	for _, tc := range []struct {
		name, article, feedSite, feedArticle string
		want                                 bool
	}{
		{"author", "https://x.com/alice/status/12345", "https://twitter.com/alice", "https://twitter.com/alice/status/12345", true},
		{"missing current status", "https://x.com/alice/status/12345", "https://twitter.com/alice", "https://twitter.com/alice/status/54321", false},
		{"wrong author", "https://x.com/alice/status/12345", "https://twitter.com/bob", "https://twitter.com/bob/status/54321", false},
		{"global", "https://x.com/alice/status/12345", "https://twitter.com", "https://twitter.com/alice/status/12345", false},
		{"unattributed status", "https://x.com/i/web/status/12345", "https://twitter.com/alice", "https://twitter.com/alice/status/54321", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.String() != "http://rsshub.test/twitter/user/alice" {
					t.Fatalf("unexpected platform request: %s", req.URL)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(clipTestFeed(tc.feedSite, tc.feedArticle))), Request: req}, nil
			})}
			f := newPublicFetcherWithClients("http://rsshub.test", client, client)
			got, err := f.DiscoverClipFeed(context.Background(), tc.article)
			if err != nil {
				t.Fatal(err)
			}
			if (got != nil) != tc.want {
				t.Fatalf("got %+v want suggestion=%v", got, tc.want)
			}
			if got != nil && got.URL != "https://x.com/alice" {
				t.Fatalf("must store public author identity: %+v", got)
			}
			if calls > 1 {
				t.Fatal("must not probe the platform")
			}
		})
	}
}

func TestClipDiscoveryWechatColumn(t *testing.T) {
	for _, tc := range []struct {
		name, biz, linkBiz, feedBiz, hid, cid string
		want                                  bool
	}{
		{"matching column", "BizA", "BizA", "BizA", "7", "", true},
		{"other account link", "BizA", "BizB", "BizB", "7", "", false},
		{"wrong account feed", "BizA", "BizA", "BizB", "7", "", false},
		{"wrong column feed", "BizA", "BizA", "BizA", "8", "", false},
		{"wrong category feed", "BizA", "BizA", "BizA", "7", "9", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			article := "https://mp.weixin.qq.com/s/opaque"
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				body := fmt.Sprintf(`var biz = "%s"; <a href="/mp/homepage?__biz=%s&amp;hid=7">栏目</a>`, tc.biz, tc.linkBiz)
				if req.URL.Host == "rsshub.test" {
					if req.URL.Path != "/wechat/mp/homepage/BizA/7" {
						t.Fatalf("wrong scoped route %s", req.URL)
					}
					site := fmt.Sprintf("https://mp.weixin.qq.com/mp/homepage?__biz=%s&amp;hid=%s", tc.feedBiz, tc.hid)
					if tc.cid != "" {
						site += "&amp;cid=" + tc.cid
					}
					body = clipTestFeed(site, article)
				} else if req.URL.String() != article {
					t.Fatalf("must not probe platform root: %s", req.URL)
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})}
			got, err := newPublicFetcherWithClients("http://rsshub.test", client, client).DiscoverClipFeed(context.Background(), article)
			if err != nil {
				t.Fatal(err)
			}
			if (got != nil) != tc.want {
				t.Fatalf("got %+v want=%v", got, tc.want)
			}
			if calls > 2 {
				t.Fatalf("unexpected requests %d", calls)
			}
		})
	}
}

func TestClipDiscoveryRejectsRedirectedPlatformAndLargeBody(t *testing.T) {
	for _, large := range []bool{false, true} {
		client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			body := `<link rel="alternate" type="application/rss+xml" href="/feed">`
			if large {
				body = strings.Repeat("x", clipBodyLimit+1)
			} else {
				u := *req.URL
				u.Host = "medium.com"
				req = req.Clone(req.Context())
				req.URL = &u
			}
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		})}
		got, err := newPublicFetcherWithClients("", client, client).DiscoverClipFeed(context.Background(), "https://blog.example/post")
		if err != nil || got != nil {
			t.Fatalf("got %+v %v", got, err)
		}
	}
}
func TestClipDiscoveryRejectsLoopback(t *testing.T) {
	got, err := NewPublicFetcher("").DiscoverClipFeed(context.Background(), "http://127.0.0.1:15439/post")
	if err != nil || got != nil {
		t.Fatalf("got %+v %v", got, err)
	}
}
