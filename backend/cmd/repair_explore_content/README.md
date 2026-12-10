# repair_explore_content

## Overview
Database maintenance CLI that normalizes legacy Explore cached content and exact imported copies via `explore.RepairContent`. Runs in read-only dry-run mode by default; mutating mode (`--apply`) enforces creating a brand-new, fsynced JSONL backup file before modifying records.

## Interface
- CLI flags: `--apply` (`bool`, default `false`, apply repairs instead of dry-run) `[main.go:--apply]` and `--backup` (`string`, default `""`, path to a new JSONL backup file; required when `--apply` is true) `[main.go:--backup]`.
- Entrypoint and runner: `main` invokes `run` and fails fatally on error `[main.go:main]`; `run` parses flags, loads `config.Load()`, opens `repository.NewBypassDB`, configures optional backup writer, and executes `explore.RepairContent` `[main.go:run]`.

## Invariants
- Dry-run is the default (`--apply=false`), performing no database mutations or backup file creation `[main.go:--apply]`, `[main.go:run]`.
- When `--apply` is true, `--backup` must be non-empty (`"--apply requires --backup"`) and is opened with `os.O_WRONLY|os.O_CREATE|os.O_EXCL` at mode `0600`, guaranteeing existing files are never overwritten `[main.go:--backup]`, `[main.go:run]`.
- Backup durability: immediately `Sync()`s the parent directory of `--backup` on creation and calls `file.Sync()` after encoding every `explore.ContentRepairBackup` JSONL record `[main.go:run]`.
- Traps `os.Interrupt` and `syscall.SIGTERM` via `signal.NotifyContext` for cooperative cancellation `[main.go:run]`.

## Side Effects
- Connects to PostgreSQL via `repository.NewBypassDB(&cfg.Database)` and executes `explore.RepairContent` (read-only in dry-run, mutating when `--apply=true`) `[main.go:run]`.
- When `--apply=true`, creates `--backup` (`0600`), writes JSONL `explore.ContentRepairBackup` records, and fsyncs both the parent directory and the backup file `[main.go:run]`.
- Logs progress every 500 scanned records and final summary to stderr via `log.Printf`, calling `log.Fatal` (exit `1`) on error `[main.go:main]`, `[main.go:run]`.

## Verification
- Run: `cd backend && go test ./cmd/repair_explore_content`
