# seed

## Overview
Database seeding CLI that HTTP-probes a hardcoded catalog of 12 curated feeds (from bestblogs.dev Issue #93, including RSS, YouTube, Substack, and RSSHub-routed WeChat/Xiaoyuzhou feeds) and idempotently inserts healthy feeds into PostgreSQL as shared active feeds (`owner_id = NULL`).

## Interface
- CLI flags: None `[main.go:main]`.
- Environment variables: `RSSHUB_BASE` optionally replaces the first `"http://rsshub:1200"` prefix in probed URLs without changing stored canonical URLs `[main.go:probeURL]`; database settings load via `config.Load()` `[main.go:main]`.
- Key symbols: `seedFeed` struct `[main.go:seedFeed]`, `seeds` catalog of 12 curated entries `[main.go:seeds]`, `probeURL` `[main.go:probeURL]`, `probe` `[main.go:probe]`, `report` JSON struct `[main.go:report]`, and `main` `[main.go:main]`.
- Stdout JSON schema: 2-space indented `[]report` array with fields `{url, title, http_status, probe_error?, is_broken, wrote_feeds}` `[main.go:report]`, `[main.go:main]`.

## Invariants
- Canonical URL preservation: `RSSHUB_BASE` rewrites only the HTTP probe URL; `s.URL` (preserving canonical `http://rsshub:1200`) is always written to the `feeds` table `[main.go:probeURL]`, `[main.go:main]`.
- Health probe guard: enforces a 10-second timeout on both `http.Client` and request context; marks any error or non-`2xx`/`3xx` status (`status < 200 || status >= 400`) as `IsBroken = true` and skips DB insertion `[main.go:probe]`, `[main.go:main]`.
- Idempotent shared insert: inserts with `fetch_interval_minutes = 60`, `owner_id = NULL`, `is_active = true`, and `ON CONFLICT ((COALESCE(owner_id, 0)), url) DO NOTHING` `[main.go:main]`.

## Side Effects
- Executes sequential outbound HTTP GET requests (`User-Agent: rss-pal-seed/1.0`) against all 12 seed URLs `[main.go:probe]`, `[main.go:main]`.
- Opens an RLS-bypassing PostgreSQL connection via `repository.NewBypassDB(&cfg.Database)` and executes `INSERT INTO feeds ... ON CONFLICT ... DO NOTHING` for each healthy seed `[main.go:main]`.
- Logs per-seed outcomes, insert errors, and summary totals to stderr via `log.Printf`; writes 2-space indented JSON `[]report` to `os.Stdout`; calls `log.Fatalf` only if opening the DB fails `[main.go:main]`.

## Verification
- Run: `cd backend && go test ./cmd/seed`
