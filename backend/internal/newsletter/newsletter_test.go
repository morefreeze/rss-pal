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
