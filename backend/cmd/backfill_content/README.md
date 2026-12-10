# backfill_content

## Overview
Rate-limited maintenance CLI that re-fetches articles with existing non-empty `content` (across all feeds or a single `--feed-id`) via `rss.NewContentFetcher().FetchContent`, recomputes word count and reading time via `rss.ComputeMetrics`, and overwrites stored markdown content in PostgreSQL.

## Interface
- CLI flags: `--qps` (`float64`, default `1.0`, max requests per second) `[main.go:--qps]`, `--feed-id` (`int`, default `0`, restrict to a single feed when `> 0`) `[main.go:--feed-id]`, and `--dry-run` (`bool`, default `false`, fetch and log without DB writes) `[main.go:--dry-run]`.
- Entrypoint and helpers: `main` loads config via `config.Load()`, connects via `repository.NewBypassDB`, materializes selected articles into memory, paces fetches with a ticker, and writes updates via `repository.ArticleRepository.UpdateContent` `[main.go:main]`; `selectArticles` queries candidate `(id, url)` rows `[main.go:selectArticles]`.

## Invariants
- Sequential requests are paced by `time.NewTicker(time.Duration(float64(time.Second) / *qps))` (passing `--qps <= 0` will panic in `time.NewTicker`) `[main.go:main]`, `[main.go:--qps]`.
- Each `FetchContent` call is bounded by a 60-second `context.WithTimeout` `[main.go:main]`.
- Non-empty content guard: responses with `err != nil || md == ""` are recorded as failures and skipped so existing article content is never overwritten with an empty string `[main.go:main]`.
- Dry-run mode (`--dry-run`) still performs rate-limited network fetches, but skips `rss.ComputeMetrics` and `articleRepo.UpdateContent` `[main.go:--dry-run]`, `[main.go:main]`.
- Candidate query selects only rows where `content IS NOT NULL AND content != ''` (optionally filtered by `feed_id = $1`), ordered by `id` `[main.go:selectArticles]`.
- Per-article fetch and DB update failures increment the failure counter and continue without aborting the run (process exits 0 even with per-article failures) `[main.go:main]`.

## Side Effects
- Connects to PostgreSQL via `repository.NewBypassDB(&cfg.Database)` and reads candidate rows via `SELECT id, url FROM articles` `[main.go:main]`, `[main.go:selectArticles]`.
- Issues sequential outbound HTTP content fetches via `rss.NewContentFetcher().FetchContent` (including in `--dry-run`) `[main.go:main]`.
- Updates article `content`, `word_count`, and `reading_minutes` via `articleRepo.UpdateContent` unless `--dry-run` is set `[main.go:main]`.
- Logs per-article progress and summary counts to stderr via `log.Printf`, calling `log.Fatalf` on DB connect, query, or scan errors `[main.go:main]`.

## Verification
- Run: `cd backend && go test ./cmd/backfill_content`
