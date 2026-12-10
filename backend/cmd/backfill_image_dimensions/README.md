# backfill_image_dimensions

## Overview
Concurrent maintenance CLI that scans recent articles whose `image_dimensions` JSONB column is `NULL` and whose markdown contains image syntax, probes intrinsic pixel dimensions via `internal/imgmeta`, and persists the `url -> [width, height]` map into `articles.image_dimensions`.

## Interface
- CLI flags: `--limit` (`int`, default `20`, max articles per run) `[main.go:--limit]`, `--days` (`int`, default `14`, recency window in days) `[main.go:--days]`, `--concurrency` (`int`, default `5`, concurrent image probes per article) `[main.go:--concurrency]`, and `--dry-run` (`bool`, default `false`, probe and log without DB writes) `[main.go:--dry-run]`.
- Key symbols: `main` orchestrates selection, probing, and persistence `[main.go:main]`; `mdImageRE` extracts markdown image URLs `[main.go:mdImageRE]`; `articleRow` holds queried rows `[main.go:articleRow]`; helpers `selectArticles` `[main.go:selectArticles]`, `extractImageURLs` `[main.go:extractImageURLs]`, `saveDimensions` `[main.go:saveDimensions]`, `updateJSON` `[main.go:updateJSON]`, and `truncate` `[main.go:truncate]`.

## Invariants
- Articles run sequentially while image probes per article are bounded by a buffered channel semaphore of size `--concurrency`, synchronized with `sync.WaitGroup` and a `sync.Mutex` protecting the `dims` map `[main.go:main]`, `[main.go:--concurrency]`.
- Each `prober.Probe` call is bounded by a 20-second `context.WithTimeout` `[main.go:main]`.
- `extractImageURLs` deduplicates URLs while preserving first-seen order `[main.go:extractImageURLs]`.
- Idempotent convergence: `selectArticles` targets only rows with `image_dimensions IS NULL`, `content LIKE '%![%'`, and `COALESCE(published_at, fetched_at) > NOW() - $1::interval` ordered by recency descending `[main.go:selectArticles]`; when all probes fail (`len(dims) == 0`), `saveDimensions` writes `"{}"` so the article is marked processed and not re-selected `[main.go:saveDimensions]`.
- Partial probe successes are retained and saved; articles with zero extracted image URLs are skipped without writing to the database `[main.go:main]`, `[main.go:saveDimensions]`.
- `--dry-run` still performs network image probing but skips `saveDimensions` `[main.go:--dry-run]`, `[main.go:main]`.

## Side Effects
- Opens an RLS-bypassing PostgreSQL connection via `repository.NewBypassDB(&cfg.Database)` and queries `articles` `[main.go:main]`, `[main.go:selectArticles]`.
- Spawns concurrent goroutines issuing outbound HTTP probes via `imgmeta.New().Probe` (including during `--dry-run`) `[main.go:main]`.
- Executes `UPDATE articles SET image_dimensions = $1::jsonb WHERE id = $2` for each article with extracted image URLs unless `--dry-run` is set `[main.go:saveDimensions]`, `[main.go:updateJSON]`.
- Logs probe results and errors to stderr via `log.Printf`, exiting fatally via `log.Fatalf` only on DB connect or initial selection failure `[main.go:main]`.

## Verification
- Run: `cd backend && go test ./cmd/backfill_image_dimensions`
