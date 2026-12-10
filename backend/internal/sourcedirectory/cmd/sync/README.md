# sync

## Overview
Standalone CLI utility (`package main`) invoked by `scripts/sync-source-directory.py` that reads raw upstream RSSHub route directory JSON from stdin, normalizes it with `sourcedirectory.Normalize`, and writes the normalized `sourcedirectory.Directory` JSON to stdout so checked-in snapshots and live refreshes share one normalization path.

## Interface
- Entrypoint: `main()` `[main.go:main]`.
- CLI flag: `-fetched-at` (`string`, RFC3339 upstream fetch timestamp, defaults to `time.Now().UTC().Format(time.RFC3339)`) `[main.go:main]`.

## Invariants
- `-fetched-at` must parse as `time.RFC3339` `[main.go:main]`.
- Input read from `os.Stdin` is capped at 20 MiB (`20 << 20`); larger payloads fail with `"directory exceeds 20 MiB"` `[main.go:main]`.
- Delegates all schema, field-whitelist, and URL sanitization invariants to `sourcedirectory.Normalize(data, timestamp)` `[main.go:main]`.

## Side Effects
- Parses CLI flags via `flag.Parse()` and reads wall-clock UTC time for the default `-fetched-at` value `[main.go:main]`.
- Reads up to `20 MiB + 1` bytes from `os.Stdin` and writes JSON output to `os.Stdout` `[main.go:main]`.
- Writes error messages to `os.Stderr` and terminates with `os.Exit(1)` on failure `[main.go:fail]`.

## Verification
- Run: `cd backend && go test ./internal/sourcedirectory/cmd/sync`
