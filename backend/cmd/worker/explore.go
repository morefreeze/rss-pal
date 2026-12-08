package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	explorelogic "github.com/bytedance/rss-pal/internal/explore"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
)

const (
	exploreMaxBatchLimit      = 500
	exploreDefaultConcurrency = 5
	exploreMaxConcurrency     = 5
	exploreDefaultLease       = 5 * time.Minute
	exploreLeaseRenewInterval = time.Minute
	exploreLeaseShutdownGrace = 5 * time.Second
	exploreQueueCooldown      = time.Minute
	// Single-task worst case: initial source request plus every discovery
	// alternate. With periodic lease renewal during batch execution, the lease
	// only needs to cover one task's worst case plus safety margin rather than
	// all waves of a 500-task batch, bounding crash recovery to a few minutes.
	exploreTaskWorstCaseDuration  = time.Duration(explorelogic.SourceFetchMaxRequests) * explorelogic.SourceFetchRequestTimeout
	exploreLeaseSafetyMargin      = 2 * time.Minute
	exploreSnapshotStaleAfter     = 45 * time.Minute
	exploreColdSnapshotStaleAfter = time.Minute
)

type exploreClock interface{ Now() time.Time }
type realExploreClock struct{}

func (realExploreClock) Now() time.Time { return time.Now() }

type exploreRegistrySyncer interface {
	SyncDue(context.Context, time.Time) ([]explorelogic.ProviderSyncResult, error)
}

type exploreQueueDispatcher interface {
	RecoverExpired(string, time.Duration) (*repository.ExploreFetchRun, []repository.ExploreQueueTask, error)
	ClaimRun(time.Time, string, time.Duration, int) (*repository.ExploreFetchRun, []repository.ExploreQueueTask, error)
	FinishRun(int, error) error
}

type exploreLeaseMaintainer interface {
	RenewRunLeases(context.Context, int, string, time.Duration) (int64, error)
	ExpireRunLeases(context.Context, int, string) (int64, error)
}

type exploreTaskHandler interface {
	Process(context.Context, repository.ExploreQueueTask) error
}

type exploreSnapshotRunner interface {
	GenerateAll(context.Context, time.Time, time.Time) exploreSnapshotGenerationResult
	GenerateColdMissing(context.Context, time.Time) exploreSnapshotGenerationResult
}

type exploreSnapshotCleaner interface {
	Cleanup(time.Time) (int64, int64, error)
}

type exploreSnapshotGenerationResult struct {
	Done            int
	FailedPersisted int
	Pending         int
	FailWriteErrors int
	TransientErrors int
	NoWork          int
}

func (result exploreSnapshotGenerationResult) NeedsRetry() bool {
	return result.FailedPersisted > 0 || result.Pending > 0 || result.FailWriteErrors > 0 || result.TransientErrors > 0
}

type exploreCycleDeps struct {
	clock              exploreClock
	registry           exploreRegistrySyncer
	queue              exploreQueueDispatcher
	taskHandler        exploreTaskHandler
	snapshots          exploreSnapshotRunner
	cleanup            exploreSnapshotCleaner
	batchLimit         int
	fetchConcurrency   int
	leaseDuration      time.Duration
	leaseRenewInterval time.Duration
	owner              string
	logger             *log.Logger
}

// exploreCycle makes independent launch decisions for fixed provider/snapshot
// windows and continuously consumed queue batches.
type exploreCycle struct {
	deps            exploreCycleDeps
	mu              sync.Mutex
	batchWG         sync.WaitGroup
	providerWindows map[time.Time]struct{}
	snapshotSlots   map[time.Time]struct{}
	cleanupDays     map[string]struct{}
	coldRunning     bool
	queueRunning    bool
	queueNextAt     time.Time
}

func newExploreCycle(deps exploreCycleDeps) *exploreCycle {
	if deps.clock == nil {
		deps.clock = realExploreClock{}
	}
	if deps.batchLimit <= 0 || deps.batchLimit > exploreMaxBatchLimit {
		deps.batchLimit = exploreMaxBatchLimit
	}
	if deps.fetchConcurrency <= 0 {
		deps.fetchConcurrency = exploreDefaultConcurrency
	} else if deps.fetchConcurrency > exploreMaxConcurrency {
		deps.fetchConcurrency = exploreMaxConcurrency
	}
	if deps.leaseDuration <= 0 {
		deps.leaseDuration = exploreDefaultLease
	}
	if required := requiredExploreLeaseDuration(deps.batchLimit, deps.fetchConcurrency); deps.leaseDuration < required {
		deps.leaseDuration = required
	}
	if deps.leaseRenewInterval <= 0 {
		deps.leaseRenewInterval = exploreLeaseRenewInterval
	}
	if maxInterval := deps.leaseDuration / 3; maxInterval > 0 && deps.leaseRenewInterval > maxInterval {
		deps.leaseRenewInterval = maxInterval
	}
	if deps.owner == "" {
		deps.owner = newExploreWorkerOwner()
	}
	if deps.logger == nil {
		deps.logger = log.Default()
	}
	return &exploreCycle{
		deps:            deps,
		providerWindows: make(map[time.Time]struct{}),
		snapshotSlots:   make(map[time.Time]struct{}),
		cleanupDays:     make(map[string]struct{}),
	}
}

func requiredExploreLeaseDuration(_, _ int) time.Duration {
	return exploreTaskWorstCaseDuration + exploreLeaseSafetyMargin
}

func newExploreWorkerOwner() string {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err == nil {
		return fmt.Sprintf("worker-%d-%s", os.Getpid(), hex.EncodeToString(random))
	}
	return fmt.Sprintf("worker-%d-%d", os.Getpid(), time.Now().UnixNano())
}

func (cycle *exploreCycle) Run(ctx context.Context) {
	if cycle == nil || ctx.Err() != nil {
		return
	}
	now := cycle.deps.clock.Now()
	if cycle.deps.queue != nil && cycle.markQueueStarted(now) {
		cycle.batchWG.Add(1)
		go func() {
			defer cycle.batchWG.Done()
			cycle.runQueueBatch(ctx)
		}()
	}
	if cycle.deps.snapshots != nil && cycle.markColdStarted() {
		go func() {
			defer cycle.clearColdStarted()
			cycle.deps.snapshots.GenerateColdMissing(ctx, now)
		}()
	}
	cleanupDay := now.In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02")
	if cycle.deps.cleanup != nil && cycle.markCleanupDayStarted(cleanupDay) {
		go func() {
			batches, events, err := cycle.deps.cleanup.Cleanup(now)
			if err != nil {
				cycle.clearCleanupDay(cleanupDay)
				cycle.deps.logger.Printf("explore cleanup day=%s error=true", cleanupDay)
				return
			}
			cycle.deps.logger.Printf("explore cleanup day=%s batches=%d events=%d", cleanupDay, batches, events)
		}()
	}
	schedule := explorelogic.ExploreScheduleAt(now)
	// Launch the current slot before provider work. Snapshot ranking consumes
	// the last validated cache and deliberately never waits for queue drain.
	if schedule.HasCurrent && cycle.deps.snapshots != nil && cycle.markSnapshotSlotStarted(schedule.SlotAt) {
		go func() {
			if cycle.deps.snapshots.GenerateAll(ctx, schedule.SlotAt, now).NeedsRetry() {
				cycle.clearSnapshotSlot(schedule.SlotAt)
			}
		}()
	}
	if window, due := dueExploreProviderWindow(schedule, now); due && cycle.deps.registry != nil && cycle.markProviderWindowStarted(window) {
		go cycle.runProviderWindow(ctx, window, now)
	}
}

func (cycle *exploreCycle) markCleanupDayStarted(day string) bool {
	cycle.mu.Lock()
	defer cycle.mu.Unlock()
	if _, exists := cycle.cleanupDays[day]; exists {
		return false
	}
	cycle.cleanupDays[day] = struct{}{}
	return true
}

func (cycle *exploreCycle) clearCleanupDay(day string) {
	cycle.mu.Lock()
	delete(cycle.cleanupDays, day)
	cycle.mu.Unlock()
}

func dueExploreProviderWindow(schedule explorelogic.ExploreSchedule, now time.Time) (time.Time, bool) {
	window := schedule.NextProviderSyncAt
	return window, !window.IsZero() && !now.Before(window) && now.Before(schedule.NextSlotAt)
}

func (cycle *exploreCycle) markProviderWindowStarted(window time.Time) bool {
	cycle.mu.Lock()
	defer cycle.mu.Unlock()
	if _, exists := cycle.providerWindows[window]; exists {
		return false
	}
	cycle.providerWindows[window] = struct{}{}
	return true
}

func (cycle *exploreCycle) markSnapshotSlotStarted(slot time.Time) bool {
	cycle.mu.Lock()
	defer cycle.mu.Unlock()
	if _, exists := cycle.snapshotSlots[slot]; exists {
		return false
	}
	cycle.snapshotSlots[slot] = struct{}{}
	return true
}

func (cycle *exploreCycle) clearSnapshotSlot(slot time.Time) {
	cycle.mu.Lock()
	delete(cycle.snapshotSlots, slot)
	cycle.mu.Unlock()
}

func (cycle *exploreCycle) markColdStarted() bool {
	cycle.mu.Lock()
	defer cycle.mu.Unlock()
	if cycle.coldRunning {
		return false
	}
	cycle.coldRunning = true
	return true
}

func (cycle *exploreCycle) clearColdStarted() {
	cycle.mu.Lock()
	cycle.coldRunning = false
	cycle.mu.Unlock()
}

func (cycle *exploreCycle) runProviderWindow(ctx context.Context, window, now time.Time) {
	started := time.Now()
	results, err := cycle.deps.registry.SyncDue(ctx, now)
	if err != nil {
		cycle.deps.logger.Printf("explore provider_sync window=%s error=true duration_ms=%d", window.Format(time.RFC3339), time.Since(started).Milliseconds())
	} else {
		candidates, failures := 0, 0
		for _, result := range results {
			candidates += result.Candidates
			if result.Err != nil {
				failures++
				cycle.deps.logger.Printf("explore provider_sync provider_id=%d error=true", result.ProviderID)
			}
		}
		cycle.deps.logger.Printf("explore provider_sync window=%s providers=%d failures=%d candidates=%d duration_ms=%d", window.Format(time.RFC3339), len(results), failures, candidates, time.Since(started).Milliseconds())
	}
}

func (cycle *exploreCycle) markQueueStarted(now time.Time) bool {
	cycle.mu.Lock()
	defer cycle.mu.Unlock()
	if cycle.queueRunning || now.Before(cycle.queueNextAt) {
		return false
	}
	cycle.queueRunning = true
	return true
}

func (cycle *exploreCycle) runQueueBatch(ctx context.Context) {
	defer func() {
		cycle.mu.Lock()
		cycle.queueNextAt = cycle.deps.clock.Now().Add(exploreQueueCooldown)
		cycle.queueRunning = false
		cycle.mu.Unlock()
	}()
	// Keep the legacy Shanghai wall-clock convention of window_at.
	cycle.processQueueWindow(ctx, cycle.deps.clock.Now().In(time.FixedZone("Asia/Shanghai", 8*60*60)).Truncate(time.Minute))
}

func (cycle *exploreCycle) processQueueWindow(ctx context.Context, window time.Time) {
	if ctx.Err() != nil {
		return
	}
	// Recovery consumes this cycle's single batch. A fresh batch waits until
	// the recovered run finishes and the completion cooldown has elapsed.
	run, tasks, err := cycle.deps.queue.RecoverExpired(cycle.deps.owner, cycle.deps.leaseDuration)
	if err != nil {
		cycle.deps.logger.Printf("explore queue_recover window=%s error=true", window.Format(time.RFC3339))
		return
	}
	if run != nil && len(tasks) > 0 {
		cycle.processTaskRun(ctx, run, tasks)
		return
	}
	if ctx.Err() != nil {
		return
	}
	run, tasks, err = cycle.deps.queue.ClaimRun(window, cycle.deps.owner, cycle.deps.leaseDuration, cycle.deps.batchLimit)
	if err != nil {
		cycle.deps.logger.Printf("explore queue_claim window=%s error=true", window.Format(time.RFC3339))
		return
	}
	if run == nil || len(tasks) == 0 {
		return
	}
	cycle.processTaskRun(ctx, run, tasks)
}

func (cycle *exploreCycle) Wait(timeout time.Duration) {
	if cycle == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		cycle.batchWG.Wait()
		close(done)
	}()
	if timeout <= 0 {
		<-done
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func exploreBatchLeaseToken(tasks []repository.ExploreQueueTask) string {
	for _, task := range tasks {
		if task.LeaseToken != nil && *task.LeaseToken != "" {
			return *task.LeaseToken
		}
	}
	return ""
}

func (cycle *exploreCycle) processTaskRun(ctx context.Context, run *repository.ExploreFetchRun, tasks []repository.ExploreQueueTask) {
	started := time.Now()
	maintainer, _ := cycle.deps.queue.(exploreLeaseMaintainer)
	leaseToken := exploreBatchLeaseToken(tasks)

	var stopHeartbeat func()
	if maintainer != nil && leaseToken != "" && ctx.Err() == nil {
		hbCtx, cancelHB := context.WithCancel(ctx)
		hbDone := make(chan struct{})
		interval := cycle.deps.leaseRenewInterval
		if interval <= 0 {
			interval = exploreLeaseRenewInterval
		}
		go func() {
			defer close(hbDone)
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-hbCtx.Done():
					return
				case <-ticker.C:
					renewCtx, cancelRenew := context.WithTimeout(hbCtx, exploreLeaseShutdownGrace)
					renewed, err := maintainer.RenewRunLeases(renewCtx, run.ID, leaseToken, cycle.deps.leaseDuration)
					cancelRenew()
					if err != nil && hbCtx.Err() == nil {
						cycle.deps.logger.Printf("explore lease_renew run_id=%d error=true", run.ID)
					} else if err == nil && renewed == 0 {
						return
					}
				}
			}
		}()
		stopHeartbeat = func() {
			cancelHB()
			<-hbDone
		}
	}

	jobs := make(chan repository.ExploreQueueTask)
	var workers sync.WaitGroup
	var failures atomic.Int32
	workerCount := cycle.deps.fetchConcurrency
	if workerCount > len(tasks) {
		workerCount = len(tasks)
	}
	workers.Add(workerCount)
	for index := 0; index < workerCount; index++ {
		go func() {
			defer workers.Done()
			for task := range jobs {
				if err := cycle.deps.taskHandler.Process(ctx, task); err != nil {
					failures.Add(1)
					cycle.deps.logger.Printf("explore task run_id=%d task_id=%d source_id=%d error=true", run.ID, task.ID, task.SourceID)
				}
			}
		}()
	}
	for _, task := range tasks {
		select {
		case <-ctx.Done():
			failures.Add(1)
		case jobs <- task:
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(jobs)
	workers.Wait()
	if stopHeartbeat != nil {
		stopHeartbeat()
	}
	if ctx.Err() != nil && maintainer != nil && leaseToken != "" {
		expireCtx, cancelExpire := context.WithTimeout(context.Background(), exploreLeaseShutdownGrace)
		released, err := maintainer.ExpireRunLeases(expireCtx, run.ID, leaseToken)
		cancelExpire()
		if err != nil {
			cycle.deps.logger.Printf("explore lease_release run_id=%d error=true", run.ID)
		} else if released > 0 {
			cycle.deps.logger.Printf("explore lease_release run_id=%d released=%d", run.ID, released)
		}
	}
	failureCount := int(failures.Load())
	var runErr error
	if failureCount > 0 {
		runErr = safeExploreError(fmt.Sprintf("task failures=%d", failureCount))
	}
	if err := cycle.deps.queue.FinishRun(run.ID, runErr); err != nil {
		cycle.deps.logger.Printf("explore queue_finish run_id=%d error=true", run.ID)
	}
	cycle.deps.logger.Printf("explore queue_run run_id=%d claimed=%d failures=%d duration_ms=%d", run.ID, len(tasks), failureCount, time.Since(started).Milliseconds())
}

func startExploreWorker(ctx context.Context, cycle *exploreCycle) {
	cycle.Run(ctx)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cycle.Run(ctx)
			}
		}
	}()
}

type exploreUserLister interface {
	ListUserIDs(context.Context, int, int) ([]int, error)
	ListColdUserIDs(context.Context, int, int) ([]int, error)
}

type exploreRankInputLoader interface {
	LoadProfile(context.Context, int, time.Time) (explorelogic.ProfileInput, error)
	LoadCandidates(context.Context, time.Time) ([]explorelogic.RankCandidate, error)
}

type exploreSnapshotStore interface {
	Claim(int, time.Time, time.Time, time.Duration) (*repository.ExploreSnapshotClaim, bool, error)
	Publish(int, repository.ExploreSnapshotGenerationToken, []repository.ExploreSnapshotSourceInput) (*model.ExploreBatch, error)
	Fail(int, repository.ExploreSnapshotGenerationToken, error) error
}

type exploreSnapshotCoordinator struct {
	users    exploreUserLister
	profiles exploreRankInputLoader
	store    exploreSnapshotStore
	logger   *log.Logger
	claimNow func() time.Time
}

func (runner *exploreSnapshotCoordinator) GenerateAll(ctx context.Context, slotAt, now time.Time) exploreSnapshotGenerationResult {
	return runner.generatePages(ctx, runner.users.ListUserIDs, slotAt, now, exploreSnapshotStaleAfter)
}

func (runner *exploreSnapshotCoordinator) GenerateColdMissing(ctx context.Context, now time.Time) exploreSnapshotGenerationResult {
	return runner.generatePages(ctx, runner.users.ListColdUserIDs, repository.ExploreColdStartSlotAt, now, exploreColdSnapshotStaleAfter)
}

func (runner *exploreSnapshotCoordinator) generatePages(ctx context.Context, load func(context.Context, int, int) ([]int, error), slotAt, now time.Time, staleAfter time.Duration) exploreSnapshotGenerationResult {
	result := exploreSnapshotGenerationResult{}
	after := 0
	for ctx.Err() == nil {
		ids, err := load(ctx, after, workerPageSize)
		if err != nil {
			result.TransientErrors++
			runner.logger.Printf("explore snapshot list_users_error=true")
			return result
		}
		if len(ids) == 0 {
			if after == 0 {
				result.NoWork++
			}
			return result
		}
		page := runner.generateUsers(ctx, ids, slotAt, now, staleAfter)
		result.Done += page.Done
		result.FailedPersisted += page.FailedPersisted
		result.Pending += page.Pending
		result.FailWriteErrors += page.FailWriteErrors
		result.TransientErrors += page.TransientErrors
		result.NoWork += page.NoWork
		after = ids[len(ids)-1]
	}
	result.TransientErrors++
	return result
}

func (runner *exploreSnapshotCoordinator) generateUsers(ctx context.Context, userIDs []int, slotAt, now time.Time, staleAfter time.Duration) exploreSnapshotGenerationResult {
	started := time.Now()
	result := exploreSnapshotGenerationResult{}
	candidates, candidateErr := runner.profiles.LoadCandidates(ctx, now)
	for _, userID := range userIDs {
		claimAt := time.Now()
		if runner.claimNow != nil {
			claimAt = runner.claimNow()
		}
		claim, owned, err := runner.store.Claim(userID, slotAt, claimAt, staleAfter)
		if err != nil {
			result.TransientErrors++
			runner.logger.Printf("explore snapshot user_id=%d slot=%s claim_error=true", userID, slotAt.Format(time.RFC3339))
			continue
		}
		if !owned || claim == nil {
			if claim == nil || claim.Batch.Status == model.ExploreBatchPending {
				result.Pending++
			} else {
				result.NoWork++
			}
			continue
		}
		if candidateErr != nil {
			runner.recordSnapshotFailure(&result, claim, safeExploreError("candidate input unavailable"))
			runner.logger.Printf("explore snapshot batch_id=%d user_id=%d slot=%s input_error=true", claim.Batch.ID, userID, slotAt.Format(time.RFC3339))
			continue
		}
		profileInput, err := runner.profiles.LoadProfile(ctx, userID, now)
		if err != nil {
			runner.recordSnapshotFailure(&result, claim, safeExploreError("profile input unavailable"))
			runner.logger.Printf("explore snapshot batch_id=%d user_id=%d slot=%s profile_error=true", claim.Batch.ID, userID, slotAt.Format(time.RFC3339))
			continue
		}
		ranked := explorelogic.RankExploreCandidates(explorelogic.BuildExploreProfile(profileInput), candidates, now)
		discarded := len(candidates) - len(ranked)
		values := make([]repository.ExploreSnapshotSourceInput, len(ranked))
		for index, value := range ranked {
			values[index] = repository.ExploreSnapshotSourceInput{SourceID: value.SourceID, Score: value.Score, Topic: value.Topic, Reason: value.Reason}
		}
		if _, err := runner.store.Publish(claim.Batch.ID, claim.GenerationToken, values); err != nil {
			runner.recordSnapshotFailure(&result, claim, safeExploreError("snapshot publish failed"))
			runner.logger.Printf("explore snapshot batch_id=%d user_id=%d slot=%s publish_error=true candidates=%d discarded=%d", claim.Batch.ID, userID, slotAt.Format(time.RFC3339), len(values), discarded)
			continue
		}
		result.Done++
		runner.logger.Printf("explore snapshot batch_id=%d user_id=%d slot=%s candidates=%d discarded=%d", claim.Batch.ID, userID, slotAt.Format(time.RFC3339), len(values), discarded)
	}
	runner.logger.Printf("explore snapshot slot=%s users=%d done=%d failed_persisted=%d pending=%d fail_write_errors=%d transient_errors=%d no_work=%d candidates=%d duration_ms=%d", slotAt.Format(time.RFC3339), len(userIDs), result.Done, result.FailedPersisted, result.Pending, result.FailWriteErrors, result.TransientErrors, result.NoWork, len(candidates), time.Since(started).Milliseconds())
	return result
}

func (runner *exploreSnapshotCoordinator) recordSnapshotFailure(result *exploreSnapshotGenerationResult, claim *repository.ExploreSnapshotClaim, cause error) {
	if err := runner.store.Fail(claim.Batch.ID, claim.GenerationToken, cause); err != nil {
		result.FailWriteErrors++
		return
	}
	result.FailedPersisted++
}

type safeExploreError string

func (err safeExploreError) Error() string { return string(err) }
