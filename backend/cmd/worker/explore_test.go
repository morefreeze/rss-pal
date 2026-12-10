package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
	explorelogic "github.com/bytedance/rss-pal/internal/explore"
	"github.com/bytedance/rss-pal/internal/model"
	"github.com/bytedance/rss-pal/internal/repository"
	"github.com/bytedance/rss-pal/internal/repository/testdb"
)

var exploreTestShanghai = time.FixedZone("Asia/Shanghai", 8*60*60)

type fakeExploreClock struct {
	mu  sync.Mutex
	now time.Time
}

func (clock *fakeExploreClock) Now() time.Time {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	return clock.now
}
func (clock *fakeExploreClock) Set(now time.Time) {
	clock.mu.Lock()
	defer clock.mu.Unlock()
	clock.now = now
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (buffer *lockedBuffer) Write(value []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.b.Write(value)
}

func (buffer *lockedBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()
	return buffer.b.String()
}

type fakeExploreRegistry struct {
	mu      sync.Mutex
	windows []time.Time
	results []explorelogic.ProviderSyncResult
	err     error
}

type fakeExploreDueCatalog struct {
	sources         []model.ExploreSource
	validationDueAt time.Time
	refreshDueAt    time.Time
	brokenDueAt     time.Time
}

func (catalog *fakeExploreDueCatalog) ListDueSources(validationDueAt, refreshDueAt, brokenDueAt time.Time, _ int) ([]model.ExploreSource, error) {
	catalog.validationDueAt = validationDueAt
	catalog.refreshDueAt = refreshDueAt
	catalog.brokenDueAt = brokenDueAt
	return catalog.sources, nil
}

type fakeExploreEnqueuer struct {
	mu    sync.Mutex
	tasks []repository.ExploreQueueTask
}

func (queue *fakeExploreEnqueuer) Enqueue(sourceID int, taskType string, priority int) (*repository.ExploreQueueTask, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	task := repository.ExploreQueueTask{SourceID: sourceID, TaskType: taskType, Priority: priority}
	queue.tasks = append(queue.tasks, task)
	return &task, nil
}

func (registry *fakeExploreRegistry) SyncDue(_ context.Context, now time.Time) ([]explorelogic.ProviderSyncResult, error) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.windows = append(registry.windows, now)
	return registry.results, registry.err
}

func (registry *fakeExploreRegistry) count() int {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	return len(registry.windows)
}

type fakeExploreQueue struct {
	mu               sync.Mutex
	recoverCalls     int
	claimCalls       int
	windows          []time.Time
	limits           []int
	leases           []time.Duration
	owners           []string
	tasks            []repository.ExploreQueueTask
	recoveryRun      *repository.ExploreFetchRun
	recoveryTasks    []repository.ExploreQueueTask
	recoveryReturned bool
	dispatchOrder    []string
	finishedRun      []int
	renewCalls       []exploreLeaseRenewCall
	expireCalls      []exploreLeaseExpireCall
}

type exploreLeaseRenewCall struct {
	runID int
	token string
	lease time.Duration
}

type exploreLeaseExpireCall struct {
	runID int
	token string
}

func (queue *fakeExploreQueue) RecoverExpired(owner string, lease time.Duration) (*repository.ExploreFetchRun, []repository.ExploreQueueTask, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.recoverCalls++
	queue.dispatchOrder = append(queue.dispatchOrder, "recover")
	if queue.recoveryRun == nil || queue.recoveryReturned {
		return nil, nil, nil
	}
	queue.recoveryReturned = true
	run := *queue.recoveryRun
	tasks := append([]repository.ExploreQueueTask(nil), queue.recoveryTasks...)
	for index := range tasks {
		tasks[index].RunID = &run.ID
		leaseOwner := owner
		leaseToken := "recovered-token"
		tasks[index].LeaseOwner = &leaseOwner
		tasks[index].LeaseToken = &leaseToken
	}
	queue.leases = append(queue.leases, lease)
	return &run, tasks, nil
}

func (queue *fakeExploreQueue) ClaimRun(window time.Time, owner string, lease time.Duration, limit int) (*repository.ExploreFetchRun, []repository.ExploreQueueTask, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.claimCalls++
	queue.dispatchOrder = append(queue.dispatchOrder, "claim")
	queue.windows = append(queue.windows, window)
	queue.limits = append(queue.limits, limit)
	queue.leases = append(queue.leases, lease)
	queue.owners = append(queue.owners, owner)
	runID := 71
	tasks := append([]repository.ExploreQueueTask(nil), queue.tasks...)
	for index := range tasks {
		tasks[index].RunID = &runID
		leaseOwner := owner
		leaseToken := "fresh-token"
		tasks[index].LeaseOwner = &leaseOwner
		tasks[index].LeaseToken = &leaseToken
	}
	return &repository.ExploreFetchRun{ID: runID, WindowAt: window, Status: model.ExploreFetchRunRunning, ClaimedCount: len(tasks)}, tasks, nil
}

func (queue *fakeExploreQueue) FinishRun(runID int, _ error) error {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.finishedRun = append(queue.finishedRun, runID)
	return nil
}

func (queue *fakeExploreQueue) RenewRunLeases(_ context.Context, runID int, token string, lease time.Duration) (int64, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.renewCalls = append(queue.renewCalls, exploreLeaseRenewCall{runID: runID, token: token, lease: lease})
	return 1, nil
}

func (queue *fakeExploreQueue) ExpireRunLeases(_ context.Context, runID int, token string) (int64, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.expireCalls = append(queue.expireCalls, exploreLeaseExpireCall{runID: runID, token: token})
	return 1, nil
}

func (queue *fakeExploreQueue) renewCount() int {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return len(queue.renewCalls)
}

func (queue *fakeExploreQueue) expireSnapshot() []exploreLeaseExpireCall {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return append([]exploreLeaseExpireCall(nil), queue.expireCalls...)
}

func (queue *fakeExploreQueue) snapshot() (int, []time.Time, []int) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return queue.claimCalls, append([]time.Time(nil), queue.windows...), append([]int(nil), queue.limits...)
}

func (queue *fakeExploreQueue) leaseSnapshot() []time.Duration {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return append([]time.Duration(nil), queue.leases...)
}

func (queue *fakeExploreQueue) finishCount() int {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	return len(queue.finishedRun)
}

type fakeExploreTaskHandler struct {
	started chan int
	release chan struct{}
	failID  int
	active  atomic.Int32
	peak    atomic.Int32
	done    atomic.Int32
}

func (handler *fakeExploreTaskHandler) Process(_ context.Context, task repository.ExploreQueueTask) error {
	active := handler.active.Add(1)
	for {
		peak := handler.peak.Load()
		if active <= peak || handler.peak.CompareAndSwap(peak, active) {
			break
		}
	}
	if handler.started != nil {
		handler.started <- task.ID
	}
	if handler.release != nil {
		<-handler.release
	}
	handler.active.Add(-1)
	handler.done.Add(1)
	if task.ID == handler.failID {
		return errors.New("upstream body SECRET-PROFILE")
	}
	return nil
}

type fakeExploreSnapshotRunner struct {
	mu      sync.Mutex
	slots   []time.Time
	cold    int
	started chan time.Time
	release chan struct{}
	retry   bool
}

type fakeExploreCleanup struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (cleanup *fakeExploreCleanup) Cleanup(time.Time) (int64, int64, error) {
	cleanup.mu.Lock()
	defer cleanup.mu.Unlock()
	cleanup.calls++
	return 2, 3, cleanup.err
}

func (cleanup *fakeExploreCleanup) count() int {
	cleanup.mu.Lock()
	defer cleanup.mu.Unlock()
	return cleanup.calls
}

func (runner *fakeExploreSnapshotRunner) GenerateAll(_ context.Context, slotAt, _ time.Time) exploreSnapshotGenerationResult {
	runner.mu.Lock()
	runner.slots = append(runner.slots, slotAt)
	retry := runner.retry
	runner.mu.Unlock()
	if runner.started != nil {
		runner.started <- slotAt
	}
	if runner.release != nil {
		<-runner.release
	}
	if retry {
		return exploreSnapshotGenerationResult{Pending: 1}
	}
	return exploreSnapshotGenerationResult{Done: 1}
}

func (runner *fakeExploreSnapshotRunner) GenerateColdMissing(context.Context, time.Time) exploreSnapshotGenerationResult {
	runner.mu.Lock()
	runner.cold++
	runner.mu.Unlock()
	return exploreSnapshotGenerationResult{}
}

func (runner *fakeExploreSnapshotRunner) setRetry(retry bool) {
	runner.mu.Lock()
	runner.retry = retry
	runner.mu.Unlock()
}

func TestExploreCycleRetriesFailedSnapshotButKeepsSuccessfulSlotGuard(t *testing.T) {
	now := time.Date(2026, 9, 1, 11, 0, 0, 0, exploreTestShanghai)
	snapshots := &fakeExploreSnapshotRunner{retry: true}
	cycle := newExploreCycleForTest(now, &fakeExploreRegistry{}, &fakeExploreQueue{}, &fakeExploreTaskHandler{}, snapshots, log.New(&bytes.Buffer{}, "", 0))
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return snapshots.count() == 1 })
	waitExplore(t, func() bool { return !exploreSnapshotSlotMarked(cycle, now) })
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return snapshots.count() == 2 })
	waitExplore(t, func() bool { return !exploreSnapshotSlotMarked(cycle, now) })

	snapshots.setRetry(false)
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return snapshots.count() == 3 })
	cycle.Run(context.Background())
	time.Sleep(20 * time.Millisecond)
	if got := snapshots.count(); got != 3 {
		t.Fatalf("successful slot generated %d times, want 3 total calls", got)
	}
}

func exploreSnapshotSlotMarked(cycle *exploreCycle, slot time.Time) bool {
	cycle.mu.Lock()
	defer cycle.mu.Unlock()
	_, exists := cycle.snapshotSlots[slot]
	return exists
}

func (runner *fakeExploreSnapshotRunner) count() int {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	return len(runner.slots)
}

func (runner *fakeExploreSnapshotRunner) coldCount() int {
	runner.mu.Lock()
	defer runner.mu.Unlock()
	return runner.cold
}

func newExploreCycleForTest(now time.Time, registry *fakeExploreRegistry, queue *fakeExploreQueue, handler *fakeExploreTaskHandler, snapshots *fakeExploreSnapshotRunner, logger *log.Logger) *exploreCycle {
	return newExploreCycle(exploreCycleDeps{
		clock:            &fakeExploreClock{now: now},
		registry:         registry,
		queue:            queue,
		taskHandler:      handler,
		snapshots:        snapshots,
		batchLimit:       500,
		fetchConcurrency: 5,
		leaseDuration:    10 * time.Minute,
		owner:            "worker-test",
		logger:           logger,
	})
}

func TestExploreCycleRunsProviderSyncThirtyMinutesBeforeSlotAndGuardsImmediateQueueRepeat(t *testing.T) {
	now := time.Date(2026, 9, 1, 10, 30, 0, 0, exploreTestShanghai)
	registry := &fakeExploreRegistry{}
	queue := &fakeExploreQueue{}
	cycle := newExploreCycleForTest(now, registry, queue, &fakeExploreTaskHandler{}, &fakeExploreSnapshotRunner{}, log.New(&bytes.Buffer{}, "", 0))

	cycle.Run(context.Background())
	cycle.Run(context.Background())
	waitExplore(t, func() bool { calls, _, _ := queue.snapshot(); return calls == 1 && registry.count() == 1 })

	if registry.count() != 1 {
		t.Fatalf("provider sync calls = %d, want 1", registry.count())
	}
	calls, windows, limits := queue.snapshot()
	if calls != 1 || !windows[0].Equal(now) {
		t.Fatalf("queue claims = %d windows=%v, want one at %v", calls, windows, now)
	}
	if limits[0] != 500 {
		t.Fatalf("claim limit = %d, want 500", limits[0])
	}
}

func TestExploreCycleRunsCleanupOncePerShanghaiDayAndRetriesFailureWithoutBlocking(t *testing.T) {
	now := time.Date(2026, 9, 1, 3, 0, 0, 0, exploreTestShanghai)
	cleanup := &fakeExploreCleanup{err: errors.New("db unavailable")}
	snapshots := &fakeExploreSnapshotRunner{}
	var output lockedBuffer
	cycle := newExploreCycle(exploreCycleDeps{
		clock: &fakeExploreClock{now: now}, registry: &fakeExploreRegistry{}, queue: &fakeExploreQueue{},
		taskHandler: &fakeExploreTaskHandler{}, snapshots: snapshots, cleanup: cleanup,
		owner: "worker-test", logger: log.New(&output, "", 0),
	})
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return cleanup.count() == 1 })
	if snapshots.count() != 0 || !strings.Contains(output.String(), "cleanup") {
		t.Fatalf("cleanup failure blocked/log missing: snapshots=%d logs=%s", snapshots.count(), output.String())
	}
	cleanup.mu.Lock()
	cleanup.err = nil
	cleanup.mu.Unlock()
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return cleanup.count() == 2 })
	cycle.Run(context.Background())
	time.Sleep(20 * time.Millisecond)
	if cleanup.count() != 2 {
		t.Fatalf("successful daily cleanup repeated: %d", cleanup.count())
	}
}

func TestExploreCycleRecoversOneRunThenClaimsFreshBatchAfterCooldown(t *testing.T) {
	now := time.Date(2026, 9, 1, 10, 30, 0, 0, exploreTestShanghai)
	queue := &fakeExploreQueue{
		recoveryRun:   &repository.ExploreFetchRun{ID: 41, Status: model.ExploreFetchRunFailed, ClaimedCount: 1},
		recoveryTasks: makeExploreTasks(1),
		tasks:         makeExploreTasks(1),
	}
	handler := &fakeExploreTaskHandler{}
	cycle := newExploreCycleForTest(now, &fakeExploreRegistry{}, queue, handler, &fakeExploreSnapshotRunner{}, log.New(&bytes.Buffer{}, "", 0))

	cycle.Run(context.Background())
	waitExplore(t, func() bool { return queue.finishCount() == 1 && exploreQueueIdle(cycle) })
	if calls, _, _ := queue.snapshot(); calls != 0 {
		t.Fatalf("recovery also claimed fresh batch: %d", calls)
	}
	cycle.deps.clock.(*fakeExploreClock).Set(now.Add(time.Minute))
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return handler.done.Load() == 2 && queue.finishCount() == 2 })

	queue.mu.Lock()
	defer queue.mu.Unlock()
	if queue.claimCalls != 1 || queue.recoverCalls < 2 {
		t.Fatalf("recover calls=%d claim calls=%d", queue.recoverCalls, queue.claimCalls)
	}
	claimIndex := -1
	for index, operation := range queue.dispatchOrder {
		if operation == "claim" {
			claimIndex = index
			break
		}
	}
	if claimIndex < 1 {
		t.Fatalf("dispatch order=%v, want recovery before fresh claim", queue.dispatchOrder)
	}
	if len(queue.finishedRun) != 2 || queue.finishedRun[0] != 41 || queue.finishedRun[1] != 71 {
		t.Fatalf("finished runs=%v, want original 41 then fresh 71", queue.finishedRun)
	}
}

func TestScheduledExploreRegistryEnqueuesDueValidationAndRefreshDespiteProviderFailure(t *testing.T) {
	now := time.Date(2026, 9, 1, 10, 30, 0, 0, exploreTestShanghai)
	base := &fakeExploreRegistry{err: errors.New("provider unavailable")}
	catalog := &fakeExploreDueCatalog{sources: []model.ExploreSource{
		{ID: 4, ValidationStatus: model.ExploreValidationPending},
		{ID: 8, ValidationStatus: model.ExploreValidationValid},
		{ID: 12, ValidationStatus: model.ExploreValidationValid, IsBroken: true},
	}}
	queue := &fakeExploreEnqueuer{}
	scheduler := &scheduledExploreRegistry{registry: base, catalog: catalog, queue: queue}
	if _, err := scheduler.SyncDue(context.Background(), now); err == nil {
		t.Fatal("provider failure should remain observable")
	}
	if len(queue.tasks) != 3 {
		t.Fatalf("scheduled tasks = %+v", queue.tasks)
	}
	if queue.tasks[0].SourceID != 4 || queue.tasks[0].TaskType != repository.ExploreTaskValidateSource ||
		queue.tasks[1].SourceID != 8 || queue.tasks[1].TaskType != repository.ExploreTaskRefreshArticles || queue.tasks[1].Priority != repository.ExplorePriorityRecommendationRefresh ||
		queue.tasks[2].SourceID != 12 || queue.tasks[2].Priority != repository.ExplorePriorityBrokenHealthCheck {
		t.Fatalf("scheduled task mapping = %+v", queue.tasks)
	}
	if !catalog.validationDueAt.Equal(now.Add(-30*time.Minute)) || !catalog.refreshDueAt.Equal(now.Add(-3*time.Hour)) || !catalog.brokenDueAt.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("due cutoffs validation=%v refresh=%v broken=%v", catalog.validationDueAt, catalog.refreshDueAt, catalog.brokenDueAt)
	}
}

func TestExploreCycleClampsQueueLimitAndConcurrencyToFive(t *testing.T) {
	now := time.Date(2026, 9, 1, 7, 30, 0, 0, exploreTestShanghai)
	queue := &fakeExploreQueue{tasks: makeExploreTasks(12)}
	handler := &fakeExploreTaskHandler{started: make(chan int, 12), release: make(chan struct{})}
	cycle := newExploreCycle(exploreCycleDeps{
		clock: &fakeExploreClock{now: now}, registry: &fakeExploreRegistry{}, queue: queue,
		taskHandler: handler, snapshots: &fakeExploreSnapshotRunner{}, batchLimit: 999,
		fetchConcurrency: 9, owner: "worker-test", logger: log.New(&bytes.Buffer{}, "", 0),
	})

	cycle.Run(context.Background())
	for index := 0; index < 5; index++ {
		select {
		case <-handler.started:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for five concurrent tasks")
		}
	}
	select {
	case id := <-handler.started:
		t.Fatalf("sixth task %d started before a concurrency slot was released", id)
	case <-time.After(30 * time.Millisecond):
	}
	close(handler.release)
	waitExplore(t, func() bool { return handler.done.Load() == 12 })

	_, _, limits := queue.snapshot()
	if limits[0] != 500 {
		t.Fatalf("claim limit = %d, want hard clamp 500", limits[0])
	}
	if peak := handler.peak.Load(); peak != 5 {
		t.Fatalf("peak task goroutines = %d, want default concurrency 5", peak)
	}
}

func TestExploreCyclePreservesExplicitLowerConcurrencyAndUsesClampedLeaseMath(t *testing.T) {
	low := newExploreCycle(exploreCycleDeps{batchLimit: 500, fetchConcurrency: 2, leaseDuration: time.Minute})
	if low.deps.fetchConcurrency != 2 {
		t.Fatalf("lower concurrency=%d", low.deps.fetchConcurrency)
	}
	high := newExploreCycle(exploreCycleDeps{batchLimit: 500, fetchConcurrency: 9, leaseDuration: time.Minute})
	if high.deps.fetchConcurrency != 5 {
		t.Fatalf("high concurrency=%d", high.deps.fetchConcurrency)
	}
	if high.deps.leaseDuration != requiredExploreLeaseDuration(500, 5) || requiredExploreLeaseDuration(500, 9) != requiredExploreLeaseDuration(500, 5) {
		t.Fatalf("lease high=%v direct9=%v direct5=%v", high.deps.leaseDuration, requiredExploreLeaseDuration(500, 9), requiredExploreLeaseDuration(500, 5))
	}
}

func TestExploreCycleLeaseUsesShortRenewableLease(t *testing.T) {
	now := time.Date(2026, 9, 1, 7, 30, 0, 0, exploreTestShanghai)
	queue := &fakeExploreQueue{}
	cycle := newExploreCycle(exploreCycleDeps{
		clock: &fakeExploreClock{now: now}, registry: &fakeExploreRegistry{}, queue: queue,
		taskHandler: &fakeExploreTaskHandler{}, snapshots: &fakeExploreSnapshotRunner{},
		batchLimit: 500, fetchConcurrency: 5, leaseDuration: 0,
		owner: "worker-test", logger: log.New(&bytes.Buffer{}, "", 0),
	})

	cycle.Run(context.Background())
	waitExplore(t, func() bool { return len(queue.leaseSnapshot()) == 1 })
	lease := queue.leaseSnapshot()[0]
	wantTask := 5 * 20 * time.Second // initial HTML plus at most four alternates
	if exploreTaskWorstCaseDuration != wantTask {
		t.Fatalf("task worst case = %v, want %v", exploreTaskWorstCaseDuration, wantTask)
	}
	if exploreDefaultLease != 5*time.Minute || lease != exploreDefaultLease {
		t.Fatalf("lease = %v, default = %v, want 5m", lease, exploreDefaultLease)
	}
	if required := requiredExploreLeaseDuration(500, 5); required != wantTask+exploreLeaseSafetyMargin {
		t.Fatalf("required minimum lease = %v, want %v", required, wantTask+exploreLeaseSafetyMargin)
	}
}

func TestExploreCycleRenewsLeaseWhileBatchRunsAndExpiresOnShutdown(t *testing.T) {
	now := time.Date(2026, 9, 1, 7, 30, 0, 0, exploreTestShanghai)
	queue := &fakeExploreQueue{tasks: makeExploreTasks(2)}
	handler := &fakeExploreTaskHandler{started: make(chan int, 2), release: make(chan struct{})}
	cycle := newExploreCycle(exploreCycleDeps{
		clock: &fakeExploreClock{now: now}, registry: &fakeExploreRegistry{}, queue: queue,
		taskHandler: handler, snapshots: &fakeExploreSnapshotRunner{},
		batchLimit: 10, fetchConcurrency: 1, leaseDuration: 5 * time.Minute,
		leaseRenewInterval: 15 * time.Millisecond,
		owner:              "worker-test", logger: log.New(&bytes.Buffer{}, "", 0),
	})

	ctx, cancel := context.WithCancel(context.Background())
	cycle.Run(ctx)
	select {
	case <-handler.started:
	case <-time.After(time.Second):
		t.Fatal("first task did not start")
	}

	waitExplore(t, func() bool { return queue.renewCount() >= 2 })

	// Simulate graceful shutdown: cancel ctx, unblock in-flight task, wait for cleanup.
	cancel()
	close(handler.release)
	cycle.Wait(2 * time.Second)

	expires := queue.expireSnapshot()
	if len(expires) != 1 || expires[0].runID != 71 || expires[0].token != "fresh-token" {
		t.Fatalf("expected fenced ExpireRunLeases on shutdown, got %+v", expires)
	}
	if queue.finishCount() != 1 {
		t.Fatalf("expected FinishRun after shutdown, got %d", queue.finishCount())
	}
}

func TestExploreCyclePreservesLongerConfiguredLease(t *testing.T) {
	cycle := newExploreCycle(exploreCycleDeps{batchLimit: 10, fetchConcurrency: 5, leaseDuration: 30 * time.Minute})
	if cycle.deps.leaseDuration != 30*time.Minute {
		t.Fatalf("lease = %v, want configured 30m", cycle.deps.leaseDuration)
	}
}

func TestExploreCycleSnapshotDoesNotWaitForQueueDrainAndNightHasNoSnapshot(t *testing.T) {
	now := time.Date(2026, 9, 1, 8, 0, 0, 0, exploreTestShanghai)
	queue := &fakeExploreQueue{tasks: makeExploreTasks(1)}
	handler := &fakeExploreTaskHandler{started: make(chan int, 1), release: make(chan struct{})}
	snapshots := &fakeExploreSnapshotRunner{started: make(chan time.Time, 1)}
	cycle := newExploreCycleForTest(now, &fakeExploreRegistry{}, queue, handler, snapshots, log.New(&bytes.Buffer{}, "", 0))
	// Start a batch before launching the snapshot cycle.
	cycle.markQueueStarted(now)
	go cycle.runQueueBatch(context.Background())
	select {
	case <-handler.started:
	case <-time.After(time.Second):
		t.Fatal("queue task did not start")
	}

	cycle.Run(context.Background())
	select {
	case slot := <-snapshots.started:
		if !slot.Equal(now) {
			t.Fatalf("snapshot slot = %v, want %v", slot, now)
		}
	case <-time.After(time.Second):
		t.Fatal("snapshot waited for queue drain")
	}
	close(handler.release)

	night := newExploreCycleForTest(time.Date(2026, 9, 2, 3, 0, 0, 0, exploreTestShanghai), &fakeExploreRegistry{}, &fakeExploreQueue{}, &fakeExploreTaskHandler{}, &fakeExploreSnapshotRunner{}, log.New(&bytes.Buffer{}, "", 0))
	night.Run(context.Background())
	waitExplore(t, func() bool { return night.deps.snapshots.(*fakeExploreSnapshotRunner).coldCount() == 1 })
	if night.deps.snapshots.(*fakeExploreSnapshotRunner).count() != 0 {
		t.Fatal("00:00-08:00 must not generate a snapshot")
	}
}

func TestExploreCycleLogsOnlyIdentifiersAndContinuesAfterFailures(t *testing.T) {
	now := time.Date(2026, 9, 1, 13, 30, 0, 0, exploreTestShanghai)
	var output lockedBuffer
	registry := &fakeExploreRegistry{results: []explorelogic.ProviderSyncResult{
		{ProviderID: 9, ProviderKey: "safe-provider", Err: errors.New("provider body PRIVATE-BODY")},
		{ProviderID: 10, ProviderKey: "next-provider", Candidates: 2},
	}}
	queue := &fakeExploreQueue{tasks: makeExploreTasks(3)}
	handler := &fakeExploreTaskHandler{failID: 2}
	cycle := newExploreCycleForTest(now, registry, queue, handler, &fakeExploreSnapshotRunner{}, log.New(&output, "", 0))

	cycle.Run(context.Background())
	// Provider synchronization and queue draining run independently. Wait for
	// both before asserting logs, rather than depending on goroutine scheduling.
	waitExplore(t, func() bool {
		return handler.done.Load() == 3 && queue.finishCount() == 1 && strings.Contains(output.String(), "provider_id=9")
	})
	logs := output.String()
	for _, secret := range []string{"PRIVATE-BODY", "SECRET-PROFILE"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("logs leaked private payload %q: %s", secret, logs)
		}
	}
	for _, identifier := range []string{"provider_id=9", "run_id=71", "task_id=2", "source_id=2"} {
		if !strings.Contains(logs, identifier) {
			t.Fatalf("logs missing %q: %s", identifier, logs)
		}
	}
}

func TestExploreSnapshotCoordinatorKeepsLastDoneAfterFailedGeneration(t *testing.T) {
	store := &fakeSnapshotStore{lastDone: 41, claim: &repository.ExploreSnapshotClaim{Batch: model.ExploreBatch{ID: 52, UserID: 7}}}
	runner := &exploreSnapshotCoordinator{
		users: &fakeExploreUsers{ids: []int{7}}, profiles: &fakeExploreRankInputs{profileErr: errors.New("profile unavailable")},
		store: store, logger: log.New(&bytes.Buffer{}, "", 0),
	}
	runner.GenerateAll(context.Background(), time.Date(2026, 9, 1, 8, 0, 0, 0, exploreTestShanghai), time.Now())
	if store.failed != 52 {
		t.Fatalf("failed batch = %d, want 52", store.failed)
	}
	if store.lastDone != 41 {
		t.Fatalf("last done snapshot changed to %d, want 41", store.lastDone)
	}
}

func TestExploreSnapshotCoordinatorReportsFreshUnownedPendingForRetry(t *testing.T) {
	store := &fakeSnapshotStore{
		claim:      &repository.ExploreSnapshotClaim{Batch: model.ExploreBatch{ID: 52, UserID: 7, Status: model.ExploreBatchPending}},
		claimOwned: false,
	}
	runner := &exploreSnapshotCoordinator{
		users: &fakeExploreUsers{ids: []int{7}}, profiles: &fakeExploreRankInputs{},
		store: store, logger: log.New(&bytes.Buffer{}, "", 0),
	}
	result := runner.GenerateAll(context.Background(), time.Date(2026, 9, 1, 8, 0, 0, 0, exploreTestShanghai), time.Now())
	if result.Pending != 1 || !result.NeedsRetry() {
		t.Fatalf("result = %+v, want one retryable pending user", result)
	}
}

func TestExploreSnapshotCoordinatorRetriesPersistedFailure(t *testing.T) {
	store := &fakeSnapshotStore{
		claim:      &repository.ExploreSnapshotClaim{Batch: model.ExploreBatch{ID: 52, UserID: 7, Status: model.ExploreBatchPending}},
		claimOwned: true,
	}
	runner := &exploreSnapshotCoordinator{
		users: &fakeExploreUsers{ids: []int{7}}, profiles: &fakeExploreRankInputs{profileErr: errors.New("profile unavailable")},
		store: store, logger: log.New(&bytes.Buffer{}, "", 0),
	}
	result := runner.GenerateAll(context.Background(), time.Date(2026, 9, 1, 8, 0, 0, 0, exploreTestShanghai), time.Now())
	if result.FailedPersisted != 1 || !result.NeedsRetry() {
		t.Fatalf("result = %+v, want one retryable persisted failure", result)
	}
}

func TestExploreColdSnapshotClaimsUseFreshTimePerUser(t *testing.T) {
	base := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	claimTimes := []time.Time{base, base.Add(2 * time.Minute)}
	index := 0
	store := &recordingClaimTimesStore{}
	runner := &exploreSnapshotCoordinator{
		users: &fakeExploreUsers{coldIDs: []int{1, 2}}, profiles: &fakeExploreRankInputs{}, store: store,
		logger: log.New(&bytes.Buffer{}, "", 0),
		claimNow: func() time.Time {
			value := claimTimes[index]
			index++
			return value
		},
	}
	runner.GenerateColdMissing(context.Background(), base)
	if len(store.times) != 2 || !store.times[0].Equal(claimTimes[0]) || !store.times[1].Equal(claimTimes[1]) {
		t.Fatalf("claim times=%v want=%v", store.times, claimTimes)
	}
}

func TestExploreRankInputSQLRequiresFreshEnabledObservation(t *testing.T) {
	normalized := strings.Join(strings.Fields(exploreCandidateSQL+" "+exploreObservationSQL), " ")
	for _, fragment := range []string{
		"provider.enabled",
		"observation.last_seen_at >= $1::timestamp - GREATEST(provider.sync_interval_minutes * 2 * INTERVAL '1 minute', INTERVAL '6 hours')",
		"observation.last_seen_at >= $2::timestamp - GREATEST(provider.sync_interval_minutes * 2 * INTERVAL '1 minute', INTERVAL '6 hours')",
	} {
		if !strings.Contains(normalized, fragment) {
			t.Fatalf("candidate SQL missing %q: %s", fragment, normalized)
		}
	}
}

func TestSQLExploreRankInputsUseOnlyOwnedSubscriptionsAndRecentArticles(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	now := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	var userA, userB int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash,shared_visible_from) VALUES ('profile-floor-a','x',$1) RETURNING id`, now.Add(-5*24*time.Hour)).Scan(&userA); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO users(username,password_hash,shared_visible_from) VALUES ('profile-floor-b','x',$1) RETURNING id`, now.Add(-25*24*time.Hour)).Scan(&userB); err != nil {
		t.Fatal(err)
	}
	var sharedFeed, ownedAFeed, ownedBFeed int
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id) VALUES ('https://profile-shared.example/feed','shared',NULL) RETURNING id`).Scan(&sharedFeed); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id) VALUES ('https://profile-a.example/feed','owned-a',$1) RETURNING id`, userA).Scan(&ownedAFeed); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO feeds(url,title,owner_id) VALUES ('https://profile-b.example/feed','owned-b',$1) RETURNING id`, userB).Scan(&ownedBFeed); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO articles(feed_id,title,url,published_at,fetched_at,category,topic,tags) VALUES
			($1,'shared-old','https://profile-shared.example/old',$4,$6,'legacy','legacy',ARRAY['hidden-old']),
			($1,'shared-recent','https://profile-shared.example/recent',$5,$6,'shared','shared',ARRAY['public']),
			($1,'shared-undated','https://profile-shared.example/undated',NULL,$6,'undated','undated',ARRAY['hidden-undated']),
			($2,'owned-a-undated','https://profile-a.example/undated',NULL,$6,'programming','go',ARRAY['backend']),
			($2,'owned-a-before-legacy-floor','https://profile-a.example/before-floor',$4,$6,'programming','go',ARRAY['backend']),
			($2,'owned-a-outside-window','https://profile-a.example/outside-window',$7,$7,'expired','expired',ARRAY['expired']),
			($3,'owned-b-recent','https://profile-b.example/recent',$5,$6,'databases','postgres',ARRAY['storage'])`,
		sharedFeed, ownedAFeed, ownedBFeed, now.Add(-20*24*time.Hour), now.Add(-2*24*time.Hour), now.Add(-24*time.Hour), now.Add(-31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	inputs := &sqlExploreRankInputs{db: db}
	profileA, err := inputs.LoadProfile(context.Background(), userA, now)
	if err != nil {
		t.Fatal(err)
	}
	profileB, err := inputs.LoadProfile(context.Background(), userB, now)
	if err != nil {
		t.Fatal(err)
	}
	assertRecentProfileTitles(t, profileA, []string{"owned-a-before-legacy-floor", "owned-a-undated"})
	assertRecentProfileTitles(t, profileB, []string{"owned-b-recent"})
	assertSubscriptionMetadata(t, profileA, "profile-a.example", "programming", "backend")
	if len(profileA.Subscriptions) != 1 || len(profileB.Subscriptions) != 1 {
		t.Fatalf("profiles inherited unowned or other-user subscriptions: A=%+v B=%+v", profileA.Subscriptions, profileB.Subscriptions)
	}
	assertSubscriptionMetadata(t, profileB, "profile-b.example", "databases", "storage")
}

func TestSQLExploreRankInputsListsOnlyUsersMissingDoneSnapshots(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	var coldUserID, readyUserID int
	if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES ('cold-user','x') RETURNING id`).Scan(&coldUserID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO users(username,password_hash) VALUES ('ready-user','x') RETURNING id`).Scan(&readyUserID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO explore_batches(user_id,slot_at,status,completed_at) VALUES ($1,$2,'done',NOW())`, readyUserID, repository.ExploreColdStartSlotAt); err != nil {
		t.Fatal(err)
	}
	ids, err := (&sqlExploreRankInputs{db: db}).ListColdUserIDs(context.Background(), 0, workerPageSize)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != coldUserID {
		t.Fatalf("cold user ids=%v want [%d]", ids, coldUserID)
	}
}

func assertRecentProfileTitles(t *testing.T, profile explorelogic.ProfileInput, want []string) {
	t.Helper()
	got := make([]string, 0, len(profile.RecentArticles))
	for _, article := range profile.RecentArticles {
		got = append(got, article.Title)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("recent article titles=%v want=%v", got, want)
	}
}

func assertSubscriptionMetadata(t *testing.T, profile explorelogic.ProfileInput, domain, category, tag string) {
	t.Helper()
	for _, subscription := range profile.Subscriptions {
		if subscription.Domain != domain {
			continue
		}
		if subscription.Category != category || !containsExploreString(subscription.Tags, tag) {
			t.Fatalf("subscription %s metadata=%+v want category=%q tag=%q", domain, subscription, category, tag)
		}
		return
	}
	t.Fatalf("subscription %s missing from %+v", domain, profile.Subscriptions)
}

func containsExploreString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestExploreCycleRetriesPersistedSnapshotFailureThenClosesGuardAfterSuccess(t *testing.T) {
	now := time.Date(2026, 9, 1, 8, 0, 0, 0, exploreTestShanghai)
	slot := explorelogic.ExploreScheduleAt(now).SlotAt
	store := &recoveringSnapshotStore{status: model.ExploreBatchPending}
	runner := &exploreSnapshotCoordinator{
		users:    &fakeExploreUsers{ids: []int{7}},
		profiles: &recoveringRankInputs{now: now},
		store:    store,
		logger:   log.New(&bytes.Buffer{}, "", 0),
	}
	clock := &fakeExploreClock{now: now}
	cycle := newExploreCycle(exploreCycleDeps{
		clock: clock, registry: &fakeExploreRegistry{}, queue: &fakeExploreQueue{},
		taskHandler: &fakeExploreTaskHandler{}, snapshots: runner, owner: "worker-test",
		logger: log.New(&bytes.Buffer{}, "", 0),
	})
	t.Cleanup(func() {
		if t.Failed() {
			status, claims, failures, publishes := store.snapshot()
			t.Logf("final snapshot store state: status=%s claims=%d failures=%d publishes=%d", status, claims, failures, publishes)
		}
	})

	cycle.Run(context.Background())
	waitExplore(t, func() bool {
		status, _, failures, _ := store.snapshot()
		return status == model.ExploreBatchFailed && failures == 1 && !exploreSnapshotSlotMarked(cycle, slot)
	})
	clock.Set(now.Add(time.Minute))
	cycle.Run(context.Background())
	waitExplore(t, func() bool {
		status, claims, _, publishes := store.snapshot()
		return status == model.ExploreBatchDone && claims == 2 && publishes == 1 && exploreSnapshotSlotMarked(cycle, slot)
	})
	cycle.Run(context.Background())
	time.Sleep(20 * time.Millisecond)
	if _, claims, _, publishes := store.snapshot(); claims != 2 || publishes != 1 {
		t.Fatalf("closed successful slot ran again: claims=%d publishes=%d", claims, publishes)
	}
}

func TestExploreSnapshotCoordinatorRetriesWhenFailureCannotBePersisted(t *testing.T) {
	store := &fakeSnapshotStore{
		claim:      &repository.ExploreSnapshotClaim{Batch: model.ExploreBatch{ID: 52, UserID: 7, Status: model.ExploreBatchPending}},
		claimOwned: true,
		failErr:    errors.New("database unavailable"),
	}
	runner := &exploreSnapshotCoordinator{
		users: &fakeExploreUsers{ids: []int{7}}, profiles: &fakeExploreRankInputs{profileErr: errors.New("profile unavailable")},
		store: store, logger: log.New(&bytes.Buffer{}, "", 0),
	}
	result := runner.GenerateAll(context.Background(), time.Date(2026, 9, 1, 8, 0, 0, 0, exploreTestShanghai), time.Now())
	if result.FailWriteErrors != 1 || !result.NeedsRetry() {
		t.Fatalf("result = %+v, want one retryable fail-write error", result)
	}
}

func TestSQLExploreQueueFinishRunPersistsBoundedOutcome(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	var doneID, failedID int
	if err := db.QueryRow(`INSERT INTO explore_fetch_runs(window_at,status) VALUES ($1,'running') RETURNING id`, time.Now()).Scan(&doneID); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`INSERT INTO explore_fetch_runs(window_at,status) VALUES ($1,'running') RETURNING id`, time.Now().Add(time.Minute)).Scan(&failedID); err != nil {
		t.Fatal(err)
	}
	queue := newSQLExploreQueue(db)
	if err := queue.FinishRun(doneID, nil); err != nil {
		t.Fatal(err)
	}
	if err := queue.FinishRun(failedID, errors.New(strings.Repeat("界", 1200))); err != nil {
		t.Fatal(err)
	}
	var doneStatus, failedStatus string
	var message *string
	if err := db.QueryRow(`SELECT status FROM explore_fetch_runs WHERE id=$1`, doneID).Scan(&doneStatus); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT status,error_message FROM explore_fetch_runs WHERE id=$1`, failedID).Scan(&failedStatus, &message); err != nil {
		t.Fatal(err)
	}
	if doneStatus != model.ExploreFetchRunDone || failedStatus != model.ExploreFetchRunFailed {
		t.Fatalf("statuses = %q/%q", doneStatus, failedStatus)
	}
	if message == nil || len(*message) > 1000 {
		t.Fatalf("failed error was not safely bounded: %v", message)
	}
}

func TestExploreURLDomain(t *testing.T) {
	if got := exploreURLDomain("https://WWW.Example.com:8443/feed.xml"); got != "www.example.com" {
		t.Fatalf("domain = %q", got)
	}
	if got := exploreURLDomain("not a url"); got != "" {
		t.Fatalf("invalid URL domain = %q", got)
	}
}

func TestNormalizeExploreFeedURLMatchesCatalogCanonicalization(t *testing.T) {
	got := normalizeExploreFeedURL("HTTPS://Example.COM/feed?utm_source=reader#section")
	if got != "https://example.com/feed" {
		t.Fatalf("normalized feed URL = %q", got)
	}
}

func TestNewProductionExploreCycleUsesValidatedConfig(t *testing.T) {
	cycle := newProductionExploreCycle(nil, &config.Config{
		Explore: config.ExploreConfig{FetchBatchLimit: 321, FetchConcurrency: 7},
		RSSHub:  config.RSSHubConfig{BaseURL: "http://rsshub:1200"},
	})
	if cycle.deps.batchLimit != 321 || cycle.deps.fetchConcurrency != 5 {
		t.Fatalf("production explore deps = limit %d concurrency %d", cycle.deps.batchLimit, cycle.deps.fetchConcurrency)
	}
	if cycle.deps.registry == nil || cycle.deps.queue == nil || cycle.deps.taskHandler == nil || cycle.deps.snapshots == nil {
		t.Fatalf("production explore dependencies are incomplete: %+v", cycle.deps)
	}
}

type fakeExploreUsers struct {
	ids     []int
	coldIDs []int
}

func (users *fakeExploreUsers) ListUserIDs(_ context.Context, after, limit int) ([]int, error) {
	return fakeExploreUserPage(users.ids, after, limit), nil
}
func (users *fakeExploreUsers) ListColdUserIDs(_ context.Context, after, limit int) ([]int, error) {
	return fakeExploreUserPage(users.coldIDs, after, limit), nil
}
func fakeExploreUserPage(ids []int, after, limit int) []int {
	var out []int
	for _, id := range ids {
		if id > after && len(out) < limit {
			out = append(out, id)
		}
	}
	return out
}

type fakeExploreRankInputs struct{ profileErr error }

func (inputs *fakeExploreRankInputs) LoadProfile(context.Context, int, time.Time) (explorelogic.ProfileInput, error) {
	return explorelogic.ProfileInput{}, inputs.profileErr
}
func (inputs *fakeExploreRankInputs) LoadCandidates(context.Context, time.Time) ([]explorelogic.RankCandidate, error) {
	return nil, nil
}

type recoveringRankInputs struct {
	mu    sync.Mutex
	calls int
	now   time.Time
}

func (inputs *recoveringRankInputs) LoadProfile(context.Context, int, time.Time) (explorelogic.ProfileInput, error) {
	inputs.mu.Lock()
	defer inputs.mu.Unlock()
	inputs.calls++
	if inputs.calls == 1 {
		return explorelogic.ProfileInput{}, errors.New("profile temporarily unavailable")
	}
	return explorelogic.ProfileInput{}, nil
}

func (inputs *recoveringRankInputs) LoadCandidates(context.Context, time.Time) ([]explorelogic.RankCandidate, error) {
	return []explorelogic.RankCandidate{{
		SourceID: 9, Title: "Reliable source", Domain: "example.com", Topic: "engineering",
		ValidationStatus: model.ExploreValidationValid, HealthScore: 1,
		Articles: []explorelogic.RankArticle{{ID: 19, Title: "Recent article", PublishedAt: inputs.now.Add(-time.Hour), FetchedAt: inputs.now}},
	}}, nil
}

type recoveringSnapshotStore struct {
	mu        sync.Mutex
	status    string
	claims    int
	failures  int
	publishes int
}

func (store *recoveringSnapshotStore) Claim(userID int, slotAt, _ time.Time, _ time.Duration) (*repository.ExploreSnapshotClaim, bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.claims++
	return &repository.ExploreSnapshotClaim{Batch: model.ExploreBatch{ID: 52, UserID: userID, SlotAt: slotAt, Status: store.status}}, true, nil
}

func (store *recoveringSnapshotStore) Publish(_ int, _ repository.ExploreSnapshotGenerationToken, values []repository.ExploreSnapshotSourceInput) (*model.ExploreBatch, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(values) == 0 {
		return nil, errors.New("empty snapshot")
	}
	store.publishes++
	store.status = model.ExploreBatchDone
	return &model.ExploreBatch{ID: 52, Status: model.ExploreBatchDone, SourceCount: len(values)}, nil
}

func (store *recoveringSnapshotStore) Fail(_ int, _ repository.ExploreSnapshotGenerationToken, _ error) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.failures++
	store.status = model.ExploreBatchFailed
	return nil
}

func (store *recoveringSnapshotStore) snapshot() (string, int, int, int) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.status, store.claims, store.failures, store.publishes
}

type fakeSnapshotStore struct {
	claim      *repository.ExploreSnapshotClaim
	claimOwned bool
	claimErr   error
	failErr    error
	lastDone   int
	failed     int
}

type recordingClaimTimesStore struct{ times []time.Time }

func (store *recordingClaimTimesStore) Claim(_ int, _ time.Time, now time.Time, _ time.Duration) (*repository.ExploreSnapshotClaim, bool, error) {
	store.times = append(store.times, now)
	return nil, false, nil
}
func (*recordingClaimTimesStore) Publish(int, repository.ExploreSnapshotGenerationToken, []repository.ExploreSnapshotSourceInput) (*model.ExploreBatch, error) {
	return nil, nil
}
func (*recordingClaimTimesStore) Fail(int, repository.ExploreSnapshotGenerationToken, error) error {
	return nil
}

func (store *fakeSnapshotStore) Claim(int, time.Time, time.Time, time.Duration) (*repository.ExploreSnapshotClaim, bool, error) {
	owned := store.claimOwned
	// Preserve the original fake's default: a configured claim is owned.
	if store.claim != nil && !store.claimOwned && store.claim.Batch.Status == "" {
		owned = true
	}
	return store.claim, owned, store.claimErr
}
func (store *fakeSnapshotStore) Publish(int, repository.ExploreSnapshotGenerationToken, []repository.ExploreSnapshotSourceInput) (*model.ExploreBatch, error) {
	return nil, nil
}
func (store *fakeSnapshotStore) Fail(batchID int, _ repository.ExploreSnapshotGenerationToken, _ error) error {
	store.failed = batchID
	return store.failErr
}

func makeExploreTasks(count int) []repository.ExploreQueueTask {
	tasks := make([]repository.ExploreQueueTask, count)
	for index := range tasks {
		tasks[index] = repository.ExploreQueueTask{ID: index + 1, SourceID: index + 1, TaskType: model.ExploreFetchTaskValidateSource}
	}
	return tasks
}

func waitExplore(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for explore worker")
}

func TestExploreCandidatesRequireRecentSuccessfulFetch(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, tc := range []struct {
		name  string
		hours int
	}{{"fresh", 1}, {"stale", 13}} {
		var id int
		if err := db.QueryRow(`INSERT INTO recommended_feeds(url,normalized_url,title,category,language,validation_status,last_fetched_at) VALUES($1,$1,$2,'test','en','valid',$3) RETURNING id`, "https://"+tc.name+".example/rss", tc.name, now.Add(-time.Duration(tc.hours)*time.Hour)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO explore_source_observations(provider_id,source_id,external_key,last_seen_at) SELECT id,$1,$2,$3 FROM explore_registry_providers WHERE provider_key='chinese-independent'`, id, tc.name, now); err != nil {
			t.Fatal(err)
		}
	}
	candidates, err := (&sqlExploreRankInputs{db: db}).LoadCandidates(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].Title != "fresh" {
		t.Fatalf("stale source can be recommended: %+v", candidates)
	}
}

func TestExploreCandidatesFilterCachedFutureRowsBeforeRecentFive(t *testing.T) {
	db, cleanup := testdb.New(t)
	defer cleanup()
	now := time.Now().UTC().Truncate(time.Microsecond)
	var validSource, validArticle int
	for i, rawURL := range []string{"https://release.example/feed", "https://sandbox.getindico.io/category/0/events.atom"} {
		var source int
		if err := db.QueryRow(`INSERT INTO recommended_feeds(url,normalized_url,title,category,language,validation_status,last_fetched_at) VALUES($1,$1,'Demo framework release','test','en','valid',$2) RETURNING id`, rawURL, now).Scan(&source); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO explore_source_observations(provider_id,source_id,external_key,last_seen_at) SELECT id,$1,$2,$3 FROM explore_registry_providers WHERE provider_key='chinese-independent'`, source, rawURL, now); err != nil {
			t.Fatal(err)
		}
		var article int
		if err := db.QueryRow(`INSERT INTO explore_articles(source_id,url,normalized_url,title,published_at,fetched_at) VALUES ($1,$2,$2,'Valid article',$3,$3) RETURNING id`, source, rawURL+"/article", now).Scan(&article); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			validSource, validArticle = source, article
			for n := 0; n < 6; n++ {
				if _, err := db.Exec(`INSERT INTO explore_articles(source_id,url,normalized_url,title,published_at,fetched_at) VALUES ($1,$2,$2,'Lunar Base Opening',$3,$4)`, source, fmt.Sprintf("https://release.example/future/%d", n), now.AddDate(73, 0, n), now); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	candidates, err := (&sqlExploreRankInputs{db: db}).LoadCandidates(context.Background(), now)
	if err != nil {
		t.Fatal(err)
	}
	got := explorelogic.RankExploreCandidates(explorelogic.ExploreProfile{}, candidates, now)
	if len(got) != 1 || got[0].SourceID != validSource || len(got[0].Articles) != 1 || got[0].Articles[0].ID != validArticle {
		t.Fatalf("cached invalid rows hid a legitimate article or recommended sandbox source: %+v", got)
	}
}

type blockedExploreRegistry struct {
	started chan struct{}
	release chan struct{}
}

func (registry *blockedExploreRegistry) SyncDue(ctx context.Context, _ time.Time) ([]explorelogic.ProviderSyncResult, error) {
	close(registry.started)
	select {
	case <-registry.release:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestExploreContinuousQueueOutsideProviderWindow(t *testing.T) {
	now := time.Date(2026, 9, 1, 3, 12, 34, 0, exploreTestShanghai)
	queue := &fakeExploreQueue{tasks: makeExploreTasks(1)}
	registry := &fakeExploreRegistry{}
	snapshots := &fakeExploreSnapshotRunner{}
	cycle := newExploreCycleForTest(now, registry, queue, &fakeExploreTaskHandler{}, snapshots, log.New(&lockedBuffer{}, "", 0))
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return queue.finishCount() == 1 })
	_, windows, _ := queue.snapshot()
	if len(windows) != 1 || windows[0].Format(time.RFC3339) != now.Truncate(time.Minute).Format(time.RFC3339) {
		t.Fatalf("batch keys=%v", windows)
	}
	if registry.count() != 0 || snapshots.count() != 0 {
		t.Fatal("queue changed provider or snapshot schedule")
	}
}

func TestExploreContinuousQueueDoesNotWaitForProvider(t *testing.T) {
	now := time.Date(2026, 9, 1, 10, 30, 0, 0, exploreTestShanghai)
	registry := &blockedExploreRegistry{started: make(chan struct{}), release: make(chan struct{})}
	defer close(registry.release)
	queue := &fakeExploreQueue{tasks: makeExploreTasks(1)}
	cycle := newExploreCycle(exploreCycleDeps{clock: &fakeExploreClock{now: now}, registry: registry, queue: queue, taskHandler: &fakeExploreTaskHandler{}, logger: log.New(&lockedBuffer{}, "", 0)})
	cycle.Run(context.Background())
	select {
	case <-registry.started:
	case <-time.After(time.Second):
		t.Fatal("provider did not start")
	}
	waitExplore(t, func() bool { return queue.finishCount() == 1 })
}

func TestExploreContinuousQueueCancelledContextDoesNotClaim(t *testing.T) {
	now := time.Date(2026, 9, 1, 10, 30, 0, 0, exploreTestShanghai)
	queue := &fakeExploreQueue{}
	cycle := newExploreCycleForTest(now, &fakeExploreRegistry{}, queue, &fakeExploreTaskHandler{}, &fakeExploreSnapshotRunner{}, log.New(&lockedBuffer{}, "", 0))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cycle.Run(ctx)
	time.Sleep(20 * time.Millisecond)
	if calls, _, _ := queue.snapshot(); calls != 0 {
		t.Fatalf("cancelled run claimed %d batches", calls)
	}
}

func TestExploreContinuousQueueNoOverlapAndCooldownStartsAtFinish(t *testing.T) {
	now := time.Date(2026, 9, 1, 10, 30, 0, 0, exploreTestShanghai)
	clock := &fakeExploreClock{now: now}
	queue := &fakeExploreQueue{tasks: makeExploreTasks(1)}
	handler := &fakeExploreTaskHandler{started: make(chan int, 5), release: make(chan struct{})}
	cycle := newExploreCycleForTest(now, &fakeExploreRegistry{}, queue, handler, &fakeExploreSnapshotRunner{}, log.New(&lockedBuffer{}, "", 0))
	cycle.deps.clock = clock
	cycle.Run(context.Background())
	select {
	case <-handler.started:
	case <-time.After(time.Second):
		t.Fatal("batch did not start")
	}
	clock.Set(now.Add(2 * time.Minute))
	cycle.Run(context.Background())
	time.Sleep(20 * time.Millisecond)
	if calls, _, _ := queue.snapshot(); calls != 1 {
		t.Fatalf("overlapping claims=%d", calls)
	}
	close(handler.release)
	waitExplore(t, func() bool { return queue.finishCount() == 1 && exploreQueueIdle(cycle) })
	clock.Set(now.Add(2*time.Minute + 59*time.Second))
	cycle.Run(context.Background())
	time.Sleep(20 * time.Millisecond)
	if calls, _, _ := queue.snapshot(); calls != 1 {
		t.Fatalf("claimed before cooldown=%d", calls)
	}
	clock.Set(now.Add(3 * time.Minute))
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return queue.finishCount() == 2 })
}

func exploreQueueIdle(cycle *exploreCycle) bool {
	cycle.mu.Lock()
	defer cycle.mu.Unlock()
	return !cycle.queueRunning
}

type failingExploreQueue struct {
	fakeExploreQueue
	calls atomic.Int32
}

func (queue *failingExploreQueue) RecoverExpired(string, time.Duration) (*repository.ExploreFetchRun, []repository.ExploreQueueTask, error) {
	queue.calls.Add(1)
	return nil, nil, errors.New("database unavailable")
}

func TestExploreContinuousQueueFailureAlsoWaitsForCooldown(t *testing.T) {
	now := time.Date(2026, 9, 1, 3, 0, 0, 0, exploreTestShanghai)
	clock := &fakeExploreClock{now: now}
	queue := &failingExploreQueue{}
	cycle := newExploreCycle(exploreCycleDeps{clock: clock, queue: queue, taskHandler: &fakeExploreTaskHandler{}, logger: log.New(&lockedBuffer{}, "", 0)})
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return queue.calls.Load() == 1 && exploreQueueIdle(cycle) })
	for i := 0; i < 10; i++ {
		cycle.Run(context.Background())
	}
	clock.Set(now.Add(time.Minute - time.Nanosecond))
	cycle.Run(context.Background())
	time.Sleep(20 * time.Millisecond)
	if calls := queue.calls.Load(); calls != 1 {
		t.Fatalf("failure hot loop: %d attempts", calls)
	}
	clock.Set(now.Add(time.Minute))
	cycle.Run(context.Background())
	waitExplore(t, func() bool { return queue.calls.Load() == 2 && exploreQueueIdle(cycle) })
}
