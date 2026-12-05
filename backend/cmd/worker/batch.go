package main

import (
	"context"
	"sync"
)

const workerPageSize = 100
const maxConcurrentBriefings = 3

// Only the fixed workers allocate goroutines. The producer blocks on an
// unbuffered channel instead of allocating one waiting goroutine per user.
func runUserBatch(ctx context.Context, ids []int, work func(context.Context, int)) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for i := 0; i < min(maxConcurrentBriefings, len(ids)); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for id := range jobs {
				if ctx.Err() == nil {
					work(ctx, id)
				}
			}
		}()
	}
produce:
	for _, id := range ids {
		select {
		case <-ctx.Done():
			break produce
		case jobs <- id:
		}
	}
	close(jobs)
	wg.Wait()
}

// Cursor pagination advances even when a user has no candidates or a provider
// fails, and closes each page's SQL rows before starting network work.
func forEachUserPage(ctx context.Context, load func(int, int) ([]int, error), work func(context.Context, int)) error {
	after := 0
	for ctx.Err() == nil {
		ids, err := load(after, workerPageSize)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		runUserBatch(ctx, ids, work)
		after = ids[len(ids)-1]
	}
	return ctx.Err()
}
