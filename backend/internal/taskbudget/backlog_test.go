package taskbudget_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/repository/testdb"
	"github.com/bytedance/rss-pal/internal/taskbudget"
)

func seedBacklogFeed(t *testing.T, db *sql.DB, ownerID int, url string, status string, isActive bool) int {
	t.Helper()
	var feedID int
	err := db.QueryRow(
		`INSERT INTO feeds(owner_id, title, url, status, is_active) VALUES($1, 'Feed', $2, $3, $4) RETURNING id`,
		ownerID, url, status, isActive,
	).Scan(&feedID)
	if err != nil {
		t.Fatalf("insert feed: %v", err)
	}
	return feedID
}

func seedBacklogArticle(t *testing.T, db *sql.DB, feedID int, url, content string, publishedAt time.Time) int {
	t.Helper()
	var articleID int
	err := db.QueryRow(
		`INSERT INTO articles(feed_id, title, url, content, published_at, fetched_at)
		 VALUES($1, 'Title', $2, $3, $4, $4) RETURNING id`,
		feedID, url, content, publishedAt,
	).Scan(&articleID)
	if err != nil {
		t.Fatalf("insert article: %v", err)
	}
	return articleID
}

func TestQueryAndReleaseAIBacklog(t *testing.T) {
	db, schema, done := testdb.NewWithSchema(t)
	defer done()

	var userID int
	if err := db.QueryRow(`INSERT INTO users(username, password_hash) VALUES('backlog-u1', 'x') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	activeFeed := seedBacklogFeed(t, db, userID, "https://example.com/active.xml", "active", true)
	inactiveFeed := seedBacklogFeed(t, db, userID, "https://example.com/inactive.xml", "active", false)

	longBody := strings.Repeat("这是一篇用于测试 AI 积压统计与释放逻辑的长文章正文内容。", 10)
	now := time.Now().UTC()

	// 3 quota-deferred summary articles with distinct timestamps (oldest -> newest).
	sumOldest := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-old", longBody, now.Add(-3*time.Hour))
	sumMid := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-mid", longBody, now.Add(-2*time.Hour))
	sumNewest := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-new", longBody, now.Add(-1*time.Hour))
	for _, id := range []int{sumOldest, sumMid, sumNewest} {
		if _, err := db.Exec(
			`INSERT INTO article_summary_jobs(article_id, state, attempts, lease_token, retry_at, last_error, updated_at)
			 VALUES($1, 'failed', 0, '', clock_timestamp() + interval '8 hours', '全站每日自动 AI 调用额度不足（已使用 1000/1000），北京时间 2026-12-12 08:00 重置', clock_timestamp())`,
			id,
		); err != nil {
			t.Fatal(err)
		}
	}

	// Ready-pending summary articles:
	// 1. No job row.
	_ = seedBacklogArticle(t, db, activeFeed, "https://example.com/s-ready-none", longBody, now.Add(-30*time.Minute))
	// 2. Failed job with retry_at in the past.
	readyDue := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-ready-due", longBody, now.Add(-25*time.Minute))
	if _, err := db.Exec(
		`INSERT INTO article_summary_jobs(article_id, state, attempts, lease_token, retry_at, last_error, updated_at)
		 VALUES($1, 'failed', 1, '', clock_timestamp() - interval '1 minute', 'timeout', clock_timestamp())`,
		readyDue,
	); err != nil {
		t.Fatal(err)
	}
	// 3. Running job with expired lease.
	readyExpired := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-ready-expired", longBody, now.Add(-20*time.Minute))
	if _, err := db.Exec(
		`INSERT INTO article_summary_jobs(article_id, state, attempts, lease_token, lease_expires_at, updated_at)
		 VALUES($1, 'running', 1, 'tok-expired', clock_timestamp() - interval '1 minute', clock_timestamp())`,
		readyExpired,
	); err != nil {
		t.Fatal(err)
	}

	// Non-quota failure waiting for retry (must NOT be counted or released).
	nonQuotaFail := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-nonquota", longBody, now.Add(-10*time.Minute))
	if _, err := db.Exec(
		`INSERT INTO article_summary_jobs(article_id, state, attempts, lease_token, retry_at, last_error, updated_at)
		 VALUES($1, 'failed', 1, '', clock_timestamp() + interval '20 minutes', 'upstream 502 bad gateway', clock_timestamp())`,
		nonQuotaFail,
	); err != nil {
		t.Fatal(err)
	}

	// Terminal failure with quota-like error text (attempts >= 3; must NOT be counted or released).
	terminalFail := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-terminal", longBody, now.Add(-5*time.Minute))
	if _, err := db.Exec(
		`INSERT INTO article_summary_jobs(article_id, state, attempts, lease_token, retry_at, last_error, updated_at)
		 VALUES($1, 'failed', 3, '', clock_timestamp() + interval '8 hours', '额度不足', clock_timestamp())`,
		terminalFail,
	); err != nil {
		t.Fatal(err)
	}

	// Excluded summary articles: short content, already summarized, >7 days old, inactive feed, pending video transcript.
	shortArt := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-short", "too short", now.Add(-1*time.Hour))
	if _, err := db.Exec(
		`INSERT INTO article_summary_jobs(article_id, state, attempts, lease_token, retry_at, last_error)
		 VALUES($1, 'failed', 0, '', clock_timestamp() + interval '8 hours', '额度不足')`,
		shortArt,
	); err != nil {
		t.Fatal(err)
	}
	summarizedArt := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-done", longBody, now.Add(-1*time.Hour))
	if _, err := db.Exec(`UPDATE articles SET summary_brief = 'already done' WHERE id = $1`, summarizedArt); err != nil {
		t.Fatal(err)
	}
	oldArt := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-8days", longBody, now.Add(-8*24*time.Hour))
	if _, err := db.Exec(
		`INSERT INTO article_summary_jobs(article_id, state, attempts, lease_token, retry_at, last_error)
		 VALUES($1, 'failed', 0, '', clock_timestamp() + interval '8 hours', '额度不足')`,
		oldArt,
	); err != nil {
		t.Fatal(err)
	}
	inactiveArt := seedBacklogArticle(t, db, inactiveFeed, "https://example.com/s-inactive", longBody, now.Add(-1*time.Hour))
	if _, err := db.Exec(
		`INSERT INTO article_summary_jobs(article_id, state, attempts, lease_token, retry_at, last_error)
		 VALUES($1, 'failed', 0, '', clock_timestamp() + interval '8 hours', '额度不足')`,
		inactiveArt,
	); err != nil {
		t.Fatal(err)
	}
	videoArt := seedBacklogArticle(t, db, activeFeed, "https://example.com/s-video", longBody, now.Add(-1*time.Hour))
	if _, err := db.Exec(`UPDATE articles SET media_type = 'video/mp4' WHERE id = $1`, videoArt); err != nil {
		t.Fatal(err)
	}

	// Classification quota-deferred articles (2 eligible + 1 terminal excluded).
	clsOlder := seedBacklogArticle(t, db, activeFeed, "https://example.com/c-old", "short content ok for classification", now.Add(-4*time.Hour))
	clsNewer := seedBacklogArticle(t, db, activeFeed, "https://example.com/c-new", "short content ok for classification", now.Add(-30*time.Minute))
	clsTerminal := seedBacklogArticle(t, db, activeFeed, "https://example.com/c-term", "short content ok for classification", now.Add(-10*time.Minute))
	for _, id := range []int{clsOlder, clsNewer} {
		if _, err := db.Exec(
			`UPDATE articles SET classification_attempts = 0, classification_attempted_at = clock_timestamp() + interval '8 hours' WHERE id = $1`,
			id,
		); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(
		`UPDATE articles SET classification_attempts = 3, classification_attempted_at = clock_timestamp() + interval '8 hours' WHERE id = $1`,
		clsTerminal,
	); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	// Verify initial counts.
	counts, err := taskbudget.QueryAIBacklog(ctx, db)
	if err != nil {
		t.Fatalf("QueryAIBacklog: %v", err)
	}
	if counts.SummaryQuotaDeferred != 3 {
		t.Fatalf("SummaryQuotaDeferred=%d want 3", counts.SummaryQuotaDeferred)
	}
	if counts.SummaryReadyPending != 3 {
		t.Fatalf("SummaryReadyPending=%d want 3", counts.SummaryReadyPending)
	}
	if counts.ClassificationQuotaDeferred != 2 {
		t.Fatalf("ClassificationQuotaDeferred=%d want 2", counts.ClassificationQuotaDeferred)
	}

	// Validation checks.
	for _, tc := range []struct {
		task  string
		limit int
	}{
		{"invalid", 10},
		{"", 10},
		{"summary", 0},
		{"summary", -1},
		{"summary", 5001},
	} {
		_, _, err := taskbudget.ReleaseQuotaDeferredBacklog(ctx, db, tc.task, tc.limit)
		var valErr *taskbudget.ValidationError
		if !errors.As(err, &valErr) {
			t.Fatalf("ReleaseQuotaDeferredBacklog(%q, %d) expected ValidationError, got %v", tc.task, tc.limit, err)
		}
	}

	// Release 2 newest summary quota-deferred articles.
	relSum, relCls, err := taskbudget.ReleaseQuotaDeferredBacklog(ctx, db, "summary", 2)
	if err != nil {
		t.Fatalf("release summary: %v", err)
	}
	if relSum != 2 || relCls != 0 {
		t.Fatalf("released=(%d,%d) want (2,0)", relSum, relCls)
	}

	// Verify newest 2 were released (retry_at <= now, last_error == '', state == 'failed', attempts == 0),
	// while oldest remains deferred, and non-quota + terminal remain untouched.
	checkSummaryJob := func(articleID int, wantReleased bool, wantAttempts int, wantErrSubstr string) {
		t.Helper()
		var state, lastErr string
		var attempts int
		var retryAt time.Time
		if err := db.QueryRow(
			`SELECT state, attempts, retry_at, last_error FROM article_summary_jobs WHERE article_id = $1`,
			articleID,
		).Scan(&state, &attempts, &retryAt, &lastErr); err != nil {
			t.Fatalf("query job %d: %v", articleID, err)
		}
		if state != "failed" || attempts != wantAttempts {
			t.Fatalf("article %d: state=%q attempts=%d want failed/%d", articleID, state, attempts, wantAttempts)
		}
		if wantReleased {
			if retryAt.After(time.Now().Add(2 * time.Second)) {
				t.Fatalf("article %d: expected retry_at <= now, got %v", articleID, retryAt)
			}
			if lastErr != "" {
				t.Fatalf("article %d: expected empty last_error, got %q", articleID, lastErr)
			}
		} else {
			if !retryAt.After(time.Now().Add(5 * time.Minute)) {
				t.Fatalf("article %d: expected retry_at still in future, got %v", articleID, retryAt)
			}
			if !strings.Contains(lastErr, wantErrSubstr) {
				t.Fatalf("article %d: last_error=%q want substring %q", articleID, lastErr, wantErrSubstr)
			}
		}
	}
	checkSummaryJob(sumNewest, true, 0, "")
	checkSummaryJob(sumMid, true, 0, "")
	checkSummaryJob(sumOldest, false, 0, "额度不足")
	checkSummaryJob(nonQuotaFail, false, 1, "502")
	checkSummaryJob(terminalFail, false, 3, "额度不足")

	// Counts after releasing 2 summary items: 1 deferred left, 5 ready pending.
	counts2, err := taskbudget.QueryAIBacklog(ctx, db)
	if err != nil {
		t.Fatalf("QueryAIBacklog after summary release: %v", err)
	}
	if counts2.SummaryQuotaDeferred != 1 || counts2.SummaryReadyPending != 5 || counts2.ClassificationQuotaDeferred != 2 {
		t.Fatalf("unexpected counts after summary release: %+v", counts2)
	}

	// Release 1 newest classification item.
	relSum, relCls, err = taskbudget.ReleaseQuotaDeferredBacklog(ctx, db, "classification", 1)
	if err != nil {
		t.Fatalf("release classification: %v", err)
	}
	if relSum != 0 || relCls != 1 {
		t.Fatalf("released=(%d,%d) want (0,1)", relSum, relCls)
	}

	var clsNewerAt, clsOlderAt, clsTermAt sql.NullTime
	if err := db.QueryRow(`SELECT classification_attempted_at FROM articles WHERE id = $1`, clsNewer).Scan(&clsNewerAt); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT classification_attempted_at FROM articles WHERE id = $1`, clsOlder).Scan(&clsOlderAt); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT classification_attempted_at FROM articles WHERE id = $1`, clsTerminal).Scan(&clsTermAt); err != nil {
		t.Fatal(err)
	}
	if clsNewerAt.Valid {
		t.Fatalf("expected newest classification to be cleared, got %v", clsNewerAt.Time)
	}
	if !clsOlderAt.Valid || !clsTermAt.Valid {
		t.Fatalf("expected older and terminal classification to remain deferred")
	}

	// Release remaining with task="both" using forced-RLS app role to verify RLS bypass tx works.
	appDB, closeApp := testdb.NewAsApp(t, schema)
	defer closeApp()

	appCounts, err := taskbudget.QueryAIBacklog(ctx, appDB)
	if err != nil {
		t.Fatalf("QueryAIBacklog under app role: %v", err)
	}
	if appCounts.SummaryQuotaDeferred != 1 || appCounts.ClassificationQuotaDeferred != 1 {
		t.Fatalf("unexpected app role counts: %+v", appCounts)
	}

	relSum, relCls, err = taskbudget.ReleaseQuotaDeferredBacklog(ctx, appDB, "both", 10)
	if err != nil {
		t.Fatalf("release both under app role: %v", err)
	}
	if relSum != 1 || relCls != 1 {
		t.Fatalf("released=(%d,%d) want (1,1)", relSum, relCls)
	}

	finalCounts, err := taskbudget.QueryAIBacklog(ctx, appDB)
	if err != nil {
		t.Fatalf("final QueryAIBacklog: %v", err)
	}
	if finalCounts.SummaryQuotaDeferred != 0 || finalCounts.SummaryReadyPending != 6 || finalCounts.ClassificationQuotaDeferred != 0 {
		t.Fatalf("unexpected final counts: %+v", finalCounts)
	}
}
