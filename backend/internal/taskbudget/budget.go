package taskbudget

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

var ErrExceeded = errors.New("任务执行受限，请稍后重试")
var ErrUnavailable = errors.New("任务额度检查暂时不可用，请稍后重试")

type Policy struct {
	Daily, GlobalDaily, Concurrent, GlobalConcurrent int
	Lease                                            time.Duration
	PublicOverflow                                   bool // Personal limits can borrow unused platform capacity.
	AdminDaily                                       int  // Zero uses Daily; never derived from caller-supplied admin claims.
}
type Store struct {
	db                *sql.DB
	observer          func(int, string, string, *time.Time)
	admissionObserver func(bucket, outcome string)
	policyResolver    func(context.Context, string) (Policy, bool)
}

func (s *Store) SetObserver(f func(int, string, string, *time.Time)) { s.observer = f }

// SetAdmissionObserver observes one decision per admitted or limited attempt.
func (s *Store) SetAdmissionObserver(f func(bucket, outcome string)) { s.admissionObserver = f }

// SetPolicyResolver configures a live policy resolver that overrides the
// Daily/GlobalDaily/Concurrent/GlobalConcurrent limits on every admission.
func (s *Store) SetPolicyResolver(fn func(context.Context, string) (Policy, bool)) {
	s.policyResolver = fn
}

func (s *Store) observeAdmission(bucket, outcome string) {
	if s.admissionObserver != nil {
		s.admissionObserver(bucket, outcome)
	}
}

func (s *Store) denied(owner int, bucket, reason string, retry *time.Time) {
	s.observeAdmission(bucket, "denied")
	if s.observer != nil {
		s.observer(owner, bucket, reason, retry)
	}
}

func New(db *sql.DB) *Store { return &Store{db: db} }

// Acquire commits accounting BEFORE work begins. Its release only clears the
// concurrency lease; attempts never refund daily budget on rollback/failure.
func (s *Store) Acquire(parent context.Context, owner int, bucket string, cost int, p Policy) (func(), error) {
	return s.acquire(parent, owner, bucket, cost, p, false)
}

func (s *Store) acquire(parent context.Context, owner int, bucket string, cost int, p Policy, waitForConcurrency bool) (func(), error) {
	if s != nil && s.policyResolver != nil && bucket != "" {
		if live, ok := s.policyResolver(parent, bucket); ok {
			p.Daily = live.Daily
			p.GlobalDaily = live.GlobalDaily
			p.Concurrent = live.Concurrent
			p.GlobalConcurrent = live.GlobalConcurrent
		}
	}
	if s == nil || s.db == nil || owner < 0 || bucket == "" || cost < 1 || p.Daily < 1 || p.GlobalDaily < 1 || p.Concurrent < 1 || p.GlobalConcurrent < 1 || p.Lease <= 0 {
		return nil, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer tx.Rollback()
	// One lock per category, always before counters or lease inspection. All
	// service processes share the lock and UTC date from the database clock.
	if _, err = tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "rss-task-budget:"+bucket); err != nil {
		return nil, ErrUnavailable
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM task_budget_leases WHERE bucket=$1 AND expires_at<=clock_timestamp()`, bucket); err != nil {
		return nil, ErrUnavailable
	}
	var total, own int
	if err = tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE owner_id=$2) FROM task_budget_leases WHERE bucket=$1`, bucket, owner).Scan(&total, &own); err != nil {
		return nil, ErrUnavailable
	}
	if total >= p.GlobalConcurrent {
		if !waitForConcurrency {
			s.denied(owner, bucket, "global_concurrency", nil)
		}
		return nil, &LimitError{Reason: "global_concurrency", Bucket: bucket, Used: total, Limit: p.GlobalConcurrent, RetryAt: nil}
	}
	concurrencyExceeded := owner > 0 && own >= p.Concurrent
	if concurrencyExceeded && !p.PublicOverflow {
		if !waitForConcurrency {
			s.denied(owner, bucket, "user_concurrency", nil)
		}
		return nil, &LimitError{Reason: "user_concurrency", Bucket: bucket, Used: own, Limit: p.Concurrent, RetryAt: nil}
	}
	var day string
	if err = tx.QueryRowContext(ctx, `SELECT (clock_timestamp() AT TIME ZONE 'UTC')::date::text`).Scan(&day); err != nil {
		return nil, ErrUnavailable
	}
	var allUsed, userUsed int
	if err = tx.QueryRowContext(ctx, `SELECT COALESCE(max(used) FILTER(WHERE owner_id=0),0),COALESCE(max(used) FILTER(WHERE owner_id=$2),0) FROM task_budget_daily WHERE bucket=$1 AND day=$3::date`, bucket, owner, day).Scan(&allUsed, &userUsed); err != nil {
		return nil, ErrUnavailable
	}
	reset, _ := time.Parse("2006-01-02", day)
	reset = reset.Add(24 * time.Hour)
	if cost > p.GlobalDaily-allUsed {
		s.denied(owner, bucket, "global_daily", &reset)
		return nil, &LimitError{Reason: "global_daily", Bucket: bucket, Used: allUsed, Limit: p.GlobalDaily, RetryAt: &reset}
	}
	daily := p.Daily
	if owner > 0 && p.AdminDaily > 0 {
		var admin bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1 AND is_admin=true)`, owner).Scan(&admin); err != nil {
			return nil, ErrUnavailable
		}
		if admin {
			daily = p.AdminDaily
		}
	}
	dailyExceeded := owner > 0 && cost > daily-userUsed
	if dailyExceeded && !p.PublicOverflow {
		s.denied(owner, bucket, "user_daily", &reset)
		return nil, &LimitError{Reason: "user_daily", Bucket: bucket, Used: userUsed, Limit: daily, RetryAt: &reset}
	}
	// Owner zero represents platform accounting and the shared lease namespace.
	// The caller's execution context and the task's owner stay intact.
	chargeOwner := owner
	outcome := "personal"
	switch {
	case owner == 0:
		outcome = "system"
	case concurrencyExceeded || dailyExceeded:
		chargeOwner = 0
		outcome = "public"
	}
	owners := []int{0}
	if chargeOwner > 0 {
		owners = append(owners, chargeOwner)
	}
	for _, id := range owners {
		if _, err = tx.ExecContext(ctx, `INSERT INTO task_budget_daily(owner_id,bucket,day,used) VALUES($1,$2,$4::date,$3) ON CONFLICT(owner_id,bucket,day) DO UPDATE SET used=task_budget_daily.used+EXCLUDED.used`, id, bucket, cost, day); err != nil {
			return nil, ErrUnavailable
		}
	}
	var raw [16]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return nil, ErrUnavailable
	}
	id := hex.EncodeToString(raw[:])
	if _, err = tx.ExecContext(ctx, `INSERT INTO task_budget_leases(id,owner_id,bucket,expires_at) VALUES($1,$2,$3,clock_timestamp()+make_interval(secs=>$4))`, id, chargeOwner, bucket, p.Lease.Seconds()); err != nil {
		return nil, ErrUnavailable
	}
	if err = tx.Commit(); err != nil {
		return nil, ErrUnavailable
	}
	s.observeAdmission(bucket, outcome)
	var once sync.Once
	return func() {
		once.Do(func() {
			releaseCtx, c := context.WithTimeout(context.Background(), 5*time.Second)
			defer c()
			_, _ = s.db.ExecContext(releaseCtx, `DELETE FROM task_budget_leases WHERE id=$1`, id)
		})
	}, nil
}

type ownerKey struct{}
type bucketKey struct{}

func WithOwner(ctx context.Context, id int) context.Context {
	return context.WithValue(ctx, ownerKey{}, id)
}
func Owner(ctx context.Context) int { v, _ := ctx.Value(ownerKey{}).(int); return v }
func WithBucket(ctx context.Context, bucket string) context.Context {
	return context.WithValue(ctx, bucketKey{}, bucket)
}
func Bucket(ctx context.Context, fallback string) string {
	if v, ok := ctx.Value(bucketKey{}).(string); ok && v != "" {
		return v
	}
	return fallback
}
func IsDenied(err error) bool    { return errors.Is(err, ErrExceeded) || errors.Is(err, ErrUnavailable) }
func EnvError(name string) error { return fmt.Errorf("%s must be a positive integer", name) }
