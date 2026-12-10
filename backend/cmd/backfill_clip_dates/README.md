# backfill_clip_dates

## Overview
Operational CLI for repairing missing `published_at` timestamps on explicitly scoped web clips (bookmarklet-captured articles with `is_clip = true` and `published_at IS NULL`). By default it runs in read-only preview mode and emits one NDJSON status record per candidate to stdout; passing `--apply` performs guarded, per-article transactional updates to `articles` and active `article_shares` snapshots.

## Interface
- CLI flags: `--owner` (required positive `int`, default `0`) `[main.go:--owner]`, `--since` (required inclusive RFC3339 capture cutoff) `[main.go:--since]`, `--until` (exclusive RFC3339 capture cutoff, default current UTC time) `[main.go:--until]`, and `--apply` (`bool`, default `false`, enables DB writes) `[main.go:--apply]`.
- Entrypoint and helpers: `main` parses/validates flags, loads runtime config via `config.Load()`, connects via `repository.NewBypassDB`, queries candidates, fetches publication dates via `rss.NewContentFetcher().FetchPublicationDate`, and writes NDJSON `report` records to stdout `[main.go:main]`, `[main.go:report]`.
- Internal query and write helpers: `repairScope` and `candidate` structs `[main.go:repairScope]`, `[main.go:candidate]`, `selectCandidates` `[main.go:selectCandidates]`, and `applyDate` `[main.go:applyDate]`.
- NDJSON output statuses in `report.status`: `fetch_failed`, `no_verified_date`, `date_after_capture`, `preview`, `write_failed`, `updated`, and `skipped_changed_record` `[main.go:main]`, `[main.go:report]`.

## Invariants
- Fail-fast scope validation requires `--owner > 0`, RFC3339-valid `--since` and `--until`, and `until.After(since)`, normalizing both bounds to UTC `[main.go:main]`.
- Read-only by default: database mutations only execute when `--apply` is explicitly set `[main.go:--apply]`, `[main.go:main]`.
- Both candidate selection and update queries strictly scope to `feeds.owner_id = $1`, `feeds.url LIKE 'bookmarklet://user/%'`, `articles.is_clip`, `articles.published_at IS NULL`, and `fetched_at >= since AND fetched_at < until`, with the `UPDATE` additionally matching `articles.id` and `articles.url` `[main.go:selectCandidates]`, `[main.go:applyDate]`.
- Publication date verification checks `date == nil` (`no_verified_date`) and rejects any date more than 24 hours after `row.FetchedAt` (`date_after_capture`) in `main`, while `applyDate` (executed only when `--apply` is set) additionally rejects zero dates (`date.IsZero()`) alongside the `row.FetchedAt + 24h` upper bound `[main.go:main]`, `[main.go:applyDate]`.
- Each external `FetchPublicationDate` call is bounded by a 15-second context timeout `[main.go:main]`.
- Concurrent-modification / idempotency guard: if `UPDATE articles` affects 0 rows, `applyDate` returns without updating `article_shares` and `main` emits `skipped_changed_record` `[main.go:applyDate]`, `[main.go:main]`.
- Article and share snapshot updates execute atomically inside a single `db.BeginTx` transaction (`defer tx.Rollback()`), restricting `article_shares` updates to active unrevoked shares owned by `scope.Owner` whose `snapshot->>'published_at'` is `NULL` `[main.go:applyDate]`.
- Process exits fatally (`log.Fatalf`) at completion if any candidate ended in `fetch_failed` or `write_failed` `[main.go:main]`.

## Side Effects
- Opens and closes an RLS-bypassing PostgreSQL connection via `repository.NewBypassDB(&cfg.Database)` `[main.go:main]`.
- Executes `SELECT` across `articles` joined with `feeds` `[main.go:selectCandidates]` and sequential outbound HTTP fetches via `rss.NewContentFetcher().FetchPublicationDate` `[main.go:main]`.
- When `--apply` is set, commits per-article transactions updating `articles.published_at` (UTC) and setting `article_shares.snapshot['published_at']` via `jsonb_set` (RFC3339Nano UTC) `[main.go:applyDate]`.
- Writes NDJSON records to `os.Stdout` and fatal diagnostics to stderr via `log.Fatal` / `log.Fatalf` `[main.go:main]`.

## Verification
- Run: `cd backend && go test ./cmd/backfill_clip_dates`
