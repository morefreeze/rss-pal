package newsletter

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestScoreAndEscape(t *testing.T) {
	now := time.Now()
	c := Candidate{PublishedAt: now.Add(-24 * time.Hour), LikeCount: 1, ReaderCount: 1, Category: "ai_eng"}
	c.Score(now)
	if c.CommunityScore != 2.91 || c.SuggestedSection != "ai" {
		t.Fatal(c)
	}
	c.DislikeCount = 2
	c.Score(now)
	if c.CommunityScore != 0 {
		t.Fatal(c)
	}
	for _, f := range []string{"html", "wechat", "markdown", "social"} {
		v, e := Export(Issue{Title: "<script>", Items: []Item{{Title: "<img>", URL: "https://ok", Summary: "<script>"}, {URL: "javascript:alert(1)"}}}, f)
		if e != nil || strings.Contains(v["content"], "javascript:") || (f == "html" || f == "wechat") && strings.Contains(v["content"], "<script>") {
			t.Fatal(v, e)
		}
	}
}

type fakeAI struct{}

func (fakeAI) NewsletterJSON(ctx context.Context, p string, small bool) (string, error) {
	if strings.Contains(p, "bad-input") {
		return "{}", nil
	}
	return `{"score":80,"dimensions":{"depth":90,"novelty":75,"practicality":85,"relevance":80},"reason":"推荐","summary":"摘要","suggested_section":"tech"}`, nil
}

func TestPoolPrivacy(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	_, e := db.Exec(`
insert into users(id,username,password_hash) values(101,'private-user','x'),(102,'private-user2','x');
insert into feeds(id,owner_id,url,feed_type) values(101,101,'https://a','rss'),(102,102,'https://b','html'),(103,101,'https://secret','saved');
insert into articles(id,feed_id,title,url,is_clip) values(101,101,'story','https://example.org/a?utm_x=1',false),(102,102,'story','https://example.org/a#hash',false),(103,101,'private-clip','https://clip',true),(104,103,'private-saved','https://saved',false);
insert into feeds(id,owner_id,url,feed_type) values(105,101,'https://old/extension://private','rss'),(106,102,'https://old/bookmarklet://private','html');
insert into articles(feed_id,title,url,is_clip) values(105,'private-extension','https://ext',false),(106,'private-bookmarklet','https://bookmark',false);
insert into user_preferences(user_id,article_id,signal_type,signal_value) values(101,101,'like',1),(102,102,'read_duration',120);
insert into article_events(user_id,article_id,event_type) values(101,101,'click'),(101,101,'click');
insert into recommended_feeds(id,url,normalized_url,title,category,language,validation_status,health_score) values(991122,'https://news.example/rss','https://news.example/rss','source','ai','zh','valid',0.8);
insert into explore_articles(source_id,url,normalized_url,title) values(991122,'https://example.org/a','https://example.org/a','story');
insert into explore_article_states(user_id,normalized_url,saved) values(102,'https://example.org/a',true);`)
	if e != nil {
		t.Fatal(e)
	}
	s := Store{db}
	load := func() []Candidate {
		p, e := s.Pool(t.Context(), time.Now().Add(-time.Hour), time.Now().Add(time.Hour), 0)
		if e != nil {
			t.Fatal(e)
		}
		return p
	}
	p := load()
	b, _ := json.Marshal(p)
	if len(p) != 1 || p[0].SubscriberCount != 2 || p[0].LikeCount != 1 || p[0].SaveCount != 1 || p[0].DeepReadUsers != 1 || p[0].ClickUsers != 1 || strings.Contains(string(b), "private") {
		t.Fatal(string(b))
	}
	p = append(p, Candidate{URL: "https://other", NormalizedURL: "https://other", Title: "bad-input"})
	m := s.Batch(t.Context(), fakeAI{}, p, nil, 10, 101)
	if m["scored"] != 1 || m["failed"] != 1 || load()[0].AIScore == nil {
		t.Fatal(m)
	}
}

func TestMetadataRefusesPrivateFetch(t *testing.T) {
	for _, raw := range []string{"file:///tmp/x", "http://127.0.0.1:80", "http://169.254.169.254", "http://[::1]"} {
		if Metadata(t.Context(), &Item{URL: raw}) == nil {
			t.Fatal(raw)
		}
	}
	if e := Metadata(t.Context(), &Item{URL: "https://offline.invalid/story", Title: "manual"}); e != nil {
		t.Fatal(e)
	}
}

func TestRatingStrict(t *testing.T) {
	valid, _ := fakeAI{}.NewsletterJSON(t.Context(), "", true)
	for _, bad := range []string{valid + "{}", strings.Replace(valid, "80", "101", 1), strings.Replace(valid, "tech", "unknown", 1), strings.Replace(valid, "depth", "unexpected", 1), strings.Replace(valid, "80", "null", 1)} {
		if _, e := parseRating(bad); e == nil {
			t.Fatal(bad)
		}
	}
}

func TestNewsletterFilter(t *testing.T) {
	var pool []Candidate
	for i, status := range []string{"", "pending", "shortlisted", "deferred", "skipped", "published"} {
		pool = append(pool, Candidate{Status: status, SourceOrigin: "rss", CombinedScore: 10 - i})
	}
	for _, tc := range []struct{ query, want string }{
		{"", "pending,pending,shortlisted,deferred"}, {"pending", "pending,pending"}, {"active", "pending,pending,shortlisted,deferred"}, {"all", "pending,pending,shortlisted,deferred,skipped,published"}, {"published", "published"},
	} {
		t.Run("status="+tc.query, func(t *testing.T) {
			got, stats := Filter(pool, url.Values{"status": {tc.query}})
			var statuses []string
			for _, c := range got {
				statuses = append(statuses, c.Status)
			}
			if strings.Join(statuses, ",") != tc.want || stats["total_candidates"] != 6 || stats["shortlisted"] != 1 {
				t.Fatal(statuses, stats)
			}
		})
	}
}

func TestNewsletterMarkdown(t *testing.T) {
	v, e := Export(Issue{Editorial: "A & B", Items: []Item{{Title: "[A]\r\nB", URL: "https://example.org/?a=1&b=2", Summary: "a < b"}}}, "markdown")
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"A & B", "a < b", `[\[A\] B](<https://example.org/?a=1&b=2>)`} {
		if !strings.Contains(v["content"], want) {
			t.Fatal(v)
		}
	}
}

type deadlineProbe struct{ seen chan time.Time }

func (p deadlineProbe) NewsletterJSON(ctx context.Context, _ string, _ bool) (string, error) {
	d, _ := ctx.Deadline()
	p.seen <- d
	return "", context.Canceled
}
func TestNewsletterBatchDeadline(t *testing.T) {
	for _, limit := range []time.Duration{time.Minute, 3 * time.Minute} {
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		probe := deadlineProbe{make(chan time.Time, 1)}
		start := time.Now()
		c := Candidate{URL: "https://example.org", NormalizedURL: "https://example.org"}
		Store{}.Batch(ctx, probe, []Candidate{c}, nil, 1, 1)
		cancel()
		select {
		case d := <-probe.seen:
			if delta := d.Sub(start) - min(limit, 90*time.Second); delta > time.Second || delta < -time.Second {
				t.Fatal(d, delta)
			}
		default:
			t.Fatal("generator not called")
		}
	}
}

func TestIsPeriodicalDigest(t *testing.T) {
	for _, tc := range []struct {
		title, article, source, feed string
		want                         bool
	}{
		{"科技爱好者周刊", "", "", "", true},
		{"潮流周刊", "", "", "", true},
		{"学习周刊-总第290期", "", "", "", true},
		{"小白周刊 Vol.006｜开源", "", "", "", true},
		{"独立开发变现周刊", "", "", "", true},
		{"精选周刊", "", "", "", true},
		{"派早报：新闻", "", "", "", true},
		{"[安全周报] 漏洞", "", "", "", true},
		{"第294期 - 小自行车", "", "", "", true},
		{"技术月刊 2026年12月", "", "", "", true},
		{"工程周报 12.11", "", "", "", true},
		{"产品期刊（第 8 期）", "", "", "", true},
		{"BestBlogs.dev 第12期", "", "", "", true},
		{"BestBlogs Issue #12", "", "", "", true},
		{"Hacker Newsletter", "", "", "", true},
		{"LWN Weekly Edition", "", "", "", true},
		{"Self-Host Weekly (11 December 2026)", "", "", "", true},
		{"JavaScript Weekly #700", "", "", "", true},
		{"Golang Weekly Issue 500", "", "", "", true},
		{"Java News Roundup: JVM", "", "", "", true},
		{"Global Digital Policy Roundup: November 2026", "", "", "", true},
		{"Policy Roundup Week 12", "", "", "", true},
		{"This Week in Rust", "", "", "", true},
		{"Daily Briefing", "", "", "", true},
		{"Monthly Digest", "", "", "", true},
		{"Express Weekly", "", "", "", true},
		{"story", "", "Tw93 潮流周刊", "", true},
		{"story", "", "BestBlogs.dev 精选文章期刊", "", true},
		{"story", "", " Indie Dev WEEKLY ", "", true},
		{"story", "", "TLDR", "", true},
		{"story", "", "News Digest", "", true},
		{"story", "", "Hacker Newsletter", "", true},
		{"story", "", "财经日报", "", true},
		{"story", "", "News Roundup", "", true},
		{"story", "https://buttondown.com/hacker-newsletter/rss", "", "", true},
		{"story", "https://bestblogs.dev/feeds/rss/newsletter", "", "", true},
		{"story", "https://bestblogs.dev/newsletter", "", "", true},
		{"story", "https://dujian.net/columns/ai-featured-weekly", "", "", true},
		{"story", "https://weekly.tw93.fun", "", "", true},
		{"story", "https://ezindie.com", "", "", false},
		{"story", "https://shudao.wang", "", "", false},
		{"story", "https://rss.morefreeze.top/newsletter", "", "", true},
		{"story", "https://rss.morefreeze.top/newsletter/42", "", "", true},
		{"story", "https://example.org/newsletter/rss.xml", "", "", true},
		{"story", "https://example.org/newsletter/issue12", "", "", true},
		{"story", "https://xbstack.com/newsletter/vol-006/", "", "", true},
		{"story", "https://selfh.st/weekly/2026-12-11/", "", "", true},
		{"story", "https://ruanyifeng.com/blog/weekly-issue-423.html", "", "", true},
		{"story", "", "", "https://BUTTONDOWN.COM/hacker-newsletter", true},
		{"A grounding conversation on what AI is not changing | Jeff Patton", "", "Lenny's Newsletter", "", false},
		{"story", "", "Hacker News", "https://news.ycombinator.com/rss", false},
		{"story", "https://example.org/newsletter", "The Big Newsletter", "", false},
		{"Warhammer 40,000 introduces a Weekly Clash mode", "", "", "", false},
		{"US weekly jobless claims drop to 181,000", "", "", "", false},
		{"Security Release for issue 15256", "", "", "", false},
		{"Fix notification mails about digest mails", "", "", "", false},
		{"我办了一份周刊", "", "", "", false},
		{"代运营周报的净回款怎么算？", "", "", "", false},
		{"活动周报里，这笔成交算本期吗？", "", "", "", false},
		{"story", "https://x.example/weekly-clash-mode", "", "", false},
		{"story", "https://www.ezindie.com/blog/zhifu-jicheng", "", "", false},
		{"story", "https://www.ezindie.com/feed/rss.xml", "", "", true},
		{"story", "https://shudao.wang/blog/zh/hello-world", "", "", false},
		{"story", "", "", "https://shudao.wang/feed.xml", true},
		{"story", "https://shudao.wang/blog/weekly/123", "", "", true},
		{"高朋满座，核周报 12.12", "", "", "", true},
		{"story", "://bad", "", "", false},
		{"story", "", "TL;DR", "", true},
		{"story", "", "每日早报", "", true},
		{"story", "", "人民日报 Weekly", "", true},
		{"story", "", "华尔街日报", "", false},
		{"story", "", "人民日报", "", false},
		{"story", "", "中国日报", "", false},
		{"story", "", "经济日报", "", false},
		{"story", "", "光明日报", "", false},
		{"story", "", "南方日报", "", false},
		{"story", "", "科技日报", "", false},
		{"story", "", "证券日报", "", false},
		{"story", "https://example.org/post?next=/weekly/", "", "", false},
	} {
		t.Run(strings.Join([]string{tc.title, tc.article, tc.source, tc.feed}, " "), func(t *testing.T) {
			if got := IsPeriodicalDigest(tc.title, tc.article, tc.source, tc.feed); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPoolPeriodicals(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	_, err := db.Exec(`
insert into users(id,username,password_hash) values(101,'editor','x');
insert into feeds(id,owner_id,url,title,feed_type,expand_links) values
(101,101,'https://example.org/rss','Blog','rss',false),
(102,101,'https://example.org/links','Links','rss',true),
(103,101,'https://buttondown.com/hacker-newsletter/rss','HN','rss',false),
(104,101,'https://weekly.tw93.fun/rss','潮流周刊','rss',true);
insert into articles(id,feed_id,title,url,parent_article_id) values
(101,101,'科技爱好者周刊 第423期','https://example.org/tech',null),
(102,102,'Links','https://example.org/parent',null),
(103,103,'HN','https://example.org/hn',null),
(104,104,'Links','https://example.org/list',null),
(105,104,'Interview','https://example.org/child',104),
(106,101,'Original','https://example.org/shared',null),
(107,103,'Longer syndicated title','https://example.org/shared',null);
insert into recommended_feeds(id,url,normalized_url,title,category,language,validation_status) values
(991122,'https://bestblogs.dev/feeds/rss/newsletter','https://bestblogs.dev/feeds/rss/newsletter','BestBlogs','ai','zh','valid');
insert into explore_articles(source_id,url,normalized_url,title) values(991122,'https://example.org/best','https://example.org/best','AI');
insert into newsletter_candidate_states(normalized_url,url,title,source_name,status,updated_by) values
('https://example.org/tech','https://example.org/tech','科技爱好者周刊','Blog','pending',101),
('https://example.org/weekly/1','https://example.org/weekly/1','Weekly Digest','Weekly','shortlisted',101);`)
	if err != nil {
		t.Fatal(err)
	}
	p, err := (Store{db}).Pool(t.Context(), time.Now().Add(-time.Hour), time.Now().Add(time.Hour), 0)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range p {
		if c.URL == "https://example.org/shared" && (c.Title != "Original" || c.SourceName != "Blog" || c.ArticleID == nil || *c.ArticleID != 106) {
			t.Fatalf("unexpected shared candidate: %+v", c)
		}
		got[c.URL] = c.SourceOrigin
	}
	if len(p) != 3 || got["https://example.org/shared"] != "rss" || got["https://example.org/child"] != "rss" || got["https://example.org/weekly/1"] != "manual" {
		t.Fatal(got)
	}
}
