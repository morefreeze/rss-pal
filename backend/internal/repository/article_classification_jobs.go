package repository

import (
	"context"
	"errors"
	"time"

	"github.com/bytedance/rss-pal/internal/taskbudget"
	"github.com/lib/pq"
)

// ClaimClassification persists the attempt before calling AI, so crashes count
// toward the cap too. The timestamp is also a five-minute lease (provider calls
// have a 30-second deadline) and a fencing token for deferred failures/results.
func (r *ArticleRepository) ClaimClassification(ctx context.Context, id int) (time.Time, error) {
	var token time.Time
	err := r.db.QueryRowContext(ctx, `UPDATE articles SET
 classification_attempts=classification_attempts+1, classification_attempted_at=clock_timestamp()
 WHERE id=$1 AND category IS NULL AND classification_attempts < $2
 AND (classification_attempted_at IS NULL OR classification_attempted_at < statement_timestamp()-interval '5 minutes')
 RETURNING classification_attempted_at`, id, MaxAutomaticAIAttempts).Scan(&token)
	return token, err
}

// Admission denials did not call the provider and must not exhaust retries.
func (r *ArticleRepository) FailClassification(id int, token time.Time, cause error) error {
	var limit *taskbudget.LimitError
	if !errors.As(cause, &limit) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := r.db.ExecContext(ctx, `UPDATE articles SET classification_attempts=GREATEST(classification_attempts-1,0),
 classification_attempted_at=GREATEST(clock_timestamp(),COALESCE($3::timestamptz-interval '5 minutes',clock_timestamp()))
 WHERE id=$1 AND classification_attempted_at=$2 AND category IS NULL`, id, token, limit.RetryAt)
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
	_, err := r.db.ExecContext(ctx, `UPDATE articles SET classification_attempts=0, classification_attempted_at=NULL WHERE id=$1 AND category IS NULL`, id)
	return err
}
