package main

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestBriefingPoolBounds100Users(t *testing.T) {
	ids := make([]int, 100)
	for i := range ids {
		ids[i] = i + 1
	}
	var active, peak, completed atomic.Int32
	started := make(chan struct{}, len(ids))
	release := make(chan struct{})
	done := make(chan struct{})
	baseline := runtime.NumGoroutine()
	go func() {
		defer close(done)
		runUserBatch(context.Background(), ids, func(context.Context, int) {
			n := active.Add(1)
			for old := peak.Load(); n > old; old = peak.Load() {
				if peak.CompareAndSwap(old, n) {
					break
				}
			}
			started <- struct{}{}
			<-release
			active.Add(-1)
			completed.Add(1)
		})
	}()
	for i := 0; i < maxConcurrentBriefings; i++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("pool did not start")
		}
	}
	select {
	case <-started:
		t.Fatal("pool exceeded concurrency cap")
	case <-time.After(20 * time.Millisecond):
	}
	// A semaphore inside 100 goroutines has the same active count but still
	// allocates the unbounded queue this pool is intended to eliminate.
	if growth := runtime.NumGoroutine() - baseline; growth > maxConcurrentBriefings+5 {
		close(release)
		<-done
		t.Fatalf("pool allocated %d goroutines for 100 users", growth)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("pool did not drain")
	}
	if completed.Load() != 100 || peak.Load() != maxConcurrentBriefings {
		t.Fatalf("completed=%d peak=%d", completed.Load(), peak.Load())
	}
}

func TestBriefingPoolCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ids := make([]int, 100)
	var calls atomic.Int32
	runUserBatch(ctx, ids, func(ctx context.Context, _ int) { calls.Add(1); cancel() })
	if calls.Load() > maxConcurrentBriefings {
		t.Fatalf("started %d cancelled jobs", calls.Load())
	}
}

func TestUserPagesAdvanceAcrossFailedOrEmptyWork(t *testing.T) {
	var completed atomic.Int32
	pages := 0
	err := forEachUserPage(context.Background(), func(after, limit int) ([]int, error) {
		pages++
		if limit != workerPageSize {
			t.Fatalf("limit=%d", limit)
		}
		if after >= 205 {
			return nil, nil
		}
		ids := []int{}
		for i := after + 1; i <= min(after+limit, 205); i++ {
			ids = append(ids, i)
		}
		return ids, nil
	}, func(context.Context, int) { completed.Add(1) })
	if err != nil || completed.Load() != 205 || pages != 4 {
		t.Fatalf("completed=%d pages=%d err=%v", completed.Load(), pages, err)
	}
	want := errors.New("load failed")
	if err := forEachUserPage(context.Background(), func(int, int) ([]int, error) { return nil, want }, func(context.Context, int) {}); !errors.Is(err, want) {
		t.Fatal(err)
	}
}
