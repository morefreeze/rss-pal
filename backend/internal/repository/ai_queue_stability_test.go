package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/taskbudget"
)

func TestAIQueuesFairAcrossOwnersAndRounds(t *testing.T) {
	for _, queue := range []string{"summary", "classification"} {
		t.Run(queue, func(t *testing.T) {
			db, cleanup := testdb.New(t)
			defer cleanup()
			repo := NewArticleRepository(db)
			owners := map[int]int{}
			for owner := 0; owner < 6; owner++ {
				var uid, feed int
				if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES($1,'x') RETURNING id`, fmt.Sprintf("fair-%d", owner)).Scan(&uid); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRow(`INSERT INTO feeds(url,owner_id) VALUES($1,$2) RETURNING id`, fmt.Sprintf("https://fair.example/%d", owner), uid).Scan(&feed); err != nil {
					t.Fatal(err)
				}
				owners[feed] = uid
				// The first owner has a large, newer import. All owners keep a
				// backlog after a round, so batch-size fairness alone cannot pass.
				count := 10
				if owner == 0 {
					count = 100
				}
				for i := 0; i < count; i++ {
					if _, err := db.Exec(`INSERT INTO articles(feed_id,title,url,content,fetched_at) VALUES($1,'fair',$2,repeat('body ',30),now()-$3*interval '1 day')`, feed, fmt.Sprintf("https://fair.example/%d/%d", owner, i), owner); err != nil {
						t.Fatal(err)
					}
				}
			}
			seen := map[int]bool{}
			for round := 0; round < 3; round++ {
				var rows []model.Article
				var err error
				if queue == "summary" {
					rows, err = repo.GetArticlesWithoutSummary(t.Context(), 2)
				} else {
					rows, err = repo.FindArticlesNeedingClassification(2)
				}
				if err != nil || len(rows) != 2 {
					t.Fatalf("round %d len=%d err=%v", round, len(rows), err)
				}
				for _, a := range rows {
					owner := owners[a.FeedID]
					if seen[owner] {
						t.Fatalf("owner %d selected twice before every owner served", owner)
					}
					seen[owner] = true
					if queue == "summary" {
						token, err := repo.ClaimSummary(context.Background(), a.ID, false)
						if err != nil {
							t.Fatal(err)
						}
						if err := repo.FailSummary(a.ID, token, errors.New("provider failure")); err != nil {
							t.Fatal(err)
						}
					} else {
						if _, err := repo.ClaimClassification(context.Background(), a.ID); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			if len(seen) != 6 {
				t.Fatalf("served %d users", len(seen))
			}
		})
	}
}

func TestSummaryAutomaticRetryCapAndManualReset(t *testing.T) {
	repo, db, _, id := seedLinkSetParent(t)
	if _, err := db.Exec(`UPDATE articles SET content=repeat('body ',30) WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= MaxAutomaticAIAttempts; attempt++ {
		token, err := repo.ClaimSummary(context.Background(), id, false)
		if err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		if err := repo.FailSummary(id, token, errors.New("provider failure")); err != nil {
			t.Fatal(err)
		}
		if attempt < MaxAutomaticAIAttempts {
			if _, err := db.Exec(`UPDATE article_summary_jobs SET retry_at=now()-interval '1 second' WHERE article_id=$1`, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	job, err := repo.GetSummaryJob(context.Background(), id)
	if err != nil || job.State != "failed" || job.RetryAt != nil {
		t.Fatalf("terminal job %+v %v", job, err)
	}
	rows, err := repo.GetArticlesWithoutSummary(t.Context(), 10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("exhausted work reselected: %+v %v", rows, err)
	}
	if _, err := repo.ClaimSummary(context.Background(), id, false); !errors.Is(err, ErrSummaryInProgress) {
		t.Fatalf("exhausted claim: %v", err)
	}
	if _, err := repo.ClaimSummary(context.Background(), id, true); err != nil {
		t.Fatal(err)
	}
	var attempts int
	if err := db.QueryRow(`SELECT attempts FROM article_summary_jobs WHERE article_id=$1`, id).Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("manual attempts=%d err=%v", attempts, err)
	}
}

func TestClassificationRetryCapEmptyResultAndManualReset(t *testing.T) {
	repo, db, _, id := seedLinkSetParent(t)
	if _, err := db.Exec(`UPDATE articles SET content='body' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= MaxAutomaticAIAttempts; attempt++ {
		token, err := repo.ClaimClassification(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := repo.ClaimClassification(context.Background(), id); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("duplicate claim %v", err)
		}
		if attempt == 2 {
			if ok, err := repo.CompleteClassification(id, token, "", nil, ""); err != nil || !ok {
				t.Fatalf("empty classification %v %v", ok, err)
			}
		} else if err := repo.FailClassification(id, token, errors.New("provider failure")); err != nil {
			t.Fatal(err)
		}
		if attempt == 2 {
			// After the 2nd attempt, backoff widens from 5m to 30m: 6 minutes
			// must not yet make the article eligible for attempt 3.
			if _, err := db.Exec(`UPDATE articles SET classification_attempted_at=now()-interval '6 minutes' WHERE id=$1`, id); err != nil {
				t.Fatal(err)
			}
			if rows, err := repo.FindArticlesNeedingClassification(10); err != nil || len(rows) != 0 {
				t.Fatalf("attempt 2 reselected before 30m backoff: %+v %v", rows, err)
			}
			if _, err := repo.ClaimClassification(context.Background(), id); !errors.Is(err, sql.ErrNoRows) {
				t.Fatalf("attempt 2 claimed before 30m backoff: %v", err)
			}
			if _, err := db.Exec(`UPDATE articles SET classification_attempted_at=now()-interval '31 minutes' WHERE id=$1`, id); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := db.Exec(`UPDATE articles SET classification_attempted_at=now()-interval '6 minutes' WHERE id=$1`, id); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows, err := repo.FindArticlesNeedingClassification(10)
	if err != nil || len(rows) != 0 {
		t.Fatalf("terminal classification reselected %+v %v", rows, err)
	}
	if _, err := repo.ClaimClassification(context.Background(), id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("exhausted claim %v", err)
	}
	if err := repo.ResetClassificationRetries(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	rows, err = repo.FindArticlesNeedingClassification(10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("manual reset %+v %v", rows, err)
	}
	if _, err := repo.ClaimClassification(context.Background(), id); err != nil {
		t.Fatal(err)
	}
}

func TestAIAdmissionDenialsDoNotConsumeAttempts(t *testing.T) {
	repo, db, _, id := seedLinkSetParent(t)
	reset := time.Now().Add(time.Hour)
	denial := &taskbudget.LimitError{Reason: "user_daily", Bucket: "ai_auto", RetryAt: &reset}
	token, err := repo.ClaimSummary(context.Background(), id, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.FailSummary(id, token, denial); err != nil {
		t.Fatal(err)
	}
	ctoken, err := repo.ClaimClassification(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.FailClassification(id, ctoken, denial); err != nil {
		t.Fatal(err)
	}
	var summaryAttempts, classAttempts int
	if err := db.QueryRow(`SELECT j.attempts,a.classification_attempts FROM articles a JOIN article_summary_jobs j ON j.article_id=a.id WHERE a.id=$1`, id).Scan(&summaryAttempts, &classAttempts); err != nil {
		t.Fatal(err)
	}
	if summaryAttempts != 0 || classAttempts != 0 {
		t.Fatalf("denial consumed attempts: summary=%d classification=%d", summaryAttempts, classAttempts)
	}
	if _, err := repo.ClaimClassification(context.Background(), id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("denied work retried before quota reset: %v", err)
	}
}

func TestSummaryCrashedAttemptsAlsoExhaustBudget(t *testing.T) {
	repo, db, _, id := seedLinkSetParent(t)
	for i := 0; i < MaxAutomaticAIAttempts; i++ {
		if _, err := repo.ClaimSummary(context.Background(), id, false); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE article_summary_jobs SET lease_expires_at=now()-interval '1 second' WHERE article_id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.ClaimSummary(context.Background(), id, false); !errors.Is(err, ErrSummaryInProgress) {
		t.Fatalf("crashed work restarted: %v", err)
	}
	job, err := repo.GetSummaryJob(context.Background(), id)
	if err != nil || job.State != "failed" || job.RetryAt != nil {
		t.Fatalf("crashed terminal state %+v %v", job, err)
	}
}

func TestClassificationManualResetFencesOldResult(t *testing.T) {
	repo, _, _, id := seedLinkSetParent(t)
	old, err := repo.ClaimClassification(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.ResetClassificationRetries(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	current, err := repo.ClaimClassification(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.CompleteClassification(id, old, "old", nil, "tech"); err != nil || ok {
		t.Fatalf("stale result accepted: %v %v", ok, err)
	}
	if ok, err := repo.CompleteClassification(id, current, "new", nil, "tech"); err != nil || !ok {
		t.Fatalf("current result rejected: %v %v", ok, err)
	}
}

func TestAIRetryExponentialBackoffAndTerminalBulkReset(t *testing.T) {
	repo, db, feed, id := seedLinkSetParent(t)
	if _, err := db.Exec(`UPDATE articles SET content=repeat('body ',30) WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	// Summary backoff: 5m after attempt 1, 30m after attempt 2, NULL after attempt 3.
	for attempt, wantDelay := range []time.Duration{5 * time.Minute, 30 * time.Minute} {
		token, err := repo.ClaimSummary(context.Background(), id, false)
		if err != nil {
			t.Fatalf("summary attempt %d claim: %v", attempt+1, err)
		}
		before := time.Now()
		if err := repo.FailSummary(id, token, errors.New("provider timeout")); err != nil {
			t.Fatal(err)
		}
		job, err := repo.GetSummaryJob(context.Background(), id)
		if err != nil || job == nil || job.RetryAt == nil {
			t.Fatalf("summary attempt %d job=%+v err=%v", attempt+1, job, err)
		}
		delay := job.RetryAt.Sub(before)
		if delay < wantDelay-30*time.Second || delay > wantDelay+30*time.Second {
			t.Fatalf("summary attempt %d delay=%v want ~%v", attempt+1, delay, wantDelay)
		}
		if _, err := db.Exec(`UPDATE article_summary_jobs SET retry_at=now()-interval '1 second' WHERE article_id=$1`, id); err != nil {
			t.Fatal(err)
		}
	}
	// Exhaust summary attempt 3.
	token, err := repo.ClaimSummary(context.Background(), id, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.FailSummary(id, token, errors.New("provider timeout")); err != nil {
		t.Fatal(err)
	}
	// Create a second article whose summary job is actively running (must NOT be reset).
	var activeID int
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content) VALUES($1,'active','https://backoff.example/active',repeat('body ',30)) RETURNING id`, feed).Scan(&activeID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ClaimSummary(context.Background(), activeID, false); err != nil {
		t.Fatal(err)
	}
	n, err := repo.ResetTerminalSummaryRetries(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("ResetTerminalSummaryRetries n=%d err=%v", n, err)
	}
	if _, err := repo.ClaimSummary(context.Background(), id, false); err != nil {
		t.Fatalf("reclaim reset summary: %v", err)
	}

	// Exhaust classification on id (terminal) and keep activeID in-flight (<5m, not terminal).
	if _, err := db.Exec(`UPDATE articles SET classification_attempts=3, classification_attempted_at=now()-interval '10 minutes' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE articles SET classification_attempts=3, classification_attempted_at=now()-interval '1 minute' WHERE id=$1`, activeID); err != nil {
		t.Fatal(err)
	}
	n, err = repo.ResetTerminalClassificationRetries(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("ResetTerminalClassificationRetries n=%d err=%v", n, err)
	}
	var attempts int
	if err := db.QueryRow(`SELECT classification_attempts FROM articles WHERE id=$1`, id).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatalf("terminal article attempts=%d err=%v", attempts, err)
	}
	if err := db.QueryRow(`SELECT classification_attempts FROM articles WHERE id=$1`, activeID).Scan(&attempts); err != nil || attempts != 3 {
		t.Fatalf("in-flight article disturbed attempts=%d err=%v", attempts, err)
	}
}

type fakeContentFilteredErr struct{}

func (fakeContentFilteredErr) Error() string         { return "content_filter" }
func (fakeContentFilteredErr) ContentFiltered() bool { return true }

func TestContentFilteredArticlesAreSkippedWithoutTerminalExhaustion(t *testing.T) {
	repo, db, _, id := seedLinkSetParent(t)
	if _, err := db.Exec(`UPDATE articles SET content=repeat('body ',30) WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}

	// Summary content filter -> skipped, excluded from auto backfill & terminal alerts, manual claim still allowed.
	stoken, err := repo.ClaimSummary(context.Background(), id, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.FailSummary(id, stoken, fakeContentFilteredErr{}); err != nil {
		t.Fatal(err)
	}
	job, err := repo.GetSummaryJob(context.Background(), id)
	if err != nil || job == nil || job.State != "skipped" || job.RetryAt != nil || job.LastError == "" {
		t.Fatalf("skipped summary job=%+v err=%v", job, err)
	}
	if rows, err := repo.GetArticlesWithoutSummary(t.Context(), 10); err != nil || len(rows) != 0 {
		t.Fatalf("skipped summary reselected by backfill: %+v %v", rows, err)
	}
	if _, err := repo.ClaimSummary(context.Background(), id, false); !errors.Is(err, ErrSummaryInProgress) {
		t.Fatalf("skipped summary auto-claimed: %v", err)
	}
	if n, err := repo.ResetTerminalSummaryRetries(context.Background()); err != nil || n != 0 {
		t.Fatalf("bulk terminal reset touched skipped summary: n=%d err=%v", n, err)
	}
	if _, err := repo.ClaimSummary(context.Background(), id, true); err != nil {
		t.Fatalf("manual summary retry on skipped article failed: %v", err)
	}

	// Classification content filter -> classification_skipped=TRUE, attempts=0, excluded from auto scan & terminal alerts.
	ctoken, err := repo.ClaimClassification(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.FailClassification(id, ctoken, fakeContentFilteredErr{}); err != nil {
		t.Fatal(err)
	}
	var skipped bool
	var attempts int
	if err := db.QueryRow(`SELECT classification_skipped, classification_attempts FROM articles WHERE id=$1`, id).Scan(&skipped, &attempts); err != nil || !skipped || attempts != 0 {
		t.Fatalf("classification skipped=%v attempts=%d err=%v", skipped, attempts, err)
	}
	if rows, err := repo.FindArticlesNeedingClassification(10); err != nil || len(rows) != 0 {
		t.Fatalf("skipped classification reselected: %+v %v", rows, err)
	}
	if _, err := repo.ClaimClassification(context.Background(), id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("skipped classification auto-claimed: %v", err)
	}
	if n, err := repo.ResetTerminalClassificationRetries(context.Background()); err != nil || n != 0 {
		t.Fatalf("bulk terminal reset touched skipped classification: n=%d err=%v", n, err)
	}
	// Single-article explicit reset clears classification_skipped so operator can retry later.
	if n, err := repo.ResetClassificationRetriesCount(context.Background(), id); err != nil || n != 1 {
		t.Fatalf("single reset on skipped classification: n=%d err=%v", n, err)
	}
	if _, err := repo.ClaimClassification(context.Background(), id); err != nil {
		t.Fatalf("claim after explicit un-skip failed: %v", err)
	}
}

func TestAutoAIBackfillSkipsArticlesOlderThanSevenDays(t *testing.T) {
	repo, db, feed, recentID := seedLinkSetParent(t)
	if _, err := db.Exec(`UPDATE articles SET content=repeat('body ',30), published_at=(now() AT TIME ZONE 'UTC')-interval '1 day' WHERE id=$1`, recentID); err != nil {
		t.Fatal(err)
	}
	var oldID int
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,published_at,fetched_at)
 VALUES($1,'old','https://old.example/1',repeat('body ',30),(now() AT TIME ZONE 'UTC')-interval '15 days',now()) RETURNING id`, feed).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	sumRows, err := repo.GetArticlesWithoutSummary(t.Context(), 10)
	if err != nil || len(sumRows) != 1 || sumRows[0].ID != recentID {
		t.Fatalf("summary backfill picked old article: %+v err=%v", sumRows, err)
	}
	clsRows, err := repo.FindArticlesNeedingClassification(10)
	if err != nil || len(clsRows) != 1 || clsRows[0].ID != recentID {
		t.Fatalf("classification backfill picked old article: %+v err=%v", clsRows, err)
	}
}

func TestGetTopArticlesInRangeFiltersStubsIgnoresBriefClicksAndRanksByInterest(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	repo := NewArticleRepository(db)
	var uid, feedA, feedB int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES('briefing-rank','x') RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id) VALUES('https://a.example/rss','Feed A',$1) RETURNING id`, uid).Scan(&feedA); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id) VALUES('https://b.example/rss','Feed B',$1) RETURNING id`, uid).Scan(&feedB); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO interest_categories(user_id,category,weight) VALUES($1,'ai_eng',10.0)`, uid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO interest_topics(user_id,topic,weight) VALUES($1,'AI工程',20.0)`, uid); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	longBody := "This is a substantive technical article body. " + fmt.Sprintf("%0250d", 1)
	var stubID, briefClickID, interestID int
	// Stub (41 chars) clicked for 9s -> must be excluded entirely.
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,category,topic,published_at) VALUES($1,'Last Boring Slide','https://a.example/stub','Content is user-generated and unverified.','blog','文化',$2) RETURNING id`, feedA, now.Add(-10*time.Minute)).Scan(&stubID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_preferences(user_id,article_id,signal_type,signal_value) VALUES($1,$2,'read_duration',8.9)`, uid, stubID); err != nil {
		t.Fatal(err)
	}
	// Low-interest article clicked briefly (12s < 30s) -> brief click must not boost it above high-interest article.
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,category,topic,published_at) VALUES($1,'Brief Click','https://a.example/brief',$2,'news','时事',$3) RETURNING id`, feedA, longBody, now.Add(-5*time.Minute)).Scan(&briefClickID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO user_preferences(user_id,article_id,signal_type,signal_value) VALUES($1,$2,'read_duration',12.0)`, uid, briefClickID); err != nil {
		t.Fatal(err)
	}
	// High-interest unread article -> must rank #1!
	if err := db.QueryRow(`INSERT INTO articles(feed_id,title,url,content,category,topic,published_at) VALUES($1,'Deep AI Engineering','https://b.example/ai',$2,'ai_eng','AI工程',$3) RETURNING id`, feedB, longBody, now.Add(-2*time.Hour)).Scan(&interestID); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetTopArticlesInRange(uid, now.Add(-24*time.Hour), now.Add(time.Hour), 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d articles (stub should be excluded): %+v", len(got), got)
	}
	if got[0].ID != interestID {
		t.Fatalf("top article=%d (%q), want high-interest %d", got[0].ID, got[0].Title, interestID)
	}
}
