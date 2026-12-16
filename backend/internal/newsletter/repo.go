package newsletter

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bytedance/rss-pal/internal/util"
	"github.com/lib/pq"
)

type Store struct{ DB *sql.DB }

const issueCols = `select i.id,i.issue_number,i.slug,i.title,i.subtitle,i.editorial,i.sections_json,i.period_start,i.period_end,i.status,i.published_at,i.created_at,i.updated_at,(select count(*) from newsletter_items where issue_id=i.id)`

const issueDetail = issueCols + `,coalesce((select json_agg(t order by t.sort_order,t.id) from newsletter_items t where issue_id=i.id),'[]') from newsletter_issues i`

func scanIssue(r interface{ Scan(...any) error }, detail bool) (i Issue, e error) {
	var sections, items []byte
	args := []any{&i.ID, &i.IssueNumber, &i.Slug, &i.Title, &i.Subtitle, &i.Editorial, &sections, &i.PeriodStart, &i.PeriodEnd, &i.Status, &i.PublishedAt, &i.CreatedAt, &i.UpdatedAt, &i.ItemCount}
	if detail {
		args = append(args, &items)
	}
	if e = r.Scan(args...); e != nil {
		return
	}
	if e = json.Unmarshal(sections, &i.Sections); e != nil {
		return
	}
	sort.SliceStable(i.Sections, func(a, b int) bool { return i.Sections[a].SortOrder < i.Sections[b].SortOrder })
	if detail {
		e = json.Unmarshal(items, &i.Items)
	}
	return
}

func (s Store) List(ctx context.Context, public bool) ([]Issue, error) {
	rows, e := s.DB.QueryContext(ctx, issueCols+` from newsletter_issues i where not $1 or status='published' order by issue_number desc`, public)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Issue{}
	for rows.Next() {
		i, e := scanIssue(rows, false)
		if e != nil {
			return nil, e
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (s Store) Get(ctx context.Context, id int, slug string) (Issue, error) {
	where := "i.id=$1"
	var arg any = id
	if slug != "" {
		where = "i.slug=$1 and status='published'"
		arg = slug
	}
	i, e := scanIssue(s.DB.QueryRowContext(ctx, issueDetail+` where `+where, arg), true)
	if slug != "" {
		for j := range i.Items {
			t := &i.Items[j]
			t.ArticleID = nil
			t.NormalizedURL = ""
			if !Valid(t.URL) {
				t.URL = ""
			}
		}
	}
	return i, e
}

func (s Store) Create(ctx context.Context, i Issue, uid int) (int, error) {
	if i.PeriodEnd.IsZero() {
		i.PeriodEnd = time.Now()
	}
	if i.PeriodStart.IsZero() {
		i.PeriodStart = i.PeriodEnd.AddDate(0, 0, -7)
	}
	if !i.PeriodStart.Before(i.PeriodEnd) {
		return 0, Invalid
	}
	var id int
	e := s.DB.QueryRowContext(ctx, `with seq as (select nextval(pg_get_serial_sequence('newsletter_issues','id')) n)
insert into newsletter_issues(id,issue_number,slug,title,subtitle,sections_json,period_start,period_end,created_by)
select n,n,'weekly-'||n,$1,$2,$3,$4,$5,$6 from seq returning id`, i.Title, i.Subtitle, Defaults, i.PeriodStart, i.PeriodEnd, uid).Scan(&id)
	return id, e
}

var slugPattern = regexp.MustCompile("^[a-zA-Z0-9_-]{1,120}$")

func (s Store) Change(ctx context.Context, id, uid int, action string, i Issue, items []Item) (err error) {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var status, title string
	if e = tx.QueryRow("select status,title from newsletter_issues where id=$1 for update", id).Scan(&status, &title); e != nil {
		return e
	}
	switch action {
	case "update":
		if !slugPattern.MatchString(i.Slug) || !i.PeriodStart.Before(i.PeriodEnd) || len(i.Sections) == 0 || status == "published" && strings.TrimSpace(i.Title) == "" {
			return Invalid
		}
		keys := map[string]bool{}
		for _, k := range i.Sections {
			if k.Key == "" || keys[k.Key] {
				return Invalid
			}
			keys[k.Key] = true
		}
		b, e2 := json.Marshal(i.Sections)
		if e2 != nil {
			return e2
		}
		_, e = tx.Exec(`update newsletter_issues set title=$2,subtitle=$3,slug=$4,editorial=$5,sections_json=$6,period_start=$7,period_end=$8,updated_at=now() where id=$1`, id, i.Title, i.Subtitle, i.Slug, i.Editorial, string(b), i.PeriodStart, i.PeriodEnd)
	case "publish":
		if strings.TrimSpace(title) == "" {
			return Invalid
		}
		r, err := tx.Exec(`insert into newsletter_candidate_states(normalized_url,url,title,source_name,status,updated_by)
select normalized_url,url,title,source_name,'published',$2 from newsletter_items where issue_id=$1 order by normalized_url
on conflict(normalized_url) do update set status='published',updated_by=$2,updated_at=now()`, id, uid)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return Invalid
		}
		_, e = tx.Exec("update newsletter_issues set status='published',published_at=coalesce(published_at,now()),updated_at=now() where id=$1", id)
	case "unpublish":
		_, e = tx.Exec("update newsletter_issues set status='draft',published_at=null,updated_at=now() where id=$1", id)
	case "delete":
		if status == "published" {
			return Invalid
		}
		_, e = tx.Exec("delete from newsletter_issues where id=$1", id)
	case "reorder":
		for _, t := range items {
			r, err := tx.Exec("update newsletter_items set section_key=$3,sort_order=$4,updated_at=now() where issue_id=$1 and id=$2", id, t.ID, t.SectionKey, t.SortOrder)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n != 1 {
				return Invalid
			}
		}
	default:
		return Invalid
	}
	if e != nil {
		return e
	}
	return tx.Commit()
}

func SaveItem(tx *sql.Tx, id, itemID int, t Item, remove bool) (Item, error) {
	var published bool
	if e := tx.QueryRow("select status='published' from newsletter_issues where id=$1 for update", id).Scan(&published); e != nil {
		return t, e
	}
	if remove {
		var x int
		e := tx.QueryRow(`delete from newsletter_items where issue_id=$1 and id=$2 and (not $3 or exists(select 1 from newsletter_items where issue_id=$1 and id<>$2)) returning id`, id, itemID, published).Scan(&x)
		if e == sql.ErrNoRows && published {
			return t, Invalid
		}
		return t, e
	}
	if !Valid(t.URL) || strings.TrimSpace(t.Title) == "" {
		return t, Invalid
	}
	if t.SectionKey == "" {
		t.SectionKey = "ai"
	}
	if t.SourceOrigin == "" {
		t.SourceOrigin = "rss"
	}
	if t.Tags == nil {
		t.Tags = []string{}
	}
	t.NormalizedURL = util.NormalizeURL(t.URL)
	t.IssueID = id
	cols := "issue_id,normalized_url,url,title,source_name,author,published_at,section_key,summary,editor_comment,tags,ai_score,community_score,like_count,save_count,reader_count,source_origin,article_id"
	args := []any{id, t.NormalizedURL, t.URL, t.Title, t.SourceName, t.Author, t.PublishedAt, t.SectionKey, t.Summary, t.EditorComment, pq.Array(t.Tags), t.AIScore, t.CommunityScore, t.LikeCount, t.SaveCount, t.ReaderCount, t.SourceOrigin, t.ArticleID}
	params := "$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18"
	q := "insert into newsletter_items(" + cols + ",sort_order) values(" + params + ",(select coalesce(max(sort_order)+1,0) from newsletter_items where issue_id=$1))"
	if itemID != 0 {
		q = "update newsletter_items set (" + cols + ")=(" + params + "),updated_at=now() where issue_id=$1 and id=$19"
		args = append(args, itemID)
	}
	e := tx.QueryRow(q+" returning id,sort_order", args...).Scan(&t.ID, &t.SortOrder)
	return t, e
}
