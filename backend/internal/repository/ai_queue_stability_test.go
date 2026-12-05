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
					rows, err = repo.GetArticlesWithoutSummary(2)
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
	rows, err := repo.GetArticlesWithoutSummary(10)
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
		if _, err := db.Exec(`UPDATE articles SET classification_attempted_at=now()-interval '6 minutes' WHERE id=$1`, id); err != nil {
			t.Fatal(err)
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
