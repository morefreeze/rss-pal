# reddit-explore-trial

## Overview
Database-free trial harness for Reddit Explore ingestion and candidate source validation. Fetches (or replays from local fixtures) top `week` and `month` listings for four hardcoded subreddits (`programming`, `MachineLearning`, `LocalLLaMA`, `artificial`), extracts external candidate URLs via `internal/explore`, optionally runs production RSS discovery and validation concurrently, and emits a structured JSON report.

## Interface
- CLI flags: `--min-score` (`int`, default `explore.DefaultRedditMinScore`) `[main.go:--min-score]`, `--input-dir` (`string`, default `""`, replay saved `<subreddit>-<period>.json` files) `[main.go:--input-dir]`, `--save-dir` (`string`, default `""`, persist raw listing JSON bodies) `[main.go:--save-dir]`, and `--validate` (`bool`, default `true`, enable RSS discovery and freshness/content validation) `[main.go:--validate]`.
- Entrypoint and report schema types: `main` `[main.go:main]`, `report` (`generated_at`, `min_score`, `limit_per_listing`, `listings`, `successful_listings`, `unique_qualified_posts`, `unique_external_posts`, `unique_external_hosts`, `sources`, `unique_valid_feeds`, `validation_enabled`) `[main.go:report]`, `listingResult` (`subreddit`, `period`, `endpoint`, `stats`, `error`) `[main.go:listingResult]`, and `sourceResult` (`url`, `feed_url`, `articles`, `error`) `[main.go:sourceResult]`.

## Invariants
- Rejects `--min-score < 1` with stderr message `"min-score must be positive"` and exit code `2` `[main.go:--min-score]`, `[main.go:main]`.
- Deduplicates qualified post IDs, external post IDs, candidate URLs, external hostnames, and valid discovered feed URLs across all overlapping `week` and `month` listings `[main.go:main]`.
- Candidate validation runs in a fixed pool of 4 worker goroutines using `explore.NewSourceFetcher().Fetch` in `explore.SourceFetchValidate` mode with synthetic `reddit_top` evidence `[main.go:main]`.
- `report.Sources` is deterministically sorted by `URL` ascending `[main.go:main]`.
- Never opens a database connection or creates feed subscriptions `[main.go:main]`.
- Exits with status `1` if any of the 8 subreddit/period listings fails (`SuccessfulListings != len(Listings)`) `[main.go:main]`.

## Side Effects
- Reads `<input-dir>/<subreddit>-<period>.json` via `os.ReadFile` when `--input-dir` is set `[main.go:--input-dir]`, `[main.go:main]`; creates `--save-dir` (`0700`) and writes raw listing JSON files (`0600`) when `--save-dir` is set `[main.go:--save-dir]`, `[main.go:main]`.
- Issues outbound HTTP requests via `explore.NewProviderClient("").Fetch` (unless `--input-dir` is set) and concurrent candidate validation requests via `explore.NewSourceFetcher().Fetch` (when `--validate` is true) `[main.go:main]`, `[main.go:--validate]`.
- Writes 2-space indented JSON `report` to `os.Stdout`, errors to `os.Stderr`, and exits `0`, `1`, or `2` `[main.go:main]`.

## Verification
- Run: `cd backend && go test ./cmd/reddit-explore-trial`
