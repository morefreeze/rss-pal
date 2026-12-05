package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository/ctxkey"
)

type EventRepository struct {
	db Querier
}

const ArticleEventRetention = 90 * 24 * time.Hour

// DeleteExpired removes one bounded batch of events older than 90 days.
// Call from the worker's bypass pool for global maintenance; request-bound
// repositories retain RLS isolation. Repeat on later ticks until count is zero.
// The caller supplies now for a stable retention boundary and a context deadline.
func (r *EventRepository) DeleteExpired(ctx context.Context, now time.Time, batchSize int) (int64, error) {
	if now.IsZero() || batchSize < 1 || batchSize > 10000 {
		return 0, errors.New("event cleanup requires a nonzero time and batch size between 1 and 10000")
	}
	result, err := r.db.ExecContext(ctx, `
		WITH expired AS (
			SELECT id FROM article_events WHERE occurred_at < $1
			ORDER BY occurred_at, id LIMIT $2 FOR UPDATE SKIP LOCKED
		)
		DELETE FROM article_events e USING expired WHERE e.id = expired.id`, now.UTC().Add(-ArticleEventRetention), batchSize)
	if err != nil {
		return 0, fmt.Errorf("delete expired article events: %w", err)
	}
	return result.RowsAffected()
}

func NewEventRepository(db *sql.DB) *EventRepository {
	return &EventRepository{db: db}
}

// WithCtx returns a repository view bound to the per-request transaction
// stashed under ctxkey.Tx by RLSTxMiddleware. Falls back to the underlying
// handle if no tx is present.
func (r *EventRepository) WithCtx(c ctxkey.CtxGetter) *EventRepository {
	if v, ok := c.Get(ctxkey.Tx); ok {
		if q, ok := v.(Querier); ok {
			return &EventRepository{db: q}
		}
	}
	return r
}

// validEventTypes mirrors the model constants for input validation at the boundary.
var validEventTypes = map[string]bool{
	model.EventTypeExposure:      true,
	model.EventTypeClick:         true,
	model.EventTypeCompletedRead: true,
}

// Insert adds one event row. Caller must validate event_type via IsValidEventType
// before calling — Insert assumes a valid type and lets the DB enforce FKs.
func (r *EventRepository) Insert(userID, articleID int, eventType string) error {
	if !validEventTypes[eventType] {
		return errors.New("invalid event type")
	}
	_, err := r.db.Exec(
		`INSERT INTO article_events (user_id, article_id, event_type) VALUES ($1, $2, $3)`,
		userID, articleID, eventType,
	)
	return err
}

// IsValidEventType exposes the validation map for handlers to early-reject bad input.
func IsValidEventType(t string) bool {
	return validEventTypes[t]
}
