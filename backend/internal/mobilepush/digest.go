package mobilepush

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/bytedance/rss-pal/internal/repository"
)

const (
	digestInterval = 3 * time.Hour
	deliveryPeriod = 10 * time.Minute
)

var beijingTime = time.FixedZone("Asia/Shanghai", 8*60*60)

func digestWindow(now time.Time) time.Time {
	local := now.In(beijingTime)
	return time.Date(local.Year(), local.Month(), local.Day(), local.Hour()/3*3, 0, 0, 0, beijingTime)
}

type deliverDigest func(context.Context, webpush.Subscription, int, int, string) (int, error)

func Run(ctx context.Context, db *sql.DB) {
	var deliver deliverDigest
	send := func(ctx context.Context, sub webpush.Subscription, recent, total int, title string) (int, error) {
		if deliver == nil {
			keys, err := LoadKeys(ctx, db)
			if err != nil {
				return 0, fmt.Errorf("load Web Push keys: %w", err)
			}
			deliver = newSender(keys).send
		}
		return deliver(ctx, sub, recent, total, title)
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		cycle, cancel := context.WithTimeout(ctx, 2*time.Minute)
		for cycle.Err() == nil {
			handled, err := processNext(cycle, db, send, time.Now())
			if err != nil {
				log.Printf("Mobile push digest: %v", err)
				break
			}
			if !handled {
				break
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func processNext(ctx context.Context, db *sql.DB, send deliverDigest, now time.Time) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	window := digestWindow(now)
	next := window.Add(digestInterval)
	var sub webpush.Subscription
	var userID int
	var previous string
	err = tx.QueryRowContext(ctx, `
		WITH candidate AS (
			SELECT endpoint FROM mobile_push_subscriptions
			WHERE due_at <= $1
			ORDER BY due_at LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		UPDATE mobile_push_subscriptions s SET due_at = $2
		FROM candidate c WHERE s.endpoint = c.endpoint
		RETURNING s.endpoint, s.auth, s.p256dh, s.user_id, s.checked_snapshot::text
	`, window, next).Scan(&sub.Endpoint, &sub.Keys.Auth, &sub.Keys.P256dh, &userID, &previous)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	// Skip delivery when recovering outside the window. The unchanged checkpoint
	// keeps these arrivals eligible at the next boundary.
	if now.Sub(window) >= deliveryPeriod {
		return true, tx.Commit()
	}
	total, recent, title, checkpoint, err := repository.UnreadDigest(ctx, tx, userID, previous)
	if err != nil {
		return false, err
	}
	if recent == 0 {
		_, err := tx.ExecContext(ctx, `
			UPDATE mobile_push_subscriptions SET checked_snapshot = $2::pg_snapshot WHERE endpoint = $1
		`, sub.Endpoint, checkpoint)
		if err != nil {
			return false, err
		}
		return true, tx.Commit()
	}
	// Commit the claim before calling the provider, so an ambiguous response or
	// worker shutdown cannot cause a second delivery in the same window.
	if err := tx.Commit(); err != nil {
		return false, err
	}
	status, err := send(ctx, sub, recent, total, title)
	switch {
	case err != nil:
		log.Printf("Mobile push delivery: %v", err)
		return true, nil
	case status >= 200 && status < 300:
		_, err = db.ExecContext(ctx, `
			UPDATE mobile_push_subscriptions SET checked_snapshot = $5::pg_snapshot
			WHERE endpoint = $1 AND due_at = $2 AND auth = $3 AND p256dh = $4
		`, sub.Endpoint, next, sub.Keys.Auth, sub.Keys.P256dh, checkpoint)
	case status < 500 && status != http.StatusTooManyRequests && status != http.StatusRequestTimeout:
		_, err = db.ExecContext(ctx, `
			DELETE FROM mobile_push_subscriptions
			WHERE endpoint = $1 AND due_at = $2 AND auth = $3 AND p256dh = $4
		`, sub.Endpoint, next, sub.Keys.Auth, sub.Keys.P256dh)
	default:
		log.Printf("Mobile push provider returned HTTP %d", status)
	}
	return true, err
}
