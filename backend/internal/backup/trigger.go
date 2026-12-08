package backup

import (
	"context"
	"log"
	"path/filepath"
	"sync"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
)

// DebounceQuietPeriod is how long the debouncer waits after the last Trigger
// call before actually writing a backup. Rapid feed adds/deletes coalesce
// into one snapshot.
const DebounceQuietPeriod = 5 * time.Minute

// Runner is a thread-safe owner of a backup directory and the debounce timer
// that drives change-triggered snapshots. Each process (server, worker) makes
// its own Runner; the file format is shared so all snapshots from any process
// end up in the same directory.
type Runner struct {
	dir      string
	database config.DatabaseConfig
	options  config.BackupConfig

	mu    sync.Mutex
	timer *time.Timer

	// inflight prevents a daily tick and a debounced fire from running
	// concurrently — both would succeed but it's wasteful.
	inflight sync.Mutex
}

// NewRunner constructs a Runner. dir is created on first write.
func NewRunner(database config.DatabaseConfig, options config.BackupConfig) *Runner {
	return &Runner{database: database, options: options, dir: options.Dir}
}

// TriggerAsync schedules a backup to run after DebounceQuietPeriod of
// quiescence. Repeated calls within the quiet window reset the timer so a
// burst of changes produces exactly one snapshot.
func (r *Runner) TriggerAsync() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
	}
	r.timer = time.AfterFunc(DebounceQuietPeriod, func() {
		if err := r.RunNow(context.Background()); err != nil {
			log.Printf("backup: debounced run failed: %v", err)
		}
	})
}

// RunManual completes an accepted administrator backup even if the HTTP client
// disconnects. Dump and sync still have their own configured timeouts; shutdown
// and scheduled callers retain cancellation through RunNow instead.
func (r *Runner) RunManual() error {
	return r.RunNow(context.Background())
}

// RunNow streams a full database dump and applies retention. Safe to call
// concurrently with TriggerAsync (the inflight lock serializes).
func (r *Runner) RunNow(ctx context.Context) error {
	r.inflight.Lock()
	defer r.inflight.Unlock()

	path, err := r.writeDump(ctx)
	if err != nil {
		return err
	}
	log.Printf("backup: wrote %s", path)
	r.syncRemote(ctx, path)
	removed, err := pruneDumps(r.dir, time.Now(), r.options.RetentionDays, r.options.RetentionCount, filepath.Base(path))
	if err != nil {
		log.Printf("backup: local dump succeeded but prune failed: %v", err)
		return nil
	}
	if len(removed) > 0 {
		log.Printf("backup: pruned %d old dumps", len(removed))
	}
	return nil
}

// ScheduleDaily starts a ticker that runs the backup every 24h. Returns a
// stop function. If no full dump exists on startup it also fires once
// immediately so a fresh deployment or format upgrade doesn't wait a day.
func (r *Runner) ScheduleDaily(ctx context.Context) (stop func()) {
	files, _ := List(r.dir)
	hasDump := false
	for _, file := range files {
		if _, ok := parseDumpFilename(file.Name); ok {
			hasDump = true
			break
		}
	}
	if !hasDump {
		go func() {
			if err := r.RunNow(ctx); err != nil {
				log.Printf("backup: initial run failed: %v", err)
			}
		}()
	}

	t := time.NewTicker(24 * time.Hour)
	doneCh := make(chan struct{})
	go func() {
		for {
			select {
			case <-t.C:
				if err := r.RunNow(ctx); err != nil {
					log.Printf("backup: daily run failed: %v", err)
				}
			case <-doneCh:
				t.Stop()
				return
			}
		}
	}()
	return func() { close(doneCh) }
}
