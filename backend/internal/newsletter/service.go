package newsletter

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/bytedance/rss-pal/internal/httpx"
	"github.com/bytedance/rss-pal/internal/util"
)

func Metadata(ctx context.Context, t *Item) error {
	if !Valid(t.URL) {
		return Invalid
	}
	u, _ := url.Parse(t.URL)
	if t.SourceName == "" {
		t.SourceName = u.Hostname()
	}
	if strings.TrimSpace(t.Title) != "" {
		return nil
	}
	req, e := http.NewRequestWithContext(ctx, "GET", t.URL, nil)
	if e != nil {
		return Invalid
	}
	res, e := httpx.NewClient(10 * time.Second).Do(req)
	if e != nil {
		return Invalid
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return Invalid
	}
	doc, e := goquery.NewDocumentFromReader(io.LimitReader(res.Body, 1<<20))
	if e != nil {
		return Invalid
	}
	t.Title = clip(strings.TrimSpace(doc.Find("title").First().Text()), 500)
	if t.Title == "" {
		return Invalid
	}
	if t.Summary == "" {
		t.Summary, _ = doc.Find("meta[name=description],meta[property='og:description']").First().Attr("content")
		t.Summary = clip(t.Summary, 1500)
	}
	return nil
}

func SetState(tx *sql.Tx, c Candidate, uid int) (Candidate, error) {
	if !Valid(c.URL) {
		return c, Invalid
	}
	switch c.Status {
	case "pending", "shortlisted", "deferred", "skipped":
	default:
		return c, Invalid
	}
	c.NormalizedURL = util.NormalizeURL(c.URL)
	var b []byte
	e := tx.QueryRow(`insert into newsletter_candidate_states as s(normalized_url,url,title,source_name,status,manual_note,updated_by) values($1,$2,$3,$4,$5,$6,$7)
on conflict(normalized_url) do update set title=coalesce(nullif($3,''),s.title),source_name=coalesce(nullif($4,''),s.source_name),status=$5,manual_note=$6,updated_by=$7,updated_at=now() returning to_jsonb(s)-'updated_by'`, c.NormalizedURL, c.URL, c.Title, c.SourceName, c.Status, c.ManualNote, uid).Scan(&b)
	if e != nil {
		return c, e
	}
	e = json.Unmarshal(b, &c)
	c.PublishedAt = time.Now()
	c.Score(c.PublishedAt)
	return c, e
}

func (s Store) Subscribe(ctx context.Context, email, source string) error {
	email = strings.TrimSpace(email)
	a, e := mail.ParseAddress(email)
	if e != nil || a.Address != email || len(email) > 320 || len(source) > 64 {
		return Invalid
	}
	if source == "" {
		source = "web"
	}
	var secret [32]byte
	rand.Read(secret[:])
	_, e = s.DB.ExecContext(ctx, `insert into newsletter_subscribers as s(email,normalized_email,source,unsubscribe_token) values($1,$2,$3,$4)
on conflict(normalized_email) do update set status='active',source=$3,subscribed_at=now(),unsubscribed_at=null,unsubscribe_token=$4 where s.status='unsubscribed'`, email, strings.ToLower(email), source, hex.EncodeToString(secret[:]))
	return e
}

func (s Store) Unsubscribe(ctx context.Context, token string) error {
	if len(token) != 64 {
		return sql.ErrNoRows
	}
	var id int
	return s.DB.QueryRowContext(ctx, `update newsletter_subscribers set status='unsubscribed',unsubscribed_at=coalesce(unsubscribed_at,now()) where unsubscribe_token=$1 returning id`, token).Scan(&id)
}

type Subscriber struct {
	ID           int        `json:"id"`
	Email        string     `json:"email"`
	Source       string     `json:"source"`
	Status       string     `json:"status"`
	Subscribed   time.Time  `json:"subscribed_at"`
	Unsubscribed *time.Time `json:"unsubscribed_at"`
}

func (s Store) Subscribers(ctx context.Context, status string) ([]Subscriber, int, int, error) {
	r, e := s.DB.QueryContext(ctx, "select id,email,source,status,subscribed_at,unsubscribed_at from newsletter_subscribers order by subscribed_at desc")
	if e != nil {
		return nil, 0, 0, e
	}
	defer r.Close()
	out := []Subscriber{}
	active, total := 0, 0
	for r.Next() {
		var x Subscriber
		if e = r.Scan(&x.ID, &x.Email, &x.Source, &x.Status, &x.Subscribed, &x.Unsubscribed); e != nil {
			return nil, 0, 0, e
		}
		total++
		if x.Status == "active" {
			active++
		}
		if status == "all" || x.Status == status {
			out = append(out, x)
		}
	}
	return out, active, total, r.Err()
}
