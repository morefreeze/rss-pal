package backup

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const dumpSuffix = ".dump"
const dumpTimeLayout = "20060102-150405.000000000"

// writeDump connects pg_dump's stdout directly to a private file: database
// contents never pass through a Go buffer. Only a successful, flushed dump
// becomes visible to List/download via a same-directory atomic rename.
func (r *Runner) writeDump(ctx context.Context) (string, error) {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(r.dir, ".pgdump-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	timeout := r.options.DumpTimeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := backupCommand(ctx, "pg_dump", "--format=custom", "--no-owner", "--no-privileges", "--no-password")
	db := r.database
	user, password := db.AdminUser, db.AdminPassword
	if user == "" {
		user, password = db.User, db.Password
	}
	connectTimeout := db.ConnectTimeoutSeconds
	if connectTimeout <= 0 {
		connectTimeout = 10
	}
	// libpq variables avoid password/connection-string exposure in argv.
	cmd.Env = append(backupEnvironment(), "PGHOST="+db.Host, "PGPORT="+db.Port,
		"PGDATABASE="+db.DBName, "PGUSER="+user, "PGPASSWORD="+password,
		"PGSSLMODE="+db.SSLMode, "PGCONNECT_TIMEOUT="+strconv.Itoa(connectTimeout),
		"PGOPTIONS=-c app.bypass_rls=true")
	cmd.Stdout = f
	// Deliberately discard child stderr: even libpq errors can echo a secret
	// supplied in configuration. Report only a bounded, credential-free status.
	if err := cmd.Run(); err != nil {
		return "", commandFailure(ctx, "pg_dump", err)
	}
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() == 0 {
		return "", errors.New("pg_dump produced an empty file")
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	// Date the completed dump, not its start. Nanoseconds order same-second
	// commits; randomness only avoids collisions with the other process.
	name := fileNamePrefix + time.Now().UTC().Format(dumpTimeLayout) + "-" + strings.TrimPrefix(filepath.Base(f.Name()), ".pgdump-") + dumpSuffix
	path := filepath.Join(r.dir, name)
	if err := os.Rename(f.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

// Hooks receive the committed absolute path in BACKUP_FILE and its basename
// in BACKUP_NAME. They may inherit remote-service credentials but never the
// application's database credentials. Neither their command nor output is logged.
func (r *Runner) syncRemote(ctx context.Context, path string) {
	if strings.TrimSpace(r.options.RemoteSyncCmd) == "" {
		return
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		log.Print("backup: WARNING remote sync could not resolve backup path; local dump retained")
		return
	}
	timeout := r.options.RemoteSyncTimeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := backupCommand(ctx, "/bin/sh", "-c", r.options.RemoteSyncCmd)
	cmd.Env = append(backupEnvironment(), "BACKUP_FILE="+absPath, "BACKUP_NAME="+filepath.Base(path))
	if err := cmd.Run(); err != nil {
		log.Printf("backup: WARNING %v; local dump retained", commandFailure(ctx, "remote sync", err))
		return
	}
	log.Print("backup: remote sync succeeded")
}

// Both supported deployment platforms (Linux and macOS) support process
// groups. Kill the entire hook group on timeout, including shell children.
func backupCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	return cmd
}

func commandFailure(ctx context.Context, operation string, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s stopped: %w", operation, ctx.Err())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("%s failed (exit code %d; output suppressed)", operation, exit.ExitCode())
	}
	return fmt.Errorf("%s could not start (check executable and permissions; details suppressed)", operation)
}

func backupEnvironment() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "PG") || strings.HasPrefix(key, "DB_") || key == "DATABASE_URL" || strings.HasPrefix(key, "BACKUP_") {
			continue
		}
		env = append(env, entry)
	}
	return env
}

func parseDumpFilename(name string) (time.Time, bool) {
	if !strings.HasPrefix(name, fileNamePrefix) || !strings.HasSuffix(name, dumpSuffix) {
		return time.Time{}, false
	}
	core := strings.TrimSuffix(strings.TrimPrefix(name, fileNamePrefix), dumpSuffix)
	if len(core) < len(fileTimeLayout) {
		return time.Time{}, false
	}
	// Both legacy second-resolution names and fractional commit timestamps are
	// accepted. Go's time parser accepts fractions after seconds with this layout.
	if offset := strings.IndexByte(core[len(fileTimeLayout):], '-'); offset >= 0 {
		separator := len(fileTimeLayout) + offset
		if len(core) == separator+1 {
			return time.Time{}, false
		}
		for _, c := range core[separator+1:] {
			if c < '0' || c > '9' {
				return time.Time{}, false
			}
		}
		core = core[:separator]
	}
	stamp, err := time.ParseInLocation(fileTimeLayout, core, time.UTC)
	return stamp, err == nil
}

// PruneDumps enforces both limits (0 disables that limit), keeping at least
// the newest dump. Historical JSON/tar archives and unrelated files are untouched.
func PruneDumps(dir string, now time.Time, days, count int) ([]string, error) {
	return pruneDumps(dir, now, days, count, "")
}

// Reserve a retention slot for the just-committed dump even if the clock moved
// backwards. Its random suffix must never determine whether it survives.
func pruneDumps(dir string, now time.Time, days, count int, protectedName string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []FileInfo
	modified := make(map[string]time.Time)
	protectedExists := false
	for _, e := range entries {
		stamp, ok := parseDumpFilename(e.Name())
		if ok && e.Type().IsRegular() {
			info, err := e.Info()
			if err != nil {
				return nil, err
			}
			modified[e.Name()] = info.ModTime()
			if e.Name() == protectedName {
				protectedExists = true
			}
			files = append(files, FileInfo{Name: e.Name(), CreatedAt: stamp})
		}
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].CreatedAt.Equal(files[j].CreatedAt) {
			// Legacy names lack subsecond precision; use filesystem precision.
			if !modified[files[i].Name].Equal(modified[files[j].Name]) {
				return modified[files[i].Name].After(modified[files[j].Name])
			}
			return files[i].Name > files[j].Name
		}
		return files[i].CreatedAt.After(files[j].CreatedAt)
	})
	var removed []string
	kept := 0
	if protectedExists {
		kept = 1
	}
	for i, f := range files {
		if protectedExists && f.Name == protectedName {
			continue
		}
		if !protectedExists && i == 0 {
			kept++
			continue
		}
		if (count > 0 && kept >= count) || (days > 0 && !f.CreatedAt.After(now.Add(-time.Duration(days)*24*time.Hour))) {
			if err := os.Remove(filepath.Join(dir, f.Name)); err != nil && !os.IsNotExist(err) {
				return removed, err
			}
			removed = append(removed, f.Name)
		} else {
			kept++
		}
	}
	return removed, nil
}
