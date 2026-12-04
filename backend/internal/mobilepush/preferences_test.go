package mobilepush

import (
	"encoding/json"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestNextDigestWindow(t *testing.T) {
	for _, tc := range []struct {
		name, frequency, now, want string
		quiet                      bool
	}{
		{"daily one before", "daily_1", "2026-12-01T08:59:00+08:00", "2026-12-01T09:00:00+08:00", true},
		{"daily one boundary", "daily_1", "2026-12-01T09:00:00+08:00", "2026-12-02T09:00:00+08:00", true},
		{"daily two evening", "daily_2", "2026-12-01T09:00:00+08:00", "2026-12-01T20:00:00+08:00", true},
		{"daily two tomorrow", "daily_2", "2026-12-01T20:00:00+08:00", "2026-12-02T09:00:00+08:00", true},
		{"three hours overnight", "every_3h", "2026-12-01T21:00:00+08:00", "2026-12-02T09:00:00+08:00", true},
		{"three hours no quiet", "every_3h", "2026-12-01T21:00:00+08:00", "2026-12-02T00:00:00+08:00", false},
		{"three hours daytime", "every_3h", "2026-12-01T09:00:00+08:00", "2026-12-01T12:00:00+08:00", true},
		{"UTC input", "daily_2", "2026-12-01T00:59:00Z", "2026-12-01T09:00:00+08:00", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := DefaultPreferences()
			p.Frequency = tc.frequency
			p.QuietHoursEnabled = tc.quiet
			now, _ := time.Parse(time.RFC3339, tc.now)
			want, _ := time.Parse(time.RFC3339, tc.want)
			if got := nextDigestWindow(now, p); !got.Equal(want) {
				t.Fatalf("got %v want %v", got, want)
			}
		})
	}
}
func TestQuietHoursAndValidation(t *testing.T) {
	p := DefaultPreferences()
	for hour := 0; hour < 24; hour++ {
		if p.quiet(hour) != (hour >= 22 || hour < 8) {
			t.Fatalf("overnight hour %d", hour)
		}
	}
	p.QuietStartHour = 8
	p.QuietEndHour = 22
	for hour := 0; hour < 24; hour++ {
		if p.quiet(hour) != (hour >= 8 && hour < 22) {
			t.Fatalf("daytime hour %d", hour)
		}
	}
	if p.Validate() == nil {
		t.Fatal("all scheduled windows silent")
	}
	p.QuietEndHour = 8
	if p.Validate() != nil || p.quiet(8) {
		t.Fatal("equal hours should be empty")
	}
	for _, bad := range []Preferences{{Frequency: "weekly"}, {Frequency: "daily_1", QuietStartHour: -1}, {Frequency: "daily_2", QuietEndHour: 24}} {
		if bad.Validate() == nil || !nextDigestWindow(time.Now(), bad).IsZero() {
			t.Fatalf("accepted invalid %+v", bad)
		}
	}
}
func TestPayloadArticleURL(t *testing.T) {
	for _, tc := range []struct {
		id   int
		want string
	}{{42, "/articles/42"}, {0, "/articles"}, {-1, "/articles"}} {
		b, err := payload(1, 5, "new", tc.id)
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(b, &result); err != nil || result.URL != tc.want {
			t.Fatalf("payload %s err %v", b, err)
		}
	}
}
func TestPreferencesPersistenceAndMigration(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	ctx := t.Context()
	if _, err := db.Exec("INSERT INTO users(id,username,password_hash) VALUES(700,'prefs','x'),(701,'other-prefs','x')"); err != nil {
		t.Fatal(err)
	}
	sub := webpush.Subscription{Endpoint: "https://web.push.apple.com/prefs"}
	if err := Enroll(ctx, db, 700, sub, DefaultPreferences()); err != nil {
		t.Fatal(err)
	}
	var beforePolicies int
	if err := db.QueryRow("SELECT count(*) FROM pg_policies WHERE schemaname=current_schema() AND tablename='mobile_push_subscriptions'").Scan(&beforePolicies); err != nil {
		t.Fatal(err)
	}
	p := Preferences{Frequency: "daily_1", QuietHoursEnabled: false, QuietStartHour: 23, QuietEndHour: 7}
	if err := UpdatePreferences(ctx, db, 700, sub.Endpoint, p); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := testdb.ExecuteMigrationFile(db, "082_mobile_push_preferences.sql"); err != nil {
			t.Fatal(err)
		}
	}
	got, active, err := ReadPreferences(ctx, db, 700, sub.Endpoint)
	if err != nil || !active || got != p {
		t.Fatalf("preferences %+v %v %v", got, active, err)
	}
	var due time.Time
	var afterPolicies int
	if err := db.QueryRow("SELECT due_at FROM mobile_push_subscriptions WHERE endpoint=$1", sub.Endpoint).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if !eligibleWindow(due, p) || !due.After(time.Now()) {
		t.Fatalf("invalid due %v", due)
	}
	if err := db.QueryRow("SELECT count(*) FROM pg_policies WHERE schemaname=current_schema() AND tablename='mobile_push_subscriptions'").Scan(&afterPolicies); err != nil {
		t.Fatal(err)
	}
	if beforePolicies == 0 || beforePolicies != afterPolicies {
		t.Fatalf("RLS changed %d to %d", beforePolicies, afterPolicies)
	}
	if err := UpdatePreferences(ctx, db, 701, sub.Endpoint, DefaultPreferences()); err == nil {
		t.Fatal("other user changed preferences")
	}
	if err := UpdatePreferences(ctx, db, 700, sub.Endpoint, Preferences{Frequency: "bad"}); err != ErrInvalidPreferences {
		t.Fatalf("invalid accepted: %v", err)
	}
	if err := Enroll(ctx, db, 700, sub, DefaultPreferences()); err != nil {
		t.Fatal(err)
	}
	got, _, err = ReadPreferences(ctx, db, 700, sub.Endpoint)
	if err != nil || got != DefaultPreferences() {
		t.Fatal("reenrollment did not persist preferences")
	}
}

func TestPreferencesMigrationUpgradesExistingDevice(t *testing.T) {
	db, cleanup := testdb.NewThroughMigration(t, "080_explore_article_extraction_version.sql")
	defer cleanup()
	if _, err := db.Exec("INSERT INTO users(id,username,password_hash) VALUES(700,'legacy-push','x'); INSERT INTO mobile_push_subscriptions(endpoint,user_id,auth,p256dh) VALUES('https://web.push.apple.com/legacy',700,'a','p')"); err != nil {
		t.Fatal(err)
	}
	var before, after string
	policyQuery := `SELECT COALESCE(string_agg(policyname || coalesce(qual,'') || coalesce(with_check,''),',' ORDER BY policyname),'') FROM pg_policies WHERE schemaname=current_schema() AND tablename='mobile_push_subscriptions'`
	if err := db.QueryRow(policyQuery).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := testdb.ExecuteMigrationFile(db, "082_mobile_push_preferences.sql"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRow(policyQuery).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if before == "" || before != after {
		t.Fatal("RLS policy definitions changed")
	}
	var enabled, forced bool
	if err := db.QueryRow("SELECT relrowsecurity,relforcerowsecurity FROM pg_class WHERE oid='mobile_push_subscriptions'::regclass").Scan(&enabled, &forced); err != nil || !enabled || !forced {
		t.Fatalf("RLS disabled: %v %v %v", enabled, forced, err)
	}
	got, active, err := ReadPreferences(t.Context(), db, 700, "https://web.push.apple.com/legacy")
	if err != nil || !active || got != DefaultPreferences() {
		t.Fatalf("legacy preferences: %+v %v %v", got, active, err)
	}
	for _, assignment := range []string{"frequency='weekly'", "quiet_start_hour=-1", "quiet_end_hour=24", "quiet_hours_enabled=NULL"} {
		if _, err := db.Exec("UPDATE mobile_push_subscriptions SET " + assignment); err == nil {
			t.Fatalf("missing database constraint for %s", assignment)
		}
	}
}
