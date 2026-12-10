# cmd

## Overview
Executable Go entrypoints (`package main`) for the RSS Pal backend, grouping the long-running HTTP API server (`server`) and background processing daemon (`worker`) alongside database maintenance/backfill utilities, backup migration tooling, content/Explore diagnostics, seeders, and LLM summary evaluation runners.

## Subdirectories & Boundaries
- `backfill_clip_dates`: [./backfill_clip_dates/README.md](./backfill_clip_dates/README.md) - Guarded preview/apply CLI for repairing missing `published_at` timestamps on scoped web clips and active share snapshots.
- `backfill_content`: [./backfill_content/README.md](./backfill_content/README.md) - Rate-limited CLI that re-fetches full markdown content and recomputes word count and reading time for existing articles.
- `backfill_image_dimensions`: [./backfill_image_dimensions/README.md](./backfill_image_dimensions/README.md) - Concurrent CLI that probes markdown image dimensions for recent articles and populates `articles.image_dimensions` JSONB.
- `backfill_metrics`: [./backfill_metrics/README.md](./backfill_metrics/README.md) - Minimal DB backfill CLI computing `word_count` and `reading_minutes` for articles with non-empty content and zero word count.
- `backup_migrate`: [./backup_migrate/README.md](./backup_migrate/README.md) - Filesystem-only utility migrating legacy `.json` / `.saved.json.gz` backup pairs into verified `.tar.gz` archives.
- `math_content_tool`: [./math_content_tool/README.md](./math_content_tool/README.md) - Stateless NDJSON stdin/stdout helper for fetching and converting RSS/HTML content during formula and math audits.
- `reddit-explore-trial`: [./reddit-explore-trial/README.md](./reddit-explore-trial/README.md) - Database-free trial harness for fetching/replaying Reddit top listings and validating discovered RSS feeds.
- `repair_explore_content`: [./repair_explore_content/README.md](./repair_explore_content/README.md) - Dry-run-by-default DB maintenance CLI normalizing legacy Explore cached content with mandatory fsynced JSONL backups on `--apply`.
- `seed`: [./seed/README.md](./seed/README.md) - Seeding CLI that HTTP-probes 12 curated feeds and idempotently inserts healthy entries into `feeds` as shared active feeds.
- `server`: [./server/README.md](./server/README.md) - Primary Gin HTTP API server binary (plus `--initialize-feed-catalog` seed check mode) wiring dual RLS/admin DB pools, auth, routes, proxies, streaming, and monitors.
- `summary-eval`: [./summary-eval/README.md](./summary-eval/README.md) - Database-free LLM summary evaluation runner supporting offline frozen-suite validation and bounded live generation/grading runs.
- `summary-eval-site`: [./summary-eval-site/README.md](./summary-eval-site/README.md) - Privilege-separating launcher that resolves active article AI routing over a read-only DB connection and invokes `summary-eval` with a scrubbed environment.
- `worker`: [./worker/README.md](./worker/README.md) - Background processing daemon (plus `--refresh-explore-once` mode) handling fair subscription polling, AI summaries/classification, transcripts, link-sets, PDF OCR, briefings, interests, and Explore cycles.
