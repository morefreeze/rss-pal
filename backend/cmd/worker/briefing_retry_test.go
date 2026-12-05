package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBriefingBackoffDoesNotBlockOtherUsersPagesOrDates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	firstThree := make(chan struct{}, 3)
	releaseFailures := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(releaseFailures) })
	fourth, nextPage, nextDay, weekly := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	day := sh(2026, 12, 1, 0, 0)
	var calls atomic.Int32
	go func() {
		defer close(done)
		runBriefingRounds(ctx, []time.Time{day, day.AddDate(0, 0, -1)}, []time.Time{day}, []time.Duration{time.Hour},
			func(current time.Time, attempt int, final bool) bool {
				if current != day {
					close(nextDay)
					return false
				}
				retry, _ := runDailyAttempt(ctx, attempt, final, func(after, limit int) ([]int, error) {
					var ids []int
					for id := after + 1; id <= min(after+limit, 101); id++ {
						ids = append(ids, id)
					}
					return ids, nil
				}, func(ctx context.Context, id, attempt int) (bool, bool) {
					calls.Add(1)
					if id <= 3 {
						firstThree <- struct{}{}
						select {
						case <-releaseFailures:
						case <-ctx.Done():
						}
						return false, false // Provider failure or quota denial.
					}
					if id == 4 {
						close(fourth)
					}
					if id == 101 {
						close(nextPage)
					}
					return true, false
				}, func(context.Context, int) { t.Error("fallback before retries exhausted") })
				return retry
			}, func(time.Time) { close(weekly) })
	}()
	for i := 0; i < 3; i++ {
		select {
		case <-firstThree:
		case <-time.After(time.Second):
			t.Fatal("first three attempts did not start")
		}
	}
	releaseOnce.Do(func() { close(releaseFailures) })
	for name, finished := range map[string]<-chan struct{}{"fourth user": fourth, "next page": nextPage, "next date": nextDay, "weekly": weekly} {
		select {
		case <-finished:
		case <-time.After(time.Second):
			t.Fatalf("%s blocked by one-hour retry backoff", name)
		}
	}
	if got := calls.Load(); got != 101 {
		t.Fatalf("attempt count=%d, want 101 first attempts", got)
	}
	select {
	case <-done:
		t.Fatal("failed users should still have scheduled retries")
	default:
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel did not stop backoff")
	}
}

func TestBriefingRetryRoundsBoundAttemptsAndFallback(t *testing.T) {
	ctx := context.Background()
	day := sh(2026, 12, 1, 0, 0)
	var failedCalls, successfulCalls, fatalCalls, fallbackCalls, weeklyCalls atomic.Int32
	var saved atomic.Bool
	runBriefingRounds(ctx, []time.Time{day}, []time.Time{day}, []time.Duration{time.Millisecond, time.Millisecond},
		func(_ time.Time, attempt int, final bool) bool {
			retry, err := runDailyAttempt(ctx, attempt, final, func(after, limit int) ([]int, error) {
				if after > 0 {
					return nil, nil
				}
				if saved.Load() {
					return []int{1, 3}, nil
				}
				return []int{1, 2, 3}, nil
			}, func(_ context.Context, id, attempt int) (bool, bool) {
				switch id {
				case 1:
					if got := failedCalls.Add(1); int(got) != attempt {
						t.Errorf("attempt=%d calls=%d", attempt, got)
					}
					return false, false
				case 2:
					successfulCalls.Add(1)
					saved.Store(true)
					return true, false
				default:
					fatalCalls.Add(1)
					return false, true
				}
			}, func(_ context.Context, id int) {
				if id != 1 || attempt != 3 {
					t.Errorf("unexpected fallback id=%d attempt=%d", id, attempt)
				}
				fallbackCalls.Add(1)
			})
			if err != nil {
				t.Fatal(err)
			}
			return retry
		}, func(time.Time) { weeklyCalls.Add(1) })
	if failedCalls.Load() != 3 || successfulCalls.Load() != 1 || fatalCalls.Load() != 3 || fallbackCalls.Load() != 1 || weeklyCalls.Load() != 1 {
		t.Fatalf("failed=%d success=%d fatal=%d fallback=%d weekly=%d", failedCalls.Load(), successfulCalls.Load(), fatalCalls.Load(), fallbackCalls.Load(), weeklyCalls.Load())
	}
}

func TestBriefingNoRetryableFailuresReturnsWithoutBackoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var rounds int
	runBriefingRounds(ctx, []time.Time{time.Now()}, nil, []time.Duration{time.Hour},
		func(time.Time, int, bool) bool { rounds++; return false }, func(time.Time) {})
	if ctx.Err() != nil || rounds != 1 {
		t.Fatalf("unnecessary backoff: rounds=%d err=%v", rounds, ctx.Err())
	}
}
