package taskbudget

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	MaxAutomaticAIAttempts = 3
	MinBacklogReleaseLimit = 1
	MaxBacklogReleaseLimit = 5000
)

// AIBacklogCounts describes the current 7-day eligible background AI backlog.
type AIBacklogCounts struct {
	SummaryQuotaDeferred        int `json:"summary_quota_deferred"`
	SummaryReadyPending         int `json:"summary_ready_pending"`
	ClassificationQuotaDeferred int `json:"classification_quota_deferred"`
}

const summaryBacklogEligibleWhere = `
	f.status = 'active'
	AND f.is_active
	AND (a.summary_brief IS NULL OR a.summary_brief = '')
	AND LENGTH(a.content) > 100
	AND COALESCE(a.published_at, a.fetched_at) >= (statement_timestamp() AT TIME ZONE 'UTC') - interval '7 days'
	AND NOT (
		a.media_type IS NOT NULL
		AND (a.media_type LIKE 'video/%' OR a.media_type LIKE 'audio/%')
		AND a.transcript_fetched_at IS NULL
		AND (a.transcript_retry_started_at IS NULL OR a.transcript_retry_started_at + interval '72 hours' > statement_timestamp())
	)
`

const classificationQuotaDeferredWhere = `
	f.status = 'active'
	AND f.is_active
	AND a.category IS NULL
	AND a.content IS NOT NULL
	AND a.content <> ''
	AND NOT a.classification_skipped
	AND COALESCE(a.published_at, a.fetched_at) >= (statement_timestamp() AT TIME ZONE 'UTC') - interval '7 days'
	AND a.classification_attempts < $1
	AND a.classification_attempted_at > statement_timestamp()
`

func beginRLSBypassTx(ctx context.Context, db *sql.DB) (*sql.Tx, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `SELECT set_config('app.bypass_rls', 'true', true)`); err != nil {
		_ = tx.Rollback()
		return nil, err
	}
	return tx, nil
}

// QueryAIBacklog counts 7-day eligible summary and classification backlog items
// across all active feeds using a transaction-local RLS bypass.
func QueryAIBacklog(ctx context.Context, db *sql.DB) (AIBacklogCounts, error) {
	if db == nil {
		return AIBacklogCounts{}, errors.New("backlog db not configured")
	}
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	tx, err := beginRLSBypassTx(qctx, db)
	if err != nil {
		return AIBacklogCounts{}, err
	}
	defer tx.Rollback()

	var counts AIBacklogCounts
	summaryQuery := `
		SELECT
			COUNT(*) FILTER (
				WHERE j.state = 'failed'
				  AND j.attempts < $1
				  AND j.retry_at > clock_timestamp()
				  AND j.last_error LIKE '%额度不足%'
			) AS summary_quota_deferred,
			COUNT(*) FILTER (
				WHERE j.article_id IS NULL
				   OR (j.state = 'failed' AND j.attempts < $1 AND (j.retry_at IS NULL OR j.retry_at <= clock_timestamp()))
				   OR (j.state = 'running' AND j.lease_expires_at <= clock_timestamp() AND j.attempts < $1)
			) AS summary_ready_pending
		FROM articles a
		JOIN feeds f ON f.id = a.feed_id
		LEFT JOIN article_summary_jobs j ON j.article_id = a.id
		WHERE ` + summaryBacklogEligibleWhere

	if err := tx.QueryRowContext(qctx, summaryQuery, MaxAutomaticAIAttempts).Scan(
		&counts.SummaryQuotaDeferred,
		&counts.SummaryReadyPending,
	); err != nil {
		return AIBacklogCounts{}, err
	}

	classificationQuery := `
		SELECT COUNT(*)
		FROM articles a
		JOIN feeds f ON f.id = a.feed_id
		WHERE ` + classificationQuotaDeferredWhere

	if err := tx.QueryRowContext(qctx, classificationQuery, MaxAutomaticAIAttempts).Scan(
		&counts.ClassificationQuotaDeferred,
	); err != nil {
		return AIBacklogCounts{}, err
	}

	if err := tx.Commit(); err != nil {
		return AIBacklogCounts{}, err
	}
	return counts, nil
}

// ReleaseQuotaDeferredBacklog unblocks up to limit newest quota-deferred
// articles for summary, classification, or both tasks.
func ReleaseQuotaDeferredBacklog(ctx context.Context, db *sql.DB, task string, limit int) (int, int, error) {
	if db == nil {
		return 0, 0, errors.New("backlog db not configured")
	}
	task = strings.TrimSpace(task)
	if task != "summary" && task != "classification" && task != "both" {
		return 0, 0, &ValidationError{Message: "不支持的释放任务类型，仅支持 summary、classification 或 both"}
	}
	if limit < MinBacklogReleaseLimit || limit > MaxBacklogReleaseLimit {
		return 0, 0, &ValidationError{Message: fmt.Sprintf("释放数量须为 %d～%d", MinBacklogReleaseLimit, MaxBacklogReleaseLimit)}
	}

	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	tx, err := beginRLSBypassTx(qctx, db)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()

	var releasedSummary, releasedClassification int

	if task == "summary" || task == "both" {
		summaryReleaseQuery := `
			WITH target AS (
				SELECT a.id
				FROM articles a
				JOIN feeds f ON f.id = a.feed_id
				JOIN article_summary_jobs j ON j.article_id = a.id
				WHERE ` + summaryBacklogEligibleWhere + `
				  AND j.state = 'failed'
				  AND j.attempts < $1
				  AND j.retry_at > clock_timestamp()
				  AND j.last_error LIKE '%额度不足%'
				ORDER BY COALESCE(a.published_at, a.fetched_at) DESC, a.id DESC
				LIMIT $2
			)
			UPDATE article_summary_jobs j
			SET retry_at = clock_timestamp(),
			    last_error = '',
			    updated_at = clock_timestamp()
			FROM target t
			WHERE j.article_id = t.id
		`
		res, err := tx.ExecContext(qctx, summaryReleaseQuery, MaxAutomaticAIAttempts, limit)
		if err != nil {
			return 0, 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, 0, err
		}
		releasedSummary = int(n)
	}

	if task == "classification" || task == "both" {
		classificationReleaseQuery := `
			WITH target AS (
				SELECT a.id
				FROM articles a
				JOIN feeds f ON f.id = a.feed_id
				WHERE ` + classificationQuotaDeferredWhere + `
				ORDER BY COALESCE(a.published_at, a.fetched_at) DESC, a.id DESC
				LIMIT $2
			)
			UPDATE articles a
			SET classification_attempted_at = NULL
			FROM target t
			WHERE a.id = t.id
		`
		res, err := tx.ExecContext(qctx, classificationReleaseQuery, MaxAutomaticAIAttempts, limit)
		if err != nil {
			return 0, 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, 0, err
		}
		releasedClassification = int(n)
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return releasedSummary, releasedClassification, nil
}

// QueryAIBacklog queries current 7-day eligible AI backlog counts using the
// store's database connection.
func (s *OverrideStore) QueryAIBacklog(ctx context.Context) (AIBacklogCounts, error) {
	if s == nil || s.db == nil {
		return AIBacklogCounts{}, errors.New("override store db not configured")
	}
	return QueryAIBacklog(ctx, s.db)
}

// ReleaseQuotaDeferredBacklog unblocks up to limit newest quota-deferred
// articles using the store's database connection.
func (s *OverrideStore) ReleaseQuotaDeferredBacklog(ctx context.Context, task string, limit int) (int, int, error) {
	if s == nil || s.db == nil {
		return 0, 0, errors.New("override store db not configured")
	}
	return ReleaseQuotaDeferredBacklog(ctx, s.db, task, limit)
}
