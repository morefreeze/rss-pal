package repository

import (
	"context"
	"errors"
	"time"

	"github.com/bytedance/rss-pal/internal/taskbudget"
	"github.com/lib/pq"
)

type contentFilteredError interface {
	ContentFiltered() bool
}

func isContentFilteredError(err error) bool {
	var cf contentFilteredError
	return errors.As(err, &cf) && cf.ContentFiltered()
}

// classificationRetryCooldownExpr returns the SQL interval before the next
// automatic classification attempt. Attempt 1 retries after 5 minutes (matching
// the in-flight execution grace), and attempt 2 backs off to 30 minutes so
// 15-30 minute upstream AI outages recover automatically instead of exhausting
// the 3-attempt budget.
func classificationRetryCooldownExpr(attemptsCol string) string {
	return "CASE WHEN " + attemptsCol + " >= 2 THEN interval '30 minutes' ELSE interval '5 minutes' END"
}

// ClaimClassification persists the attempt before calling AI, so crashes count
// toward the cap too. The timestamp is also a five-minute execution lease
// (provider calls have a 60-second deadline) and a fencing token for deferred
// failures/results.
func (r *ArticleRepository) ClaimClassification(ctx context.Context, id int) (time.Time, error) {
	var token time.Time
	query := `UPDATE articles SET
 classification_attempts=classification_attempts+1, classification_attempted_at=clock_timestamp()
 WHERE id=$1 AND category IS NULL AND NOT classification_skipped AND classification_attempts < $2
 AND (classification_attempted_at IS NULL OR classification_attempted_at < statement_timestamp()-` + classificationRetryCooldownExpr("classification_attempts") + `)
 RETURNING classification_attempted_at`
	err := r.db.QueryRowContext(ctx, query, id, MaxAutomaticAIAttempts).Scan(&token)
	return token, err
}

// FailClassification handles non-retryable classification outcomes:
//   - Provider content-filter rejections mark the article skipped so background
//     workers stop retrying and terminal-failure alerts are not triggered.
//   - Admission denials did not call the provider and must not exhaust retries.
func (r *ArticleRepository) FailClassification(id int, token time.Time, cause error) error {
	if isContentFilteredError(cause) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := r.db.ExecContext(ctx, `UPDATE articles SET classification_skipped=TRUE, classification_attempts=0, classification_attempted_at=NULL
 WHERE id=$1 AND classification_attempted_at=$2 AND category IS NULL`, id, token)
		return err
	}
	var limit *taskbudget.LimitError
	if !errors.As(cause, &limit) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	query := `UPDATE articles SET classification_attempts=GREATEST(classification_attempts-1,0),
 classification_attempted_at=GREATEST(clock_timestamp()+interval '5 minutes',COALESCE($3::timestamptz,clock_timestamp()+interval '5 minutes'))-` +
		classificationRetryCooldownExpr("GREATEST(classification_attempts-1,0)") + `
 WHERE id=$1 AND classification_attempted_at=$2 AND category IS NULL`
	_, err := r.db.ExecContext(ctx, query, id, token, limit.RetryAt)
	return err
}

func (r *ArticleRepository) CompleteClassification(id int, token time.Time, topic string, tags []string, category string) (bool, error) {
	// Empty categories remain eligible, consuming attempts instead of looping
	// indefinitely. Successful categories are already terminal via category.
	result, err := r.db.Exec(`UPDATE articles SET topic=$3, tags=$4, category=$5
 WHERE id=$1 AND classification_attempted_at=$2 AND category IS NULL`, id, token, topic, pq.Array(tags), nullableString(category))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

// ResetClassificationRetries is the explicit operator/manual retry hook. It
// also fences any old result; ordinary queue scans never reset failed work.
func (r *ArticleRepository) ResetClassificationRetries(ctx context.Context, id int) error {
	_, err := r.ResetClassificationRetriesCount(ctx, id)
	return err
}

// ResetClassificationRetriesCount resets classification retry state for a
// single unclassified article and reports how many rows were updated (0 or 1).
func (r *ArticleRepository) ResetClassificationRetriesCount(ctx context.Context, id int) (int64, error) {
	result, err := r.db.ExecContext(ctx, `UPDATE articles SET classification_skipped=FALSE, classification_attempts=0, classification_attempted_at=NULL
 WHERE id=$1 AND category IS NULL AND (classification_skipped OR classification_attempts > 0 OR classification_attempted_at IS NOT NULL)`, id)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ResetTerminalClassificationRetries clears retry exhaustion across all
// terminal-failed classification rows so the worker re-attempts them.
// Matches the opsmonitor ai_terminal_classification predicate.
func (r *ArticleRepository) ResetTerminalClassificationRetries(ctx context.Context) (int64, error) {
	result, err := r.db.ExecContext(ctx, `UPDATE articles SET classification_attempts=0, classification_attempted_at=NULL
 WHERE classification_attempts >= $1 AND category IS NULL
 AND (classification_attempted_at IS NULL OR classification_attempted_at <= clock_timestamp()-interval '5 minutes')`, MaxAutomaticAIAttempts)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
