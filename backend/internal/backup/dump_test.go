package backup

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bytedance/rss-pal/internal/config"
)

func fakeDump(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pg_dump"), []byte("#!/bin/sh\nset -eu\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func testRunner(t *testing.T) *Runner {
	t.Helper()
	return NewRunner(config.DatabaseConfig{Host: "db", Port: "5432", DBName: "rsspal", User: "app", Password: "app-secret", AdminUser: "admin", AdminPassword: "dump-secret", SSLMode: "disable"}, config.BackupConfig{Dir: t.TempDir(), RetentionDays: 14, RetentionCount: 14, DumpTimeout: 5 * time.Second})
}

func awaitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func TestDumpStreamsAtomicallyWithPrivateCredentials(t *testing.T) {
	r := testRunner(t)
	control := t.TempDir()
	t.Setenv("TEST_CONTROL", control)
	t.Setenv("PGDATABASE", "postgres://hostile:uri-password@elsewhere/ignored")
	fakeDump(t, `
test "$*" = '--format=custom --no-owner --no-privileges --no-password'
test "$PGUSER" = admin
test "$PGPASSWORD" = dump-secret
test "$PGDATABASE" = rsspal
test "$PGOPTIONS" = '-c app.bypass_rls=true'
# Write well beyond pipe capacity before signaling: the parent must drain
# continuously into the file, not wait for child exit or buffer a snapshot.
dd if=/dev/zero bs=1048576 count=8 2>/dev/null
touch "$TEST_CONTROL/ready"
while [ ! -f "$TEST_CONTROL/release" ]; do sleep 0.01; done
printf 'tail'
`)
	done := make(chan error, 1)
	go func() { done <- r.RunNow(context.Background()) }()
	defer func() { _ = os.WriteFile(filepath.Join(control, "release"), nil, 0o600) }()
	awaitFile(t, filepath.Join(control, "ready"))
	files, err := List(r.dir)
	if err != nil || len(files) != 0 {
		t.Fatalf("partial backup visible: %v %v", files, err)
	}
	temps, err := filepath.Glob(filepath.Join(r.dir, ".pgdump-*"))
	if err != nil || len(temps) != 1 {
		t.Fatalf("temporary files: %v %v", temps, err)
	}
	info, err := os.Stat(temps[0])
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 8<<20 || info.Mode().Perm() != 0o600 {
		t.Fatalf("not streamed/private: %v", info)
	}
	if err := os.WriteFile(filepath.Join(control, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	files, err = List(r.dir)
	if err != nil || len(files) != 1 || files[0].Size != (8<<20)+4 || !files[0].HasSaved {
		t.Fatalf("committed files: %v %v", files, err)
	}
	entries, _ := os.ReadDir(r.dir)
	if len(entries) != 1 {
		t.Fatalf("temporary file leaked: %v", entries)
	}
}

func TestDumpFailureCleanupAndSecretSafeErrors(t *testing.T) {
	for _, mode := range []string{"exit", "empty", "timeout", "missing"} {
		t.Run(mode, func(t *testing.T) {
			r := testRunner(t)
			t.Setenv("PGPASSWORD", "inherited-secret")
			var logs bytes.Buffer
			old := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(old)
			switch mode {
			case "exit":
				fakeDump(t, `printf partial; echo "$PGPASSWORD postgres://u:uri-secret@host/db" >&2; exit 7`)
			case "empty":
				fakeDump(t, `exit 0`)
			case "timeout":
				fakeDump(t, `printf partial; sleep 30`)
				r.options.DumpTimeout = 50 * time.Millisecond
			case "missing":
				t.Setenv("PATH", t.TempDir())
			}
			start := time.Now()
			err := r.RunNow(context.Background())
			if err == nil {
				t.Fatal("expected failure")
			}
			if time.Since(start) > 3*time.Second {
				t.Fatal("timeout failed to stop subprocess")
			}
			log.Printf("backup failed: %v", err)
			for _, secret := range []string{"dump-secret", "inherited-secret", "uri-secret", "postgres://"} {
				if strings.Contains(logs.String(), secret) {
					t.Fatal("credentials leaked")
				}
			}
			entries, _ := os.ReadDir(r.dir)
			if len(entries) != 0 {
				t.Fatalf("partial file leaked: %v", entries)
			}
		})
	}
}

func TestRemoteSyncOptionalAndFailureDegrades(t *testing.T) {
	for _, mode := range []string{"disabled", "success", "failure", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			r := testRunner(t)
			fakeDump(t, `printf PGDMP-test`)
			t.Setenv("PGPASSWORD", "inherited-secret")
			t.Setenv("DB_ADMIN_PASSWORD", "admin-secret")
			t.Setenv("DATABASE_URL", "postgres://u:uri-secret@db/name")
			t.Setenv("REMOTE_DEST", t.TempDir())
			var logs bytes.Buffer
			old := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(old)
			switch mode {
			case "success":
				r.options.RemoteSyncCmd = `test -z "${PGPASSWORD+x}${DB_ADMIN_PASSWORD+x}${DATABASE_URL+x}${BACKUP_REMOTE_SYNC_CMD+x}" && test -f "$BACKUP_FILE" && cp "$BACKUP_FILE" "$REMOTE_DEST/$BACKUP_NAME"`
			case "failure":
				r.options.RemoteSyncCmd = `echo 'PGPASSWORD=command-secret postgres://u:uri-secret@db/name'; echo 'stderr-secret' >&2; exit 9`
			case "timeout":
				r.options.RemoteSyncCmd = `sleep 30`
				r.options.RemoteSyncTimeout = 50 * time.Millisecond
			}
			start := time.Now()
			if err := r.RunNow(context.Background()); err != nil {
				t.Fatalf("remote result affected local dump: %v", err)
			}
			if time.Since(start) > 3*time.Second {
				t.Fatal("remote timeout unbounded")
			}
			files, err := List(r.dir)
			if err != nil || len(files) != 1 {
				t.Fatalf("local backup lost: %v %v", files, err)
			}
			for _, secret := range []string{"inherited-secret", "admin-secret", "uri-secret", "command-secret", "stderr-secret", "postgres://"} {
				if strings.Contains(logs.String(), secret) {
					t.Fatal("remote hook leaked secret")
				}
			}
			switch mode {
			case "disabled":
				if strings.Contains(logs.String(), "remote sync") {
					t.Fatal("disabled hook ran")
				}
			case "success":
				data, err := os.ReadFile(filepath.Join(os.Getenv("REMOTE_DEST"), files[0].Name))
				if err != nil || string(data) != "PGDMP-test" || !strings.Contains(logs.String(), "remote sync succeeded") {
					t.Fatalf("upload failed: %v", err)
				}
			default:
				if !strings.Contains(logs.String(), "WARNING") {
					t.Fatal("missing warning")
				}
			}
		})
	}
}

func TestDumpRetentionAndLegacyCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name              string
		days, count, want int
	}{{"default", 14, 14, 14}, {"count", 0, 3, 3}, {"age", 5, 0, 5}, {"disabled", 0, 0, 20}, {"keep-newest", 1, 1, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			now := time.Now().UTC().Truncate(time.Second)
			for i := 0; i < 20; i++ {
				name := fileNamePrefix + now.Add(-time.Duration(i)*24*time.Hour).Format(fileTimeLayout) + dumpSuffix
				if err := os.WriteFile(filepath.Join(dir, name), []byte("dump"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			legacy := fileNamePrefix + now.Add(-100*24*time.Hour).Format(fileTimeLayout) + tarballFileSuffix
			for _, name := range []string{legacy, "unrelated.dump", ".pgdump-partial"} {
				if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			removed, err := PruneDumps(dir, now, tc.days, tc.count)
			if err != nil || len(removed) != 20-tc.want {
				t.Fatalf("prune: %v %v", removed, err)
			}
			files, err := List(dir)
			if err != nil || len(files) != tc.want+1 {
				t.Fatalf("list: %v %v", files, err)
			}
			for _, name := range []string{legacy, "unrelated.dump", ".pgdump-partial"} {
				if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
					t.Fatalf("deleted unrelated/legacy: %s", name)
				}
			}
			if _, err := Prune(dir, now, DefaultRetention); err != nil {
				t.Fatal(err)
			}
			files, _ = List(dir)
			if len(files) != tc.want+1 {
				t.Fatal("legacy prune removed dumps")
			}
		})
	}
}

func TestRunnerSerializesConcurrentDumps(t *testing.T) {
	r := testRunner(t)
	fakeDump(t, `printf PGDMP-test`)
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.RunNow(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	files, err := List(r.dir)
	if err != nil || len(files) != 5 {
		t.Fatalf("dump collision: %v %v", files, err)
	}
}

func TestRunNowAutomaticallyPrunes(t *testing.T) {
	r := testRunner(t)
	fakeDump(t, `printf PGDMP-test`)
	old := fileNamePrefix + time.Now().Add(-30*24*time.Hour).Format(fileTimeLayout) + dumpSuffix
	if err := os.WriteFile(filepath.Join(r.dir, old), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.RunNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(r.dir, old)); !os.IsNotExist(err) {
		t.Fatalf("old dump retained: %v", err)
	}
}

func TestDumpRetentionPreservesLastOldDump(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC().Truncate(time.Second)
	name := fileNamePrefix + now.Add(-90*24*time.Hour).Format(fileTimeLayout) + dumpSuffix
	if err := os.WriteFile(filepath.Join(dir, name), []byte("old dump"), 0o600); err != nil {
		t.Fatal(err)
	}
	removed, err := PruneDumps(dir, now, 14, 14)
	if err != nil || len(removed) != 0 {
		t.Fatalf("last known state deleted: %v %v", removed, err)
	}
}

func TestSameSecondDumpRetentionUsesCommitTime(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		dir := t.TempDir()
		second := time.Now().UTC().Truncate(time.Second)
		older, newer := second.Add(100*time.Millisecond), second.Add(200*time.Millisecond)
		layout := dumpTimeLayout
		if legacy {
			layout = fileTimeLayout
		}
		// Deliberately reverse random suffix ordering relative to commit order.
		oldName := fileNamePrefix + older.Format(layout) + "-999999999.dump"
		newName := fileNamePrefix + newer.Format(layout) + "-111111111.dump"
		for name, stamp := range map[string]time.Time{oldName: older, newName: newer} {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte("dump"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
		files, err := List(dir)
		if err != nil || len(files) != 2 {
			t.Fatalf("list fractional/legacy dump: %v %v", files, err)
		}
		if !legacy && (!files[0].CreatedAt.Equal(newer) || files[0].Name != newName) {
			t.Fatal("nanosecond timestamp lost in listing")
		}
		removed, err := PruneDumps(dir, second.Add(time.Second), 0, 1)
		if err != nil || len(removed) != 1 || removed[0] != oldName {
			t.Fatalf("legacy=%v, deleted wrong same-second dump: %v %v", legacy, removed, err)
		}
	}
}

func TestRunNowProtectsCurrentCommitWhenClockMovesBackwards(t *testing.T) {
	r := testRunner(t)
	r.options.RetentionCount = 1
	fakeDump(t, `printf PGDMP-test`)
	// A previous commit from a clock ahead of us must not displace this one.
	future := fileNamePrefix + time.Now().Add(time.Hour).Format(dumpTimeLayout) + "-999999999.dump"
	if err := os.WriteFile(filepath.Join(r.dir, future), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := r.RunNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	files, err := List(r.dir)
	if err != nil || len(files) != 1 || files[0].Name == future {
		t.Fatalf("current dump pruned: %v %v", files, err)
	}
}

func TestManualBackupTimeoutsRemainBounded(t *testing.T) {
	for _, phase := range []string{"dump", "sync"} {
		t.Run(phase, func(t *testing.T) {
			r := testRunner(t)
			r.options.DumpTimeout = 50 * time.Millisecond
			r.options.RemoteSyncTimeout = 50 * time.Millisecond
			if phase == "dump" {
				fakeDump(t, `printf partial; sleep 30`)
			} else {
				fakeDump(t, `printf PGDMP-test`)
				r.options.DumpTimeout = 5 * time.Second
				r.options.RemoteSyncCmd = `sleep 30`
			}
			start := time.Now()
			err := r.RunManual()
			if time.Since(start) > 3*time.Second {
				t.Fatal("manual execution unbounded")
			}
			if (phase == "dump") != (err != nil) {
				t.Fatalf("unexpected manual result: %v", err)
			}
		})
	}
}
