package mobilepush

import (
	"context"
	"database/sql"
	"errors"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/bytedance/rss-pal/internal/repository"
)

type Keys struct {
	Private string
	Public  string
}

func LoadKeys(ctx context.Context, db *sql.DB) (Keys, error) {
	const lookup = "SELECT private_key, public_key FROM mobile_push_keys WHERE singleton"
	var keys Keys
	err := db.QueryRowContext(ctx, lookup).Scan(&keys.Private, &keys.Public)
	if !errors.Is(err, sql.ErrNoRows) {
		return keys, err
	}
	private, public, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return Keys{}, err
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO mobile_push_keys (private_key, public_key)
		VALUES ($1, $2) ON CONFLICT (singleton) DO NOTHING
	`, private, public); err != nil {
		return Keys{}, err
	}
	err = db.QueryRowContext(ctx, lookup).Scan(&keys.Private, &keys.Public)
	return keys, err
}

func Enrolled(ctx context.Context, db repository.Querier, userID int, endpoint string) (bool, error) {
	var active bool
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM mobile_push_subscriptions WHERE user_id = $1 AND endpoint = $2)
	`, userID, endpoint).Scan(&active)
	return active, err
}

var ErrEndpointOwned = errors.New("push endpoint belongs to another account")

func ReadPreferences(ctx context.Context, db repository.Querier, userID int, endpoint string) (Preferences, bool, error) {
	p := DefaultPreferences()
	err := db.QueryRowContext(ctx, `SELECT frequency, quiet_hours_enabled, quiet_start_hour, quiet_end_hour
 FROM mobile_push_subscriptions WHERE user_id = $1 AND endpoint = $2`, userID, endpoint).Scan(&p.Frequency, &p.QuietHoursEnabled, &p.QuietStartHour, &p.QuietEndHour)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultPreferences(), false, nil
	}
	return p, err == nil, err
}

func Enroll(ctx context.Context, db repository.Querier, userID int, sub webpush.Subscription, p Preferences) error {
	if err := p.Validate(); err != nil {
		return err
	}
	next := nextDigestWindow(time.Now(), p)
	result, err := db.ExecContext(ctx, `
 INSERT INTO mobile_push_subscriptions (endpoint, user_id, auth, p256dh, frequency, quiet_hours_enabled, quiet_start_hour, quiet_end_hour, due_at)
 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (endpoint) DO NOTHING
 `, sub.Endpoint, userID, sub.Keys.Auth, sub.Keys.P256dh, p.Frequency, p.QuietHoursEnabled, p.QuietStartHour, p.QuietEndHour, next)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); n != 0 || err != nil {
		return err
	}
	result, err = db.ExecContext(ctx, `
 UPDATE mobile_push_subscriptions SET auth = $3, p256dh = $4, frequency = $5, quiet_hours_enabled = $6,
 quiet_start_hour = $7, quiet_end_hour = $8, due_at = $9 WHERE endpoint = $1 AND user_id = $2
 `, sub.Endpoint, userID, sub.Keys.Auth, sub.Keys.P256dh, p.Frequency, p.QuietHoursEnabled, p.QuietStartHour, p.QuietEndHour, next)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if n == 0 && err == nil {
		return ErrEndpointOwned
	}
	return err
}

func UpdatePreferences(ctx context.Context, db repository.Querier, userID int, endpoint string, p Preferences) error {
	if err := p.Validate(); err != nil {
		return err
	}
	result, err := db.ExecContext(ctx, `UPDATE mobile_push_subscriptions SET frequency = $3, quiet_hours_enabled = $4,
 quiet_start_hour = $5, quiet_end_hour = $6, due_at = $7 WHERE endpoint = $1 AND user_id = $2`,
		endpoint, userID, p.Frequency, p.QuietHoursEnabled, p.QuietStartHour, p.QuietEndHour, nextDigestWindow(time.Now(), p))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if n == 0 && err == nil {
		return sql.ErrNoRows
	}
	return err
}

func Remove(ctx context.Context, db repository.Querier, userID int, endpoint string) error {
	_, err := db.ExecContext(ctx, `
		DELETE FROM mobile_push_subscriptions WHERE user_id = $1 AND endpoint = $2
	`, userID, endpoint)
	return err
}
