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

const deliveryPeriod = 10 * time.Minute

var beijingTime = time.FixedZone("Asia/Shanghai", 8*60*60)

type deliverDigest func(context.Context, webpush.Subscription, int, int, string, int) (int, error)

func Run(ctx context.Context, db *sql.DB) {
	var deliver deliverDigest
	send := func(ctx context.Context, sub webpush.Subscription, recent, total int, title string, articleID int) (int, error) {
		if deliver == nil {
			keys, err := LoadKeys(ctx, db)
			if err != nil {
				return 0, fmt.Errorf("load Web Push keys: %w", err)
			}
			deliver = newSender(keys).send
		}
		return deliver(ctx, sub, recent, total, title, articleID)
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

	var sub webpush.Subscription
	var userID int
	var previous string
	var window time.Time
	var prefs Preferences
	err = tx.QueryRowContext(ctx, `SELECT endpoint, auth, p256dh, user_id, checked_snapshot::text,
 due_at, frequency, quiet_hours_enabled, quiet_start_hour, quiet_end_hour
 FROM mobile_push_subscriptions WHERE due_at <= $1 ORDER BY due_at LIMIT 1 FOR UPDATE SKIP LOCKED`, now).
		Scan(&sub.Endpoint, &sub.Keys.Auth, &sub.Keys.P256dh, &userID, &previous, &window,
			&prefs.Frequency, &prefs.QuietHoursEnabled, &prefs.QuietStartHour, &prefs.QuietEndHour)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	next := nextDigestWindow(now, prefs)
	// Invalid legacy/manual configurations stay silent, with a bounded recheck.
	if next.IsZero() {
		next = now.Add(24 * time.Hour)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mobile_push_subscriptions SET due_at = $2 WHERE endpoint = $1`, sub.Endpoint, next); err != nil {
		return false, err
	}
	// Skip delivery when recovering outside the window. The unchanged checkpoint
	// keeps these arrivals eligible at the next boundary.
	if !eligibleWindow(window, prefs) || now.Sub(window) >= deliveryPeriod {
		return true, tx.Commit()
	}
	total, recent, articleID, title, checkpoint, err := repository.UnreadDigest(ctx, tx, userID, previous)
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
	status, err := send(ctx, sub, recent, total, title, articleID)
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
