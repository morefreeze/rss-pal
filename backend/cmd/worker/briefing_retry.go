package main

import (
	"context"
	"sync/atomic"
	"time"
)

// Retries are rounds over paginated missing digests, not sleeping user jobs.
// Only the bounded set of dates is retained between rounds. Successful users
// disappear from the next SQL scan; empty candidates are harmless to recheck.
// All pages/dates and the first weekly pass run before any backoff starts.
func runBriefingRounds(ctx context.Context, days, weeks []time.Time, backoffs []time.Duration,
	daily func(time.Time, int, bool) bool, weekly func(time.Time)) {
	for round := 0; ; round++ {
		var retryDays []time.Time
		for _, day := range days {
			if ctx.Err() != nil {
				return
			}
			if daily(day, round+1, round == len(backoffs)) {
				retryDays = append(retryDays, day)
			}
		}
		if round == 0 {
			for _, week := range weeks {
				if ctx.Err() != nil {
					return
				}
				weekly(week)
			}
		}
		if len(retryDays) == 0 || round == len(backoffs) {
			return
		}
		timer := time.NewTimer(backoffs[round])
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		days = retryDays
	}
}

// Each pool slot covers one attempt (or its final fallback), never a backoff.
// Fatal/no-candidate results do not themselves schedule another round. If a
// different user needs a retry, the next scan rechecks still-missing users,
// allowing changed candidates or recovered DB reads without an unbounded map.
func runDailyAttempt(ctx context.Context, attempt int, final bool,
	load func(int, int) ([]int, error),
	generate func(context.Context, int, int) (bool, bool),
	fallback func(context.Context, int)) (bool, error) {
	var retry atomic.Bool
	err := forEachUserPage(ctx, load, func(ctx context.Context, userID int) {
		ok, fatal := generate(ctx, userID, attempt)
		if ok || fatal || ctx.Err() != nil {
			return
		}
		if final {
			fallback(ctx, userID)
		} else {
			retry.Store(true)
		}
	})
	return retry.Load(), err
}
