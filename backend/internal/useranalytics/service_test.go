package useranalytics

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestAdminUsersProviderOrder(t *testing.T) {
	got := orderProviders([]string{"apple", "email", "github", "google", "qq", "qq", "zeta"})
	if strings.Join(got, ",") != "email,qq,github,google,apple,zeta" {
		t.Fatal(got)
	}
	if got := orderProviders(nil); got == nil || len(got) != 0 {
		t.Fatal(got)
	}
}

func TestAdminUsersPoolProtection(t *testing.T) {
	s := NewService(nil, WithCacheTTL(0))
	s.overviewSlots <- struct{}{}
	s.overviewSlots <- struct{}{}
	if _, err := s.Overview(context.Background(), 7, false); !errors.Is(err, ErrBusy) {
		t.Fatalf("overview: %v", err)
	}
	s.listSlots <- struct{}{}
	s.listSlots <- struct{}{}
	if _, err := s.List(context.Background(), ListParams{Limit: 20, Sort: "created_desc", Segment: "all"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("list: %v", err)
	}
}

func TestAdminUsersSQLStrategy(t *testing.T) {
	sql := activitySQL("$1", "", true)
	if strings.Count(sql, "GROUP BY") != 8 {
		t.Fatalf("branches must aggregate independently: %s", sql)
	}
	if strings.Contains(sql, "opened_at AT TIME ZONE current_setting") {
		t.Fatal("timestamptz normalized twice")
	}
	if strings.Count(sql, " >= ") != 8 {
		t.Fatal("floor not pushed into every branch")
	}
	if strings.Contains(sql, "COALESCE(last_used_at") {
		t.Fatal("refresh timestamp collapse")
	}
	floor := activityFloor(time.Date(2026, 12, 11, 0, 0, 0, 0, beijing), 7)
	if floor.Format(time.RFC3339) != "2026-11-03T16:00:00Z" {
		t.Fatal(floor)
	}
}

func analyticsExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}
func analyticsUser(t *testing.T, db *sql.DB, name string, created time.Time, admin any) int {
	t.Helper()
	var id int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash,created_at,is_admin) VALUES($1,'unused',$2,$3) RETURNING id`, name, created.UTC(), admin).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAdminUsersRetentionExactEndpoints(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	s := NewService(db, WithCacheTTL(0))
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	today := midnight(now)
	// Every endpoint and its adjacent excluded day is evaluated in isolation
	// via the change in totals, so symmetric off-by-one errors cannot cancel.
	prior := Retention{}
	for _, tc := range []struct {
		back       int
		w1Only     bool
		d1, w1, d7 int
	}{{31, false, 1, 1, 1}, {32, false, 0, 1, 1}, {2, false, 1, 0, 0}, {1, false, 0, 0, 0}, {37, false, 0, 1, 1}, {38, false, 0, 0, 0}, {8, false, 1, 1, 1}, {7, false, 1, 0, 0}, {20, true, 1, 1, 0}} {
		name := fmt.Sprintf("endpoint-%d", tc.back)
		id := analyticsUser(t, db, name, today.AddDate(0, 0, -tc.back), false)
		visits := []int{1, 7}
		if tc.w1Only {
			visits = []int{3}
		}
		for _, day := range visits {
			analyticsExec(t, db, `INSERT INTO reading_history(user_id,explore_article_key,opened_at) VALUES($1,$2,$3)`, id, fmt.Sprintf("visit-%d", day), today.AddDate(0, 0, -tc.back+day).Add(time.Hour).UTC())
		}
		o, err := s.Overview(context.Background(), 7, false)
		if err != nil {
			t.Fatal(err)
		}
		r := o.Retention
		retainedD1 := tc.d1
		if tc.w1Only {
			retainedD1 = 0
		}
		if r.D1Eligible-prior.D1Eligible != tc.d1 || r.D1Retained-prior.D1Retained != retainedD1 || r.W1Eligible-prior.W1Eligible != tc.w1 || r.W1Retained-prior.W1Retained != tc.w1 || r.D7Eligible-prior.D7Eligible != tc.w1 || r.D7Retained-prior.D7Retained != tc.d7 {
			t.Fatalf("registration today-%d w1Only=%v: prior=%+v got=%+v", tc.back, tc.w1Only, prior, r)
		}
		prior = r
	}
	if prior.D1Eligible != 5 || prior.D1Retained != 4 || prior.W1Eligible != 5 || prior.W1Retained != 5 || prior.D7Eligible != 5 || prior.D7Retained != 4 {
		t.Fatalf("final cohorts: %+v", prior)
	}
}

func TestAdminUsersNewWindowExactEndpoints(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	s := NewService(db, WithCacheTTL(0))
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	today := midnight(now)
	for _, back := range []int{0, 6, 7, 13, 14, 29, 30} {
		analyticsUser(t, db, fmt.Sprintf("window-%d", back), today.AddDate(0, 0, -back), false)
	}
	for _, days := range []int{7, 30, 90} {
		o, err := s.Overview(context.Background(), days, false)
		if err != nil {
			t.Fatal(err)
		}
		if o.Summary.New7D != 2 || o.Summary.NewPrev7D != 2 || o.Summary.New30D != 6 || o.Summary.NewToday != 1 || o.Summary.NewYesterday != 0 {
			t.Fatalf("days=%d summary=%+v", days, o.Summary)
		}
	}
}

func TestAdminUsersCalendarAndRetention(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	s := NewService(db, WithCacheTTL(0))
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	today := midnight(now)
	before := analyticsUser(t, db, "before-midnight", time.Date(2026, 12, 10, 15, 59, 0, 0, time.UTC), nil)
	after := analyticsUser(t, db, "after-midnight", time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC), false)
	analyticsUser(t, db, "administrator", today, true)
	analyticsExec(t, db, `INSERT INTO reading_history(user_id,explore_article_key,opened_at) VALUES($1,'before',$2),($3,'after',$4)`, before, time.Date(2026, 12, 10, 15, 59, 0, 0, time.UTC), after, time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC))
	analyticsExec(t, db, `INSERT INTO reading_progress(user_id,last_read_at) VALUES($1,$2),($3,$4),(NULL,NULL)`, before, time.Date(2026, 12, 10, 15, 59, 0, 0, time.UTC), after, time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC))
	analyticsExec(t, db, `INSERT INTO playback_progress(user_id,last_played_at) VALUES(NULL,NULL)`)
	cohort := analyticsUser(t, db, "mature", today.AddDate(0, 0, -30), false)
	analyticsExec(t, db, `INSERT INTO refresh_tokens(user_id,token_hash,created_at,last_used_at,expires_at) VALUES($1,'dual',$2,$3,$4)`, cohort, today.AddDate(0, 0, -29).UTC(), today.AddDate(0, 0, -23).UTC(), today.AddDate(0, 0, 1).UTC())
	analyticsUser(t, db, "immature-d1", today.AddDate(0, 0, -1), false)
	analyticsUser(t, db, "immature-d7", today.AddDate(0, 0, -7), false)
	o, err := s.Overview(context.Background(), 7, true)
	if err != nil {
		t.Fatal(err)
	}
	if o.Summary.TotalUsers != 6 || o.Summary.AdminUsers != 1 || o.Summary.RegularUsers != 5 || o.Summary.ScopedUsers != 5 || o.Summary.NewToday != 1 || o.Summary.NewYesterday != 2 || o.Summary.DAU != 1 || o.Summary.WAU != 2 || o.Summary.MAU != 3 {
		t.Fatalf("summary: %+v", o.Summary)
	}
	if o.Retention.D1Eligible != 2 || o.Retention.D1Retained != 1 || o.Retention.W1Eligible != 1 || o.Retention.W1Retained != 1 || o.Retention.D7Eligible != 1 || o.Retention.D7Retained != 1 {
		t.Fatalf("retention: %+v", o.Retention)
	}
	if o.DailySeries[5].ActiveUsers != 1 || o.DailySeries[6].ActiveUsers != 1 || o.DailySeries[6].CumulativeUsers != 5 {
		t.Fatalf("daily: %+v", o.DailySeries)
	}
	all, err := s.Overview(context.Background(), 90, false)
	if err != nil || all.Summary.ScopedUsers != 6 || all.Summary.MAU != o.Summary.MAU || len(all.DailySeries) != 90 {
		t.Fatalf("all: %+v %v", all, err)
	}
}

func TestAdminUsersActivitySourcesAndDirectory(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	s := NewService(db, WithCacheTTL(0))
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	today := midnight(now)
	passive := analyticsUser(t, db, "passive", today.AddDate(0, 0, -60), false)
	qq := analyticsUser(t, db, `literal%_\name`, today.AddDate(0, 0, -60), nil)
	playback := analyticsUser(t, db, "playback", today.AddDate(0, 0, -60), false)
	feedOwner := analyticsUser(t, db, "feed-owner", today.AddDate(0, 0, -60), false)
	token := analyticsUser(t, db, "token", today.AddDate(0, 0, -60), false)
	unknown := analyticsUser(t, db, "unknown", today.AddDate(0, 0, -60), false)
	analyticsExec(t, db, `UPDATE users SET created_at=NULL WHERE id=$1`, unknown)
	analyticsExec(t, db, `UPDATE users SET nickname_setup_required=true WHERE id IN ($1,$2)`, passive, qq)
	analyticsExec(t, db, `INSERT INTO account_identities(provider,subject,user_id,display_name) VALUES('qq','secret-subject',$1,'QQ昵称'),('email','secret-email',$1,''),('github','secret-github',$1,'')`, qq)
	analyticsExec(t, db, `INSERT INTO feeds(url,owner_id,feed_type,created_at) VALUES('https://clip',$1,'clip',$2),('https://oneoff',$1,'oneoff_link_set',$2)`, passive, now)
	var feed, article int
	if err := db.QueryRow(`INSERT INTO feeds(url,owner_id,created_at) VALUES('https://real',$1,$2) RETURNING id`, feedOwner, now).Scan(&feed); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url) VALUES($1,'t','https://article') RETURNING id`, feed).Scan(&article); err != nil {
		t.Fatal(err)
	}
	analyticsExec(t, db, `INSERT INTO article_events(user_id,article_id,event_type,occurred_at) VALUES($1,$2,'exposure',$3),($4,$2,'click',$3)`, passive, article, now, qq)
	analyticsExec(t, db, `INSERT INTO explore_article_events(user_id,event_type,occurred_at) VALUES($1,'exposure',$2),($3,'click',$2)`, passive, now, qq)
	analyticsExec(t, db, `INSERT INTO playback_progress(user_id,article_id,last_played_at) VALUES($1,$2,$3)`, playback, article, now)
	analyticsExec(t, db, `INSERT INTO refresh_tokens(user_id,token_hash,created_at,last_used_at,expires_at) VALUES($1,'source',$2,$3,$4)`, token, today.AddDate(0, 0, -40).UTC(), now, today.AddDate(0, 0, 1).UTC())
	analyticsExec(t, db, `INSERT INTO reading_history(user_id,explore_article_key,opened_at) VALUES($1,'read', $2)`, qq, now)
	analyticsExec(t, db, `INSERT INTO invite_codes(code,used_by) VALUES('analytics-invite-1',$1),('analytics-invite-2',$1)`, qq)
	analyticsExec(t, db, `INSERT INTO article_shares(public_id,article_id,created_by,snapshot) VALUES('analytics-share',$1,$2,'{}')`, article, qq)
	analyticsExec(t, db, `INSERT INTO mobile_push_subscriptions(endpoint,user_id,auth,p256dh) VALUES('secret-endpoint',$1,'secret-auth','secret-key')`, qq)
	o, err := s.Overview(context.Background(), 7, false)
	if err != nil {
		t.Fatal(err)
	}
	if o.Adoption.InviteCodeUsers != 1 || o.Adoption.ShareUsers != 1 || o.Adoption.MobilePushUsers != 1 {
		t.Fatalf("adoption: %+v", o.Adoption)
	}
	if o.Summary.DAU != 4 || o.Adoption.TotalPersonalFeeds != 1 || o.Adoption.ActivePersonalFeeds != 1 || o.DailySeries[6].CumulativeUsers != 6 {
		t.Fatalf("overview: %+v", o)
	}
	if o.Milestones[3].Users != 5 || o.Milestones[2].Users != 2 {
		t.Fatalf("milestones: %+v", o.Milestones)
	}
	if len(o.IdentityBreakdown) != 4 || o.IdentityBreakdown[0].Provider != "password_only" || o.IdentityBreakdown[0].Users != 5 {
		t.Fatalf("identities: %+v", o.IdentityBreakdown)
	}
	call := func(p ListParams) UserList {
		t.Helper()
		r, e := s.List(context.Background(), p)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	base := ListParams{Sort: "created_desc", Segment: "all", Limit: 50}
	for _, q := range []string{`%_\`, "QQ昵称", fmt.Sprint(qq)} {
		p := base
		p.Q = q
		r := call(p)
		if r.Total != 1 || len(r.Items) != 1 || r.Items[0].ID != qq || r.Items[0].DisplayName != "QQ昵称" || strings.Join(r.Items[0].Providers, ",") != "email,qq,github" || r.Items[0].ReadCount != 1 {
			t.Fatalf("q=%q %+v", q, r)
		}
	}
	p := base
	p.Q = "2147483648"
	if r := call(p); r.Total != 0 || r.Items == nil {
		t.Fatalf("overflow: %+v", r)
	}
	for _, tc := range []struct {
		segment string
		count   int
	}{{"active_7d", 4}, {"inactive_30d", 2}, {"subscribed", 1}, {"no_feeds", 5}} {
		p := base
		p.Segment = tc.segment
		if r := call(p); r.Total != tc.count {
			t.Fatalf("%s: %+v", tc.segment, r)
		}
	}
	for _, sort := range []string{"created_desc", "feeds_desc", "last_active_desc"} {
		p := base
		p.Sort = sort
		r := call(p)
		if len(r.Items) != 6 {
			t.Fatal(r)
		}
		if sort == "feeds_desc" && r.Items[0].ID != feedOwner {
			t.Fatal(r)
		}
		if sort == "last_active_desc" && (r.Items[4].LastActiveAt != nil || r.Items[5].ID != passive) {
			t.Fatal(r)
		}
		for _, item := range r.Items {
			if item.Providers == nil {
				t.Fatal("null providers")
			}
		}
		p.Limit = 1
		p.Offset = 1
		if one := call(p); len(one.Items) != 1 || one.Items[0].ID != r.Items[1].ID || one.Total != 6 {
			t.Fatalf("pagination: %+v", one)
		}
	}
	// A future token use must not erase a legitimate activity within a segment window.
	analyticsExec(t, db, `INSERT INTO refresh_tokens(user_id,token_hash,created_at,last_used_at,expires_at) VALUES($1,'future',$2,$3,$4)`, passive, now, now.AddDate(0, 0, 2), now.AddDate(0, 0, 3))
	p = base
	p.Segment = "active_7d"
	p.Sort = "last_active_desc"
	if r := call(p); r.Total != 5 {
		t.Fatalf("future timestamp: %+v", r)
	}
	p = base
	p.Offset = 100
	if r := call(p); r.Total != 6 || len(r.Items) != 0 {
		t.Fatal(r)
	}
}

func TestAdminUsersNonUTCDatabaseTimezone(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	db.SetMaxOpenConns(1)
	analyticsExec(t, db, `SET TIME ZONE 'America/New_York'`)
	// Naive values reflect the database session, not a hardcoded UTC assumption.
	var id int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash,created_at) VALUES('session-timezone','unused',('2026-12-10 16:00:00+00'::timestamptz AT TIME ZONE current_setting('TIMEZONE'))) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	analyticsExec(t, db, `INSERT INTO reading_progress(user_id,last_read_at) VALUES($1,('2026-12-10 16:00:00+00'::timestamptz AT TIME ZONE current_setting('TIMEZONE')))`, id)
	analyticsExec(t, db, `INSERT INTO reading_history(user_id,explore_article_key,opened_at) VALUES($1,'aware','2026-12-10 15:59:00+00')`, id)
	s := NewService(db, WithCacheTTL(0))
	s.now = func() time.Time { return time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC) }
	o, err := s.Overview(context.Background(), 7, false)
	if err != nil {
		t.Fatal(err)
	}
	if o.Summary.NewToday != 1 || o.Summary.DAU != 1 || o.DailySeries[5].ActiveUsers != 1 {
		t.Fatalf("timezone: %+v", o)
	}
	r, err := s.List(context.Background(), ListParams{Limit: 20, Segment: "all", Sort: "last_active_desc"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Items[0].CreatedAt.Format(time.RFC3339) != "2026-12-10T16:00:00Z" || r.Items[0].LastActiveAt.Format(time.RFC3339) != "2026-12-10T16:00:00Z" {
		t.Fatalf("timestamps: %+v", r)
	}
}

func TestAdminUsersErrorsAndCacheExpiry(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	s := NewService(db, WithCacheTTL(time.Second))
	now := time.Now()
	s.now = func() time.Time { return now }
	if _, err := s.Overview(context.Background(), 7, false); err != nil {
		t.Fatal(err)
	}
	analyticsExec(t, db, `INSERT INTO users(username,password_hash) VALUES('after-expiry','unused')`)
	now = now.Add(2 * time.Second)
	o, err := s.Overview(context.Background(), 7, false)
	if err != nil || o.Summary.TotalUsers != 1 {
		t.Fatalf("expiry: %+v %v", o, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Overview(ctx, 90, false); err == nil {
		t.Fatal("canceled overview succeeded")
	}
	if _, err := s.List(ctx, ListParams{Limit: 20, Segment: "all", Sort: "created_desc"}); err == nil {
		t.Fatal("canceled list succeeded")
	}
	if len(s.overviewSlots) != 0 || len(s.listSlots) != 0 {
		t.Fatal("leaked slot")
	}
	if _, err := s.Overview(context.Background(), 1, false); err == nil {
		t.Fatal("invalid days")
	}
	for _, p := range []ListParams{{Limit: 0, Sort: "created_desc"}, {Limit: 20, Sort: "invalid"}, {Limit: 20, Sort: "created_desc", Segment: "invalid"}} {
		if _, err := s.List(context.Background(), p); err == nil {
			t.Fatal("invalid list")
		}
	}
}

func TestAdminUsersEmptyAndCache(t *testing.T) {
	db, done := testdb.New(t)
	defer done()
	s := NewService(db)
	o, err := s.Overview(context.Background(), 7, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.DailySeries) != 7 || o.Summary.TotalUsers != 0 {
		t.Fatalf("%+v", o)
	}
	b, _ := json.Marshal(o)
	if strings.Contains(string(b), `"identity_breakdown":null`) {
		t.Fatal(string(b))
	}
	if _, err = db.Exec(`INSERT INTO users(username,password_hash) VALUES('cache-user','unused')`); err != nil {
		t.Fatal(err)
	}
	cached, err := s.Overview(context.Background(), 7, false)
	if err != nil || cached.Summary.TotalUsers != 0 {
		t.Fatalf("cache: %+v %v", cached, err)
	}
	fresh, err := s.Overview(context.Background(), 30, false)
	if err != nil || fresh.Summary.TotalUsers != 1 {
		t.Fatalf("key isolation: %+v %v", fresh, err)
	}
	// Cache bytes isolate caller mutation from later requests.
	cached.DailySeries[0].NewUsers = 999
	again, e := s.Overview(context.Background(), 7, false)
	if e != nil || again.DailySeries[0].NewUsers == 999 {
		t.Fatalf("cache mutation: %+v %v", again, e)
	}
	s.cacheTTL = 0
	fresh, err = s.Overview(context.Background(), 7, false)
	if err != nil || fresh.Summary.TotalUsers != 1 {
		t.Fatalf("disabled cache: %+v %v", fresh, err)
	}
}
