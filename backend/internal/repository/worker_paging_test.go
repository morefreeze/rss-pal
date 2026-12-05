package repository

import (
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

func TestWorkerCursorPagesSurviveEligibilityChanges(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	if _, err := db.Exec(`INSERT INTO users(username,password_hash) SELECT 'page-'||n,'x' FROM generate_series(1,205) n;
 INSERT INTO feeds(url,title,owner_id) SELECT 'https://page.example/'||id,'feed',id FROM users WHERE username LIKE 'page-%'`); err != nil {
		t.Fatal(err)
	}
	users := NewUserRepository(db)
	feeds := NewFeedRepository(db)
	daily := NewDailyDigestRepository(db)
	weekly := NewWeeklyDigestRepository(db)
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for _, kind := range []string{"users", "feeds", "daily", "weekly"} {
		t.Run(kind, func(t *testing.T) {
			after, count := 0, 0
			for {
				var ids []int
				switch kind {
				case "users":
					rows, err := users.ListPage(after, 17)
					if err != nil {
						t.Fatal(err)
					}
					for _, row := range rows {
						ids = append(ids, row.ID)
					}
				case "feeds":
					rows, err := feeds.GetActivePage(after, 17)
					if err != nil {
						t.Fatal(err)
					}
					for _, row := range rows {
						ids = append(ids, row.ID)
					}
				case "daily":
					var err error
					ids, err = daily.UserIDsMissingPage(day, after, 17)
					if err != nil {
						t.Fatal(err)
					}
				case "weekly":
					var err error
					ids, err = weekly.UserIDsMissingPage(day, after, 17)
					if err != nil {
						t.Fatal(err)
					}
				}
				if len(ids) == 0 {
					break
				}
				if len(ids) > 17 {
					t.Fatalf("oversized page %d", len(ids))
				}
				for _, id := range ids {
					if id <= after {
						t.Fatal("cursor failed to advance")
					}
					after = id
					count++
					var err error
					switch kind {
					case "feeds":
						err = feeds.UpdateStatus(id, "paused")
					case "daily":
						err = daily.Upsert(id, day, "", []int{})
					case "weekly":
						err = weekly.Upsert(id, day, "", []int{})
					}
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			if count != 205 {
				t.Fatalf("visited %d of 205", count)
			}
		})
	}
}
