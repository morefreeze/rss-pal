# backup_migrate

## Overview
Filesystem-only migration CLI that converts legacy `rss-pal-backup-<ts>.json` (and optional paired `rss-pal-backup-<ts>.saved.json.gz`) backup files into the canonical `rss-pal-backup-<ts>.tar.gz` archive format, preserving timestamps and round-trip verifying each generated archive before removing legacy source files.

## Interface
- CLI flags: `--dir` (`string`, default `"/backups"`, target directory) `[main.go:--dir]`, `--dry-run` (`bool`, default `false`, list discovered legacy backups without writing or deleting) `[main.go:--dry-run]`, and `--keep` (`bool`, default `false`, retain legacy source files after successful migration) `[main.go:--keep]`.
- Filename pattern constants: `fileNamePrefix` (`"rss-pal-backup-"`), `jsonSuffix` (`".json"`), `savedSuffix` (`".saved.json.gz"`), `tarballSuffix` (`".tar.gz"`), and `fileTimeLayout` (`"20060102-150405"`) `[main.go:fileNamePrefix]`, `[main.go:jsonSuffix]`, `[main.go:savedSuffix]`, `[main.go:tarballSuffix]`, `[main.go:fileTimeLayout]`.
- Key types and functions: `item` struct `[main.go:item]`, `main` `[main.go:main]`, `scan` (discovers unmigrated legacy backups sorted lexicographically) `[main.go:scan]`, `parseStamp` (parses UTC timestamps) `[main.go:parseStamp]`, and `migrateOne` (writes, verifies, and cleans up one archive) `[main.go:migrateOne]`.

## Invariants
- No-overwrite and re-run safety: `scan` skips timestamps that already have a `.tar.gz` file, and `migrateOne` re-checks `os.Stat(targetPath)` and returns an error if the target archive already exists `[main.go:scan]`, `[main.go:migrateOne]`.
- Strict filename matching ignores directories, files without `fileNamePrefix`, and filenames whose timestamp fails `parseStamp` (`"20060102-150405"` UTC) `[main.go:scan]`, `[main.go:parseStamp]`.
- Canonical archive and timestamp preservation: solo legacy backups synthesize an empty `backup.SavedSnapshot` at `backup.SavedSnapshotVersion`; zero `CreatedAt` timestamps on loaded metadata or saved snapshots are restored from `it.stamp.UTC()` / `s.CreatedAt` so `backup.WriteFiles` produces the exact expected timestamped filename `[main.go:migrateOne]`.
- Verify-before-delete with rollback: `migrateOne` extracts the written tarball into a temporary directory (`rss-pal-migrate-verify-*`, always removed via `defer os.RemoveAll`) and reloads both metadata (`backup.Load`) and saved state (`backup.LoadSaved`); any verification failure deletes the newly written tarball (`os.Remove(targetPath)`) and preserves original source files `[main.go:migrateOne]`.
- Dry-run and retention guards: `--dry-run` exits before any writes or deletions; `--keep` preserves original files after verification; missing saved siblings during cleanup ignore `os.IsNotExist` `[main.go:--dry-run]`, `[main.go:--keep]`, `[main.go:main]`, `[main.go:migrateOne]`.
- Continues migrating remaining items after an individual failure and exits with status `1` if `failed > 0` `[main.go:main]`.

## Side Effects
- Reads directory entries (`os.ReadDir`), archive metadata (`backup.Load`), and optional saved snapshots (`backup.LoadSaved`) from `--dir` `[main.go:scan]`, `[main.go:migrateOne]`.
- Unless `--dry-run`, writes `rss-pal-backup-<ts>.tar.gz` via `backup.WriteFiles` and extracts verification copies into an OS temp directory via `backup.ExtractTarball` `[main.go:migrateOne]`.
- Deletes the temp verification directory on return, deletes `targetPath` on verification failure, and deletes original `.json` (and optional `.saved.json.gz`) files when `--keep` is false `[main.go:migrateOne]`.
- Logs discovery, per-item status, and totals to stderr via `log.Printf`; calls `log.Fatalf` on scan failure or `os.Exit(1)` when any item fails `[main.go:main]`.

## Verification
- Run: `cd backend && go test ./cmd/backup_migrate`
