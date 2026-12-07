package repository_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestSummaryHistoryMigrationBackfill(t *testing.T) {
	db, cleanup := testdb.NewThroughMigration(t, "082_mobile_push_preferences.sql")
	defer cleanup()
	var userID, feedID, templateID int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES('history','x') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id) VALUES('https://history','history',$1) RETURNING id`, userID).Scan(&feedID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT id FROM summary_templates WHERE is_system LIMIT 1`).Scan(&templateID); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		template, generated string
		wantTemplate        bool
		wantTime            string
	}{
		{fmt.Sprint(templateID), "2026-12-02T01:02:03Z", true, "2026-12-02T01:02:03Z"},
		{"9999999999999999999999999999", "not-a-date", false, "2025-01-01T00:00:00Z"},
		{"1.5", "2026-99-99", false, "2025-01-01T00:00:00Z"},
		{"2147483647", "infinity", false, "2025-01-01T00:00:00Z"},
		{"oops", "", false, "2025-01-01T00:00:00Z"},
	}
	ids := make([]int, len(cases))
	for i, tc := range cases {
		g, _ := json.Marshal(map[string]string{"template_id": tc.template, "generated_at": tc.generated})
		if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,summary_brief,summary_detailed,summary_generation,fetched_at) VALUES($1,'legacy',$2,'brief',NULL,$3,'2025-01-01') RETURNING id`, feedID, fmt.Sprint("https://history/", i), string(g)).Scan(&ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO articles(feed_id,title,url) VALUES($1,'empty','https://history/empty')`, feedID); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/083_article_summary_history.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := db.Exec(string(migration)); err != nil {
			t.Fatalf("migration run %d: %v", i, err)
		}
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM article_summary_history`).Scan(&count); err != nil || count != len(cases) {
		t.Fatalf("count %d %v", count, err)
	}
	for i, tc := range cases {
		var tid sql.NullInt64
		var key, name, entry, detailed string
		var version, owner int
		var created time.Time
		if err := db.QueryRow(`SELECT template_id,template_key,template_name,entry_point,version,user_id,created_at,summary_detailed FROM article_summary_history WHERE article_id=$1`, ids[i]).Scan(&tid, &key, &name, &entry, &version, &owner, &created, &detailed); err != nil {
			t.Fatal(err)
		}
		if tid.Valid != tc.wantTemplate || version != 1 || owner != userID || entry != "migration-backfill" || created.UTC().Format(time.RFC3339) != tc.wantTime || detailed != "" {
			t.Fatalf("case %d: %v %s %s %d %d %v", i, tid, key, entry, version, owner, created)
		}
		if tc.wantTemplate {
			if key != fmt.Sprint("template:", templateID) || name == "默认模板" {
				t.Fatalf("template snapshot: %s %s", key, name)
			}
		} else if key != "default" || name != "默认模板" {
			t.Fatalf("default snapshot: %s %s", key, name)
		}
	}
	var enabled, forced bool
	if err := db.QueryRow(`SELECT relrowsecurity,relforcerowsecurity FROM pg_class WHERE oid='article_summary_history'::regclass`).Scan(&enabled, &forced); err != nil || !enabled || !forced {
		t.Fatalf("RLS %v %v %v", enabled, forced, err)
	}
}

func TestSummaryHistoryRLS(t *testing.T) {
	f, cleanup := newRLSFixture(t)
	defer cleanup()
	for _, id := range []int{f.articleA, f.articleB, f.articleShared} {
		seedUserScopedRow(t, f.privDB, `INSERT INTO article_summary_history(article_id,template_key) VALUES($1,'default')`, id)
	}
	for _, uid := range []int{f.userA, f.userB, 0} {
		f.asUser(t, uid, func(tx *sql.Tx) {
			var count int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM article_summary_history`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			want := 1
			if uid == 0 {
				want = 0
			}
			if count != want {
				t.Fatalf("user %d sees %d", uid, count)
			}
		})
	}
	f.asUser(t, f.userB, func(tx *sql.Tx) {
		if _, err := tx.Exec(`INSERT INTO article_summary_history(article_id,user_id,template_key,version) VALUES($1,$2,'default',2)`, f.articleA, f.userB); err == nil {
			t.Fatal("cross-owner history insert accepted")
		}
	})
	f.asUser(t, f.userA, func(tx *sql.Tx) {
		if _, err := tx.Exec(`INSERT INTO article_summary_history(article_id,user_id,template_key,version) VALUES($1,$2,'default',2)`, f.articleA, f.userA); err != nil {
			t.Fatal(err)
		}
	})
}
