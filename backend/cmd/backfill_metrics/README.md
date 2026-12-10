# backfill_metrics

## Overview
Minimal database backfill CLI that computes `word_count` and `reading_minutes` via `rss.ComputeMetrics` for all articles with non-empty `content` and `word_count = 0`, updating each row in PostgreSQL.

## Interface
- CLI flags: None (loads configuration solely through `config.Load()`) `[main.go:main]`.
- Entrypoint: `main` connects via `repository.NewBypassDB(&cfg.Database)`, queries matching rows, computes metrics via `rss.ComputeMetrics`, and executes per-row updates `[main.go:main]`.

## Invariants
- Idempotent selection targets only rows where `word_count = 0 AND content IS NOT NULL AND content != ''` so already-populated rows are skipped on re-run `[main.go:main]`.
- Checks `rows.Err()` after cursor iteration and fails fatally on cursor errors `[main.go:main]`.
- Per-row scan or `UPDATE` errors are logged and skipped without aborting the loop `[main.go:main]`.

## Side Effects
- Connects to PostgreSQL via `repository.NewBypassDB(&cfg.Database)` and streams `SELECT id, content FROM articles WHERE word_count = 0 AND content IS NOT NULL AND content != ''` `[main.go:main]`.
- Executes `UPDATE articles SET word_count = $1, reading_minutes = $2 WHERE id = $3` per scanned row while the `SELECT` cursor is open `[main.go:main]`.
- Logs progress every 100 updated rows and final totals to stderr via `log.Printf`; calls `log.Fatalf` on DB connection, query, or `rows.Err()` failures `[main.go:main]`.

## Verification
- Run: `cd backend && go test ./cmd/backfill_metrics`
