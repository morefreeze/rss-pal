package useranalytics

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lib/pq"
)

var ErrBusy = errors.New("user analytics busy")
var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

type cacheKey struct {
	days    int
	exclude bool
}
type cacheEntry struct {
	data    []byte
	expires time.Time
}
type Service struct {
	db                       *sql.DB
	cacheTTL                 time.Duration
	mu                       sync.Mutex
	cache                    map[cacheKey]cacheEntry
	overviewSlots, listSlots chan struct{}
	now                      func() time.Time
}
type Option func(*Service)

func WithCacheTTL(d time.Duration) Option { return func(s *Service) { s.cacheTTL = d } }
func NewService(db *sql.DB, options ...Option) *Service {
	s := &Service{db: db, cacheTTL: 15 * time.Second, cache: make(map[cacheKey]cacheEntry), overviewSlots: make(chan struct{}, 2), listSlots: make(chan struct{}, 2), now: time.Now}
	for _, o := range options {
		o(s)
	}
	return s
}
func midnight(now time.Time) time.Time {
	n := now.In(beijing)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, beijing)
}
func activityFloor(today time.Time, days int) time.Time {
	back := days - 1
	if back < 37 {
		back = 37
	}
	return today.AddDate(0, 0, -back).UTC()
}

// activitySQL emits eight branches for seven sources: login and token use must
// remain separate. Floors and optional page IDs are pushed into every branch.
func activitySQL(floor, ids string, aggregate bool) string {
	sources := []struct {
		table, id, col, extra string
		aware                 bool
	}{
		{"reading_history", "user_id", "opened_at", "", true},
		{"reading_progress", "user_id", "last_read_at", "", false},
		{"playback_progress", "user_id", "last_played_at", "", false},
		{"article_events", "user_id", "occurred_at", " AND event_type <> 'exposure'", false},
		{"explore_article_events", "user_id", "occurred_at", " AND event_type <> 'exposure'", false},
		{"feeds", "owner_id", "created_at", " AND COALESCE(feed_type,'rss') NOT IN ('clip','oneoff_link_set')", false},
		{"refresh_tokens", "user_id", "created_at", "", false},
		{"refresh_tokens", "user_id", "last_used_at", "", false},
	}
	branches := make([]string, 0, 8)
	for _, b := range sources {
		ts := b.col
		bound := floor
		if !b.aware {
			ts = "(" + ts + " AT TIME ZONE current_setting('TIMEZONE'))"
			bound = "(" + floor + "::timestamptz AT TIME ZONE current_setting('TIMEZONE'))"
		}
		where := b.id + " IS NOT NULL AND " + b.col + " IS NOT NULL" + b.extra
		if floor != "" {
			where += " AND " + b.col + " >= " + bound
		}
		if ids != "" {
			where += " AND " + b.id + " = ANY(" + ids + ")"
		}
		if aggregate {
			ts = "MAX(" + ts + ")"
		}
		branch := "SELECT " + b.id + " AS user_id, " + ts + " AS ts FROM " + b.table + " WHERE " + where
		if aggregate {
			branch += " GROUP BY " + b.id
		}
		branches = append(branches, branch)
	}
	return strings.Join(branches, " UNION ALL ")
}

const realFeed = `COALESCE(f.feed_type,'rss') NOT IN ('clip','oneoff_link_set')`
const activeFeed = `COALESCE(f.status,'active') = 'active' AND COALESCE(f.is_active,true)`
const onboarded = `NOT (COALESCE(u.nickname_setup_required,false) AND COALESCE(u.nickname,'') = '' AND u.nickname_prompted_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_identities ai WHERE ai.user_id=u.id AND ai.provider='qq' AND COALESCE(ai.display_name,'') <> ''))`

func (s *Service) Overview(parent context.Context, days int, exclude bool) (Overview, error) {
	out := Overview{DailySeries: []DailyPoint{}, Milestones: []Milestone{}, IdentityBreakdown: []IdentityCount{}}
	if days != 7 && days != 30 && days != 90 {
		return out, errors.New("invalid days")
	}
	now := s.now().UTC()
	key := cacheKey{days, exclude}
	s.mu.Lock()
	entry, ok := s.cache[key]
	s.mu.Unlock()
	if s.cacheTTL > 0 && ok && now.Before(entry.expires) {
		err := json.Unmarshal(entry.data, &out)
		return out, err
	}
	select {
	case s.overviewSlots <- struct{}{}:
		defer func() { <-s.overviewSlots }()
	default:
		return out, ErrBusy
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SET LOCAL statement_timeout = '7500ms'`); err != nil {
		return out, err
	}
	today := midnight(now)
	cte := `WITH scoped AS (SELECT u.id, ((u.created_at AT TIME ZONE current_setting('TIMEZONE')) AT TIME ZONE 'Asia/Shanghai')::date AS reg_day FROM users u WHERE NOT $2 OR NOT COALESCE(u.is_admin,false)), raw_activity AS (` + activitySQL("$1", "", false) + `), activity AS (SELECT DISTINCT a.user_id,(a.ts AT TIME ZONE 'Asia/Shanghai')::date AS day FROM raw_activity a JOIN scoped u ON u.id=a.user_id WHERE a.ts < (($3::date + interval '1 day') AT TIME ZONE 'Asia/Shanghai')), params AS (SELECT $3::date AS today), summary AS (SELECT
 (SELECT COUNT(*) FROM users) AS total_users,
 (SELECT COUNT(*) FROM users WHERE NOT COALESCE(is_admin,false)) AS regular_users,
 (SELECT COUNT(*) FROM users WHERE COALESCE(is_admin,false)) AS admin_users,
 COUNT(scoped.id) AS scoped_users,
 COUNT(*) FILTER(WHERE reg_day=today) AS new_today,
 COUNT(*) FILTER(WHERE reg_day=today-1) AS new_yesterday,
 COUNT(*) FILTER(WHERE reg_day BETWEEN today-6 AND today) AS new_7d,
 COUNT(*) FILTER(WHERE reg_day BETWEEN today-13 AND today-7) AS new_prev_7d,
 COUNT(*) FILTER(WHERE reg_day BETWEEN today-29 AND today) AS new_30d,
 (SELECT COUNT(DISTINCT user_id) FROM activity WHERE day=today) AS dau,
 (SELECT COUNT(DISTINCT user_id) FROM activity WHERE day BETWEEN today-6 AND today) AS wau,
 (SELECT COUNT(DISTINCT user_id) FROM activity WHERE day BETWEEN today-29 AND today) AS mau
 FROM params LEFT JOIN scoped ON true GROUP BY today), retention AS (SELECT 30 AS cohort_window_days,
 COUNT(*) FILTER(WHERE reg_day BETWEEN today-31 AND today-2) AS d1_eligible,
 COUNT(*) FILTER(WHERE reg_day BETWEEN today-31 AND today-2 AND EXISTS(SELECT 1 FROM activity a WHERE a.user_id=u.id AND a.day=reg_day+1)) AS d1_retained,
 COUNT(*) FILTER(WHERE reg_day BETWEEN today-37 AND today-8) AS w1_eligible,
 COUNT(*) FILTER(WHERE reg_day BETWEEN today-37 AND today-8 AND EXISTS(SELECT 1 FROM activity a WHERE a.user_id=u.id AND a.day BETWEEN reg_day+1 AND reg_day+7)) AS w1_retained,
 COUNT(*) FILTER(WHERE reg_day BETWEEN today-37 AND today-8) AS d7_eligible,
 COUNT(*) FILTER(WHERE reg_day BETWEEN today-37 AND today-8 AND EXISTS(SELECT 1 FROM activity a WHERE a.user_id=u.id AND a.day=reg_day+7)) AS d7_retained
 FROM scoped u CROSS JOIN params), daily AS (SELECT to_char(d,'YYYY-MM-DD') AS day,
 (SELECT COUNT(*) FROM scoped WHERE reg_day=d::date) AS new_users,
 (SELECT COUNT(*) FROM scoped WHERE reg_day<=d::date OR reg_day IS NULL) AS cumulative_users,
 (SELECT COUNT(*) FROM activity WHERE day=d::date) AS active_users
 FROM params CROSS JOIN generate_series(today-($4::int-1),today,interval '1 day') d), identities AS (
 SELECT ai.provider,COUNT(DISTINCT ai.user_id) AS users FROM account_identities ai JOIN scoped u ON u.id=ai.user_id GROUP BY ai.provider
 UNION ALL SELECT 'password_only',COUNT(*) FROM scoped u WHERE NOT EXISTS(SELECT 1 FROM account_identities ai WHERE ai.user_id=u.id) HAVING COUNT(*)>0), adoption AS (SELECT
 (SELECT COUNT(*) FROM feeds f JOIN scoped u ON f.owner_id=u.id WHERE ` + realFeed + `) AS total_personal_feeds,
 (SELECT COUNT(*) FROM feeds f JOIN scoped u ON f.owner_id=u.id WHERE ` + realFeed + ` AND ` + activeFeed + `) AS active_personal_feeds,
 (SELECT COUNT(*) FROM scoped u WHERE EXISTS(SELECT 1 FROM invite_codes ic WHERE ic.used_by=u.id)) AS invite_code_users,
 (SELECT COUNT(*) FROM scoped u WHERE EXISTS(SELECT 1 FROM article_shares sh WHERE sh.created_by=u.id)) AS share_users,
 (SELECT COUNT(*) FROM scoped u WHERE EXISTS(SELECT 1 FROM mobile_push_subscriptions mp WHERE mp.user_id=u.id)) AS mobile_push_users)
 SELECT json_build_object('summary',(SELECT row_to_json(summary) FROM summary),'retention',(SELECT row_to_json(retention) FROM retention),
 'daily_series',COALESCE((SELECT json_agg(daily ORDER BY day) FROM daily),'[]'::json),
 'identity_breakdown',COALESCE((SELECT json_agg(identities ORDER BY users DESC,provider ASC) FROM identities),'[]'::json),
 'adoption',(SELECT row_to_json(adoption) FROM adoption),
 'milestones',json_build_array(
 json_build_object('key','registered','label','累计注册','users',(SELECT COUNT(*) FROM scoped)),
 json_build_object('key','subscribed','label','已添加订阅源','users',(SELECT COUNT(*) FROM scoped u WHERE EXISTS(SELECT 1 FROM feeds f WHERE f.owner_id=u.id AND ` + realFeed + `))),
 json_build_object('key','reading','label','产生过阅读或播放','users',(SELECT COUNT(*) FROM scoped u WHERE EXISTS(SELECT 1 FROM reading_history rh WHERE rh.user_id=u.id) OR EXISTS(SELECT 1 FROM reading_progress rp WHERE rp.user_id=u.id AND rp.last_read_at IS NOT NULL) OR EXISTS(SELECT 1 FROM playback_progress pp WHERE pp.user_id=u.id AND pp.last_played_at IS NOT NULL))),
 json_build_object('key','onboarded','label','完成资料引导','users',(SELECT COUNT(*) FROM users u JOIN scoped sc ON sc.id=u.id WHERE ` + onboarded + `)),
 json_build_object('key','active_30d','label','近30天活跃','users',(SELECT mau FROM summary))))`
	var data []byte
	if err = tx.QueryRowContext(ctx, cte, activityFloor(today, days), exclude, today.Format("2006-01-02"), days).Scan(&data); err != nil {
		return out, err
	}
	if err = json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	out.GeneratedAt = now
	out.Timezone = "Asia/Shanghai"
	out.Days = days
	out.ExcludeAdmins = exclude
	if err = tx.Commit(); err != nil {
		return out, err
	}
	if s.cacheTTL > 0 {
		data, err = json.Marshal(out)
		if err != nil {
			return out, err
		}
		s.mu.Lock()
		s.cache[key] = cacheEntry{data, now.Add(s.cacheTTL)}
		s.mu.Unlock()
	}
	return out, nil
}

func (s *Service) List(parent context.Context, p ListParams) (UserList, error) {
	out := UserList{Limit: p.Limit, Offset: p.Offset, Items: []UserItem{}}
	orders := map[string]string{"created_desc": "u.created_at DESC NULLS LAST, u.id DESC", "feeds_desc": "feed_count DESC, u.id DESC", "last_active_desc": "last_active_at DESC NULLS LAST, u.id DESC"}
	order, ok := orders[p.Sort]
	if !ok || p.Limit < 1 || p.Limit > 50 || p.Offset < 0 || p.Offset > 100000 {
		return out, errors.New("invalid list parameters")
	}
	select {
	case s.listSlots <- struct{}{}:
		defer func() { <-s.listSlots }()
	default:
		return out, ErrBusy
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SET LOCAL statement_timeout = '4500ms'`); err != nil {
		return out, err
	}
	args := []any{p.ExcludeAdmins}
	where := `(NOT $1 OR NOT COALESCE(u.is_admin,false))`
	add := func(value any) string { args = append(args, value); return fmt.Sprintf("$%d", len(args)) }
	if p.Q != "" {
		pattern := add("%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(p.Q) + "%")
		search := `u.username ILIKE ` + pattern + ` ESCAPE '\' OR u.nickname ILIKE ` + pattern + ` ESCAPE '\' OR EXISTS(SELECT 1 FROM account_identities ai WHERE ai.user_id=u.id AND ai.provider='qq' AND ai.display_name ILIKE ` + pattern + ` ESCAPE '\')`
		if id, e := strconv.ParseInt(p.Q, 10, 32); e == nil && id > 0 {
			search += " OR u.id=" + add(id)
		}
		where += " AND (" + search + ")"
	}
	prefix := ""
	switch p.Segment {
	case "all":
	case "subscribed", "no_feeds":
		exists := `EXISTS(SELECT 1 FROM feeds f WHERE f.owner_id=u.id AND ` + realFeed + `)`
		if p.Segment == "no_feeds" {
			exists = "NOT " + exists
		}
		where += " AND " + exists
	case "active_7d", "inactive_30d":
		back := 6
		if p.Segment == "inactive_30d" {
			back = 29
		}
		floor := add(midnight(s.now()).AddDate(0, 0, -back).UTC())
		ceiling := add(midnight(s.now()).AddDate(0, 0, 1).UTC())
		prefix = `WITH recent AS (` + activitySQL(floor, "", false) + `) `
		exists := `EXISTS(SELECT 1 FROM recent a WHERE a.user_id=u.id AND a.ts < ` + ceiling + `)`
		if p.Segment == "inactive_30d" {
			exists = "NOT " + exists
		}
		where += " AND " + exists
	default:
		return out, errors.New("invalid segment")
	}
	if err = tx.QueryRowContext(ctx, prefix+`SELECT COUNT(*) FROM users u WHERE `+where, args...).Scan(&out.Total); err != nil {
		return out, err
	}
	lastJoin := ""
	lastSelect := ""
	if p.Sort == "last_active_desc" {
		if prefix == "" {
			prefix = "WITH "
		} else {
			prefix = strings.TrimSuffix(prefix, " ") + ", "
		}
		prefix += `last_activity AS (SELECT user_id,MAX(ts) AS last_active_at FROM (` + activitySQL("", "", true) + `) a GROUP BY user_id) `
		lastJoin = ` LEFT JOIN last_activity la ON la.user_id=u.id`
		lastSelect = `,la.last_active_at`
	}
	feedSelect := ""
	if p.Sort == "feeds_desc" {
		feedSelect = `,(SELECT COUNT(*) FROM feeds f WHERE f.owner_id=u.id AND ` + realFeed + `) AS feed_count`
	}
	limit := add(p.Limit)
	offset := add(p.Offset)
	rows, err := tx.QueryContext(ctx, prefix+`SELECT u.id,COALESCE(u.username,''),COALESCE(NULLIF(u.nickname,''),(SELECT ai.display_name FROM account_identities ai WHERE ai.user_id=u.id AND ai.provider='qq' LIMIT 1),''),COALESCE(u.is_admin,false),(u.created_at AT TIME ZONE current_setting('TIMEZONE'))`+lastSelect+feedSelect+` FROM users u`+lastJoin+` WHERE `+where+` ORDER BY `+order+` LIMIT `+limit+` OFFSET `+offset, args...)
	if err != nil {
		return out, err
	}
	ids := []int64{}
	for rows.Next() {
		item := UserItem{Providers: []string{}}
		dest := []any{&item.ID, &item.Username, &item.DisplayName, &item.IsAdmin, &item.CreatedAt}
		if lastSelect != "" {
			dest = append(dest, &item.LastActiveAt)
		}
		if feedSelect != "" {
			dest = append(dest, &item.FeedCount)
		}
		if err = rows.Scan(dest...); err != nil {
			rows.Close()
			return out, err
		}
		if item.CreatedAt != nil {
			v := item.CreatedAt.UTC()
			item.CreatedAt = &v
		}
		out.Items = append(out.Items, item)
		ids = append(ids, int64(item.ID))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	if len(ids) > 0 {
		query := `WITH last_activity AS (SELECT user_id,MAX(ts) AS last_active_at FROM (` + activitySQL("", "$1", true) + `) a GROUP BY user_id) SELECT u.id,la.last_active_at,
 ARRAY(SELECT DISTINCT ai.provider FROM account_identities ai WHERE ai.user_id=u.id ORDER BY ai.provider),
 (SELECT COUNT(*) FROM reading_history rh WHERE rh.user_id=u.id),
 (SELECT COUNT(*) FROM feeds f WHERE f.owner_id=u.id AND ` + realFeed + `),
 (SELECT COUNT(*) FROM feeds f WHERE f.owner_id=u.id AND ` + realFeed + ` AND ` + activeFeed + `) FROM users u LEFT JOIN last_activity la ON la.user_id=u.id WHERE u.id=ANY($1)`
		rows, err = tx.QueryContext(ctx, query, pq.Array(ids))
		if err != nil {
			return out, err
		}
		index := map[int]int{}
		for i, item := range out.Items {
			index[item.ID] = i
		}
		for rows.Next() {
			var id, read, feeds, active int
			var last *time.Time
			providers := []string{}
			if err = rows.Scan(&id, &last, pq.Array(&providers), &read, &feeds, &active); err != nil {
				rows.Close()
				return out, err
			}
			item := &out.Items[index[id]]
			if last != nil {
				v := last.UTC()
				last = &v
			}
			item.LastActiveAt = last
			item.Providers = orderProviders(providers)
			item.ReadCount = read
			item.FeedCount = feeds
			item.ActiveFeedCount = active
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return out, err
		}
	}
	return out, tx.Commit()
}
func orderProviders(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, p := range []string{"email", "qq", "github", "google", "apple"} {
		for _, v := range in {
			if v == p && !seen[v] {
				out = append(out, v)
				seen[v] = true
			}
		}
	}
	for _, v := range in {
		if !seen[v] {
			out = append(out, v)
			seen[v] = true
		}
	}
	return out
}
