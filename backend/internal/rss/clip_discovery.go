package rss

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/mmcdole/gofeed"
)

// ClipFeedSuggestion is deliberately a public subscription identity. RSSHub's
// private origin must never be sent to the browser or used as an arbitrary URL.
type ClipFeedSuggestion struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Scope string `json:"scope"`
}

const clipBodyLimit = 2 << 20

var twitterHandle = regexp.MustCompile(`^[A-Za-z0-9_]{1,15}$`)
var wechatBiz = regexp.MustCompile(`(?:var\s+biz\s*=|\bbiz\s*:)\s*["']([A-Za-z0-9+/=_-]+)["']`)

func twitterIdentity(u *url.URL) string {
	host := canonicalHost(u)
	if host != "x.com" && host != "twitter.com" && host != "mobile.twitter.com" {
		return ""
	}
	parts := pathSegments(u)
	if len(parts) == 0 || !twitterHandle.MatchString(parts[0]) {
		return ""
	}
	switch strings.ToLower(parts[0]) {
	case "i", "home", "explore", "search", "intent", "share", "settings", "notifications", "messages":
		return ""
	}
	if len(parts) != 1 && !(len(parts) >= 3 && parts[1] == "status" && isDigits(parts[2])) {
		return ""
	}
	return strings.ToLower(parts[0])
}

// Only profile URLs are resolved globally. A clipped status must first pass the
// stricter discovery verification below before its author can be suggested.
func resolveTwitter(u *url.URL) (string, bool) {
	id := twitterIdentity(u)
	if id == "" || len(pathSegments(u)) != 1 {
		return "", false
	}
	return "/twitter/user/" + id, true
}

type clipScope struct {
	host, prefix string
	platform     bool
	allowed      bool
}

func clipPageScope(u *url.URL) clipScope {
	host := canonicalHost(u)
	s := clipScope{host: host, allowed: true}
	parts := pathSegments(u)
	switch host {
	case "medium.com", "buttondown.com", "buttondown.email", "blog.csdn.net", "dev.to", "qiita.com", "www.cnblogs.com", "cnblogs.com":
		s.platform = true
		if len(parts) < 2 {
			s.allowed = false
			return s
		}
		first := parts[0]
		switch first {
		case "feed", "rss", "tag", "tags", "search", "explore", "about", "pricing", "archive":
			s.allowed = false
			return s
		}
		s.prefix = "/" + first
		return s
	}
	// These services need an explicit account/channel resolver. They must never
	// fall through to ordinary website discovery, including unfamiliar subdomains.
	for _, platform := range []string{"weixin.qq.com", "qq.com", "x.com", "twitter.com", "t.co", "zhihu.com", "weibo.com", "weibo.cn", "bilibili.com", "youtube.com", "youtu.be", "douyin.com", "tiktok.com", "xiaohongshu.com", "reddit.com", "github.com", "facebook.com", "instagram.com", "linkedin.com", "substack.com", "wordpress.com", "blogspot.com", "csdn.net", "jianshu.com", "tumblr.com", "news.ycombinator.com", "lobste.rs", "v2ex.com", "juejin.cn", "douban.com", "stackoverflow.com", "stackexchange.com", "quora.com", "segmentfault.com", "hashnode.com"} {
		if host == platform || strings.HasSuffix(host, "."+platform) {
			// Publication-owned subdomains are an explicit identity boundary.
			if host != platform && (platform == "substack.com" || platform == "wordpress.com" || platform == "blogspot.com" || platform == "tumblr.com") && !strings.HasPrefix(host, "www.") {
				return s
			}
			s.allowed = false
			return s
		}
	}
	// Explicit author namespaces also occur on self-hosted social platforms.
	// Their root feeds are not a substitute for that author's posts.
	if len(parts) >= 1 && strings.HasPrefix(parts[0], "@") {
		s.platform = true
		s.prefix = "/" + parts[0]
	} else if len(parts) >= 2 {
		switch parts[0] {
		case "users", "user", "authors", "author", "u", "people", "profile", "profiles", "channel", "channels":
			s.platform = true
			s.prefix = "/" + parts[0] + "/" + parts[1]
		}
	}
	return s
}
func (s clipScope) contains(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || canonicalHost(u) != s.host || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return s.prefix == "" || u.Path == s.prefix || strings.HasPrefix(u.Path, s.prefix+"/")
}
func sameClipArticle(a, b string) bool {
	normalize := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		u.Fragment = ""
		u.Scheme = "https"
		u.Host = strings.TrimPrefix(strings.ToLower(u.Host), "www.")
		q := u.Query()
		for k := range q {
			if strings.HasPrefix(k, "utm_") || k == "fbclid" || k == "gclid" {
				q.Del(k)
			}
		}
		u.RawQuery = q.Encode()
		u.Path = strings.TrimRight(u.Path, "/")
		return u.String()
	}
	return a != "" && b != "" && normalize(a) == normalize(b)
}
func clipFeedContains(feed *gofeed.Feed, article string) bool {
	for _, item := range feed.Items {
		if item != nil && sameClipArticle(item.Link, article) {
			return true
		}
	}
	return false
}
func clipCommentFeed(value string) bool {
	value = strings.ToLower(value)
	return strings.Contains(value, "comment") || strings.Contains(value, "评论") || strings.Contains(value, "回复")
}

// clipRead bounds each network read. All untrusted links retain the public
// fetcher's DNS/redirect guard; only known resolver-derived routes are trusted.
func (f *Fetcher) clipRead(ctx context.Context, raw string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	target, route := f.resolveTarget(raw)
	resp, err := f.getFeedResponse(ctx, route, target, func(req *http.Request) { req.Header.Set("User-Agent", userAgent) })
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("discovery status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, clipBodyLimit+1))
	if err != nil {
		return nil, "", err
	}
	if len(body) > clipBodyLimit {
		return nil, "", fmt.Errorf("discovery body too large")
	}
	final := target
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	return body, final, nil
}
func (f *Fetcher) clipFeed(ctx context.Context, raw string) (*gofeed.Feed, string, error) {
	body, final, err := f.clipRead(ctx, raw)
	if err != nil {
		return nil, "", err
	}
	feed, err := gofeed.NewParser().Parse(bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	if len(feed.Items) == 0 || clipCommentFeed(feed.Title) {
		return nil, "", fmt.Errorf("not an article feed")
	}
	return feed, final, nil
}

func (f *Fetcher) DiscoverClipFeed(ctx context.Context, raw string) (*ClipFeedSuggestion, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, nil
	}
	host := canonicalHost(u)
	if host == "x.com" || host == "twitter.com" || host == "mobile.twitter.com" {
		id := twitterIdentity(u)
		if id == "" || len(pathSegments(u)) < 3 || f.rsshubBase == "" {
			return nil, nil
		}
		profile := "https://x.com/" + id
		feed, _, err := f.clipFeed(ctx, profile)
		if err != nil {
			return nil, nil
		}
		link, err := url.Parse(feed.Link)
		if err != nil || twitterIdentity(link) != id || len(pathSegments(link)) != 1 {
			return nil, nil
		}
		ownItem := false
		for _, item := range feed.Items {
			if item != nil {
				link, e := url.Parse(item.Link)
				if e == nil && twitterIdentity(link) == id && len(pathSegments(link)) >= 3 && pathSegments(link)[2] == pathSegments(u)[2] {
					ownItem = true
				}
			}
		}
		if !ownItem {
			return nil, nil
		}
		return &ClipFeedSuggestion{URL: profile, Title: feed.Title, Scope: "Twitter / X · @" + id}, nil
	}
	if host == "mp.weixin.qq.com" {
		return f.discoverWechatClip(ctx, u)
	}
	scope := clipPageScope(u)
	if !scope.allowed {
		return nil, nil
	}
	body, final, err := f.clipRead(ctx, raw)
	if err != nil {
		return nil, nil
	}
	if !scope.contains(final) {
		return nil, nil
	}
	base, err := url.Parse(final)
	if err != nil {
		return nil, nil
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, nil
	}
	type candidate struct {
		url      string
		declared bool
	}
	candidates := []candidate{}
	seen := map[string]bool{}
	add := func(raw string, declared bool) {
		if len(candidates) >= 7 || clipCommentFeed(raw) {
			return
		}
		ref, e := url.Parse(strings.TrimSpace(raw))
		if e != nil {
			return
		}
		target := base.ResolveReference(ref)
		target.Fragment = ""
		if target.User != nil || (target.Scheme != "http" && target.Scheme != "https") {
			return
		}
		// A scoped platform feed must carry the account in its path. Feed metadata
		// is checked separately, so /feed or /feed/@somebody-else cannot pass.
		if scope.platform {
			pathOK := scope.contains(target.String())
			if scope.host == "medium.com" {
				pathOK = canonicalHost(target) == scope.host && target.Path == "/feed"+scope.prefix
			}
			if !pathOK {
				return
			}
		}
		key := target.String()
		if !seen[key] {
			seen[key] = true
			candidates = append(candidates, candidate{key, declared})
		}
	}
	doc.Find("link").Each(func(_ int, node *goquery.Selection) {
		rel := strings.Fields(strings.ToLower(node.AttrOr("rel", "")))
		alternate := false
		for _, part := range rel {
			if part == "alternate" {
				alternate = true
			}
		}
		typ := strings.ToLower(node.AttrOr("type", ""))
		if alternate && (typ == "application/rss+xml" || typ == "application/atom+xml") && !clipCommentFeed(node.AttrOr("title", "")) {
			add(node.AttrOr("href", ""), true)
		}
	})
	declaredCount := len(candidates)
	// Probe a bounded set within the publication, never arbitrary parent paths.
	root := base.Scheme + "://" + base.Host + scope.prefix
	for _, suffix := range []string{"/feed", "/rss", "/feed.xml", "/rss.xml", "/atom.xml", "/index.xml"} {
		add(root+suffix, false)
	}
	var suggestion *ClipFeedSuggestion
	for i, c := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		feed, feedURL, e := f.clipFeed(ctx, c.url)
		if e != nil {
			continue
		}
		if scope.platform {
			fu, e := url.Parse(feedURL)
			if e != nil {
				continue
			}
			if scope.host == "medium.com" {
				if canonicalHost(fu) != scope.host || fu.Path != "/feed"+scope.prefix {
					continue
				}
			} else if !scope.contains(feedURL) {
				continue
			}
		}
		if !scope.contains(feed.Link) {
			continue
		}
		if !c.declared && !clipFeedContains(feed, raw) && !clipFeedContains(feed, final) {
			continue
		}
		// Platform feeds must actually contain an item within the same author scope.
		if scope.platform {
			valid := false
			for _, item := range feed.Items {
				if item != nil && scope.contains(item.Link) {
					valid = true
				}
			}
			if !valid {
				continue
			}
		}
		label := scope.host + scope.prefix
		next := &ClipFeedSuggestion{URL: feedURL, Title: feed.Title, Scope: label}
		if suggestion != nil && suggestion.URL != next.URL {
			return nil, nil
		}
		suggestion = next
		// Guessed candidates already prove article membership. Declared alternatives
		// are all checked so different subscription scopes are not picked by chance.
		if !c.declared {
			return suggestion, nil
		}
		if i+1 >= declaredCount {
			return suggestion, nil
		}
	}
	return suggestion, nil
}

func (f *Fetcher) discoverWechatClip(ctx context.Context, u *url.URL) (*ClipFeedSuggestion, error) {
	if f.rsshubBase == "" {
		return nil, nil
	}
	body, final, err := f.clipRead(ctx, u.String())
	if err != nil {
		return nil, nil
	}
	finalURL, err := url.Parse(final)
	if err != nil || canonicalHost(finalURL) != "mp.weixin.qq.com" {
		return nil, nil
	}
	biz := u.Query().Get("__biz")
	if m := wechatBiz.FindSubmatch(body); len(m) > 1 {
		if biz != "" && biz != string(m[1]) {
			return nil, nil
		}
		biz = string(m[1])
	}
	if biz == "" {
		return nil, nil
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, nil
	}
	candidates := []string{}
	seen := map[string]bool{}
	doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		ref, e := url.Parse(s.AttrOr("href", ""))
		if e != nil {
			return
		}
		target := finalURL.ResolveReference(ref)
		if canonicalHost(target) != "mp.weixin.qq.com" || target.Path != "/mp/homepage" || target.Query().Get("__biz") != biz {
			return
		}
		if _, ok := resolveWeChat(target); !ok {
			return
		}
		q := url.Values{"__biz": {biz}, "hid": {target.Query().Get("hid")}}
		if cid := target.Query().Get("cid"); cid != "" {
			q.Set("cid", cid)
		}
		target.Scheme = "https"
		target.Host = "mp.weixin.qq.com"
		target.RawQuery = q.Encode()
		target.Fragment = ""
		key := target.String()
		if !seen[key] && len(candidates) < 3 {
			seen[key] = true
			candidates = append(candidates, key)
		}
	})
	var result *ClipFeedSuggestion
	for _, candidate := range candidates {
		feed, _, e := f.clipFeed(ctx, candidate)
		if e != nil || !clipFeedContains(feed, u.String()) {
			continue
		}
		link, e := url.Parse(feed.Link)
		expected, _ := url.Parse(candidate)
		if e != nil || canonicalHost(link) != "mp.weixin.qq.com" || link.Path != "/mp/homepage" || link.Query().Get("__biz") != biz || link.Query().Get("hid") != expected.Query().Get("hid") || link.Query().Get("cid") != expected.Query().Get("cid") {
			continue
		}
		if result != nil {
			return nil, nil
		}
		result = &ClipFeedSuggestion{URL: candidate, Title: feed.Title, Scope: "微信公众号栏目"}
	}
	return result, nil
}
