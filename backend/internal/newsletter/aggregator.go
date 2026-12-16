package newsletter

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/util"
)

const poolSQL = `
select a.id,a.url,a.title,coalesce(f.title,''),f.url,a.parent_article_id is not null,coalesce(a.summary_brief,''),left(coalesce(a.content,''),1500),coalesce(a.published_at,a.fetched_at),coalesce(a.category,''),coalesce(f.owner_id,-f.id),0::float8,s.*
from articles a join feeds f on f.id=a.feed_id
cross join lateral (
select count(distinct user_id) filter(where kind='like'),count(distinct user_id) filter(where kind='save'),
count(distinct user_id) filter(where kind='dislike'),count(distinct user_id) filter(where kind='completed_listen'),
count(distinct user_id) filter(where kind='read_duration'),count(distinct user_id) filter(where kind='click'),
count(distinct user_id) filter(where kind<>'dislike')
from (select user_id,signal_type kind from user_preferences where article_id=a.id and (signal_type in ('like','save','dislike','completed_listen') or signal_type='read_duration' and signal_value>=120)
union all select user_id,event_type from article_events where article_id=a.id and event_type='click') signals
) s
where a.is_clip=false and f.feed_type in ('rss','html') and f.url ~* '^https?://'
  AND NOT (COALESCE(f.expand_links, false) AND a.parent_article_id IS NULL)
  AND f.url NOT LIKE '%extension://%' AND f.url NOT LIKE '%bookmarklet://%'
  and a.url ~* '^https?://' and coalesce(a.published_at,a.fetched_at) between $1::timestamptz and $2::timestamptz
union all
select null,ea.url,ea.title,rf.title,rf.url,false,coalesce(ea.excerpt,''),left(coalesce(ea.content,''),1500),coalesce(ea.published_at,ea.fetched_at),rf.category,0,coalesce(rf.health_score,0),
0,(select count(*) from explore_article_states es where es.normalized_url=ea.normalized_url and es.saved),0,0,0,0,0
from explore_articles ea join recommended_feeds rf on rf.id=ea.source_id
where rf.validation_status='valid' and rf.is_broken=false and coalesce(ea.published_at,ea.fetched_at) between $1::timestamptz and $2::timestamptz`

func richer(a, b string) string {
	if len(b) > len(a) {
		return b
	}
	return a
}

func (s Store) Pool(ctx context.Context, start, end time.Time, issue int) ([]Candidate, error) {
	pool := map[string]*Candidate{}
	owners := map[string]map[int]bool{}
	saved := map[string]int{}
	rows, e := s.DB.QueryContext(ctx, poolSQL, start, end)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var x Candidate
		var owner int
		var feedURL string
		var child bool
		if e = rows.Scan(&x.ArticleID, &x.URL, &x.Title, &x.SourceName, &feedURL, &child, &x.Summary, &x.excerpt, &x.PublishedAt, &x.Category, &owner, &x.HealthScore, &x.LikeCount, &x.SaveCount, &x.DislikeCount, &x.CompletedListenUsers, &x.DeepReadUsers, &x.ClickUsers, &x.ReaderCount); e != nil {
			return nil, e
		}
		// Expanded links inherit their parent's feed identity.
		if !Valid(x.URL) || (!child && IsPeriodicalDigest(x.Title, x.URL, x.SourceName, feedURL)) {
			continue
		}
		key := util.NormalizeURL(x.URL)
		c := pool[key]
		if c == nil {
			c = &Candidate{NormalizedURL: key, URL: x.URL, SourceOrigin: "explore", Status: "pending"}
			pool[key] = c
			owners[key] = map[int]bool{}
		}
		if x.ArticleID != nil {
			owners[key][owner] = true
			c.SourceOrigin = "rss"
			c.ArticleID = x.ArticleID
			c.URL = x.URL
			c.SaveCount += x.SaveCount
		} else {
			saved[key] = max(saved[key], x.SaveCount)
		}
		c.SubscriberCount = len(owners[key])
		c.Title = richer(c.Title, x.Title)
		c.SourceName = richer(c.SourceName, x.SourceName)
		c.Summary = richer(c.Summary, x.Summary)
		c.excerpt = richer(c.excerpt, x.excerpt)
		if x.PublishedAt.After(c.PublishedAt) {
			c.PublishedAt = x.PublishedAt
		}
		if c.Category == "" || x.HealthScore > c.HealthScore {
			c.Category = x.Category
		}
		c.HealthScore = max(c.HealthScore, x.HealthScore)
		c.LikeCount += x.LikeCount
		c.DislikeCount += x.DislikeCount
		c.ReaderCount += x.ReaderCount
		c.DeepReadUsers += x.DeepReadUsers
		c.CompletedListenUsers += x.CompletedListenUsers
		c.ClickUsers += x.ClickUsers
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	states, e := s.DB.QueryContext(ctx, `select normalized_url,url,title,source_name,status,manual_note,ai_score,ai_dimensions,ai_section,ai_summary,ai_reason,ai_scored_at,updated_at from newsletter_candidate_states`)
	if e != nil {
		return nil, e
	}
	defer states.Close()
	for states.Next() {
		var x Candidate
		var dims []byte
		if e = states.Scan(&x.NormalizedURL, &x.URL, &x.Title, &x.SourceName, &x.Status, &x.ManualNote, &x.AIScore, &dims, &x.AISection, &x.AISummary, &x.AIReason, &x.AIScoredAt, &x.PublishedAt); e != nil {
			return nil, e
		}
		x.AIDimensions = json.RawMessage(dims)
		c := pool[x.NormalizedURL]
		if c == nil {
			if (x.Status == "shortlisted" || x.Status == "deferred") && Valid(x.URL) {
				x.SourceOrigin = "manual"
				x.Summary = x.ManualNote
				pool[x.NormalizedURL] = &x
			}
			continue
		}
		c.Status = x.Status
		c.ManualNote = x.ManualNote
		c.AIScore = x.AIScore
		c.AIDimensions = x.AIDimensions
		c.AISection = x.AISection
		c.AISummary = x.AISummary
		c.AIReason = x.AIReason
		c.AIScoredAt = x.AIScoredAt
	}
	if e = states.Err(); e != nil {
		return nil, e
	}
	if issue > 0 {
		r, e := s.DB.QueryContext(ctx, "select normalized_url from newsletter_items where issue_id=$1", issue)
		if e != nil {
			return nil, e
		}
		defer r.Close()
		for r.Next() {
			var k string
			if e = r.Scan(&k); e != nil {
				return nil, e
			}
			if c := pool[k]; c != nil {
				c.InIssue = true
			}
		}
		if e = r.Err(); e != nil {
			return nil, e
		}
	}
	now := time.Now()
	out := make([]Candidate, 0, len(pool))
	for k, c := range pool {
		c.SaveCount += saved[k]
		c.ReaderCount += saved[k]
		c.Score(now)
		out = append(out, *c)
	}
	return out, nil
}

func (c *Candidate) Score(now time.Time) {
	raw := float64(5*c.LikeCount+4*c.SaveCount+3*c.CompletedListenUsers+2*c.DeepReadUsers-6*c.DislikeCount+2*c.ReaderCount) + .5*float64(c.ClickUsers)
	c.CommunityScore = math.Round(100*max(0, raw)/math.Pow(max(0, now.Sub(c.PublishedAt).Hours()/24)+2, .8)) / 100
	bonus := 20
	switch c.Category {
	case "ai", "ai_eng":
		c.SuggestedSection = "ai"
	case "cn_tech", "enterprise", "business", "tech":
		c.SuggestedSection = "tech"
	case "blog", "podcast", "youtube", "news", "health", "reading":
		c.SuggestedSection = "reading"
	case "tools", "deep_dive":
		c.SuggestedSection = c.Category
	default:
		bonus = 0
		c.SuggestedSection = "tech"
	}
	if c.AISection != "" {
		c.SuggestedSection = c.AISection
	}
	if c.Summary != "" {
		bonus += 10
	}
	c.HeuristicScore = min(100, int(math.Round(float64(min(40, c.SubscriberCount*6)+bonus)+20*c.HealthScore+min(25, c.CommunityScore*2))))
	c.CombinedScore = int(math.Round(.6*float64(c.HeuristicScore) + .4*min(100, c.CommunityScore*5)))
	if c.AIScore != nil {
		c.CombinedScore = int(math.Round(.55*float64(*c.AIScore) + .45*min(100, c.CommunityScore*4+float64(min(15, 3*c.SubscriberCount)))))
	}
}

func Filter(pool []Candidate, q url.Values) ([]Candidate, map[string]int) {
	stats := map[string]int{"total_candidates": len(pool), "with_community_signals": 0, "ai_scored": 0, "shortlisted": 0, "rss_count": 0, "explore_count": 0}
	match := func(key, v string) bool { x := q.Get(key); return x == "" || x == "all" || x == v }
	out := []Candidate{}
	for _, c := range pool {
		if c.Status == "" {
			c.Status = "pending"
		}
		if c.CommunityScore > 0 {
			stats["with_community_signals"]++
		}
		if c.AIScore != nil {
			stats["ai_scored"]++
		}
		if c.Status == "shortlisted" {
			stats["shortlisted"]++
		}
		if c.SourceOrigin != "manual" {
			stats[c.SourceOrigin+"_count"]++
		}
		status := q.Get("status")
		if status == "" || status == "active" {
			if c.Status == "published" || c.Status == "skipped" {
				continue
			}
		} else if !match("status", c.Status) {
			continue
		}
		if !match("section", c.SuggestedSection) || !match("source_origin", c.SourceOrigin) || ((q.Get("min_community") == "true" || q.Get("min_community") == "1") && c.CommunityScore == 0) || !strings.Contains(strings.ToLower(c.Title+" "+c.SourceName+" "+c.URL+" "+c.Summary), strings.ToLower(q.Get("q"))) {
			continue
		}
		out = append(out, c)
	}
	rank := func(c Candidate) float64 {
		switch q.Get("sort") {
		case "community":
			return c.CommunityScore
		case "recent":
			return float64(c.PublishedAt.Unix())
		case "subscribers":
			return float64(c.SubscriberCount)
		case "ai":
			if c.AIScore != nil {
				return float64(*c.AIScore)
			}
			return -1
		}
		return float64(c.CombinedScore)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := rank(out[i]), rank(out[j])
		if a == b {
			return out[i].NormalizedURL < out[j].NormalizedURL
		}
		return a > b
	})
	return out, stats
}
