# rss-pal backend

## Overview

Go module (`go.mod`) containing the RSS Pal HTTP API server, background worker daemon, operational and evaluation CLIs, internal domain/repository/API/AI/Explore/extraction packages, ordered PostgreSQL SQL migrations, vendored Go dependencies (`third_party/`), and container build assets (`build_assets/`).

## Subdirectories & Boundaries

- `cmd`: [./cmd/README.md](./cmd/README.md) - 13 executable Go entrypoints including the Gin API server (`server`), background processing daemon (`worker`), database backfill/repair utilities, backup migration tool, seeders, diagnostics, and summary evaluation runners.
- `internal`: [./internal/README.md](./internal/README.md) - 32 private Go packages implementing HTTP handlers, dual RLS/admin PostgreSQL repositories, RSS/HTML/PDF/transcript extraction, AI summarization/routing/failover/usage/evaluation, Explore discovery/ranking, task budgets, backups, mobile push, YouTube relay, and operational monitoring.
- `migrations`: [./migrations/README.md](./migrations/README.md) - 91 ordered PostgreSQL DDL and data migrations (`001_init.sql` through `086_ai_content_filter_skip.sql`) defining tables, fail-closed RLS policies, `rsspal_app` role grants, triggers, trigram search function/indexes, and backfills.
- Non-contract vendored/asset directories: `third_party/` (vendored `github.com/mozillazg/go-pinyin` module referenced via `replace` in `go.mod` and copied in `Dockerfile`) and `build_assets/` (bundled `bgutil-ytdlp-pot-provider` plugin archive and license copied in `Dockerfile`).

## Verification

- Run unit and integration suite: `cd backend && go test ./...`

## Integration tests

Tests that need a real Postgres use the helper at
`internal/repository/testdb`. It creates a fresh schema per test, runs all
migrations under `backend/migrations/` into that schema, and drops the schema
on cleanup. Schemas are isolated via the connection's `search_path`, so tests
that run in parallel do not collide.

The helper reads the DB connection from `TEST_DB_URL`. If unset, it falls
back to `postgres://postgres:postgres@127.0.0.1:5432/rsspal_test?sslmode=disable`.
If no Postgres is reachable, the helper calls `t.Skipf` and the test is
skipped — it does not fail.

### Bootstrap (one-time)

Reuse the existing dev Postgres container instead of starting a second one
on port 5432. Per `docker-compose.yml`, after the Phase 3 RLS rollout
`DB_PASSWORD` belongs to the runtime `rsspal_app` role, while the `postgres`
superuser password lives in `.env` under `DB_ADMIN_PASSWORD` (falling back to
`DB_PASSWORD` only when `DB_ADMIN_PASSWORD` is unset).

```bash
docker-compose exec postgres psql -U postgres -c "CREATE DATABASE rsspal_test"
```

(Safe to re-run — ignore `already exists`.)

### Running tests

```bash
# Use DB_ADMIN_PASSWORD (or DB_PASSWORD if DB_ADMIN_PASSWORD is unset)
export TEST_DB_URL="postgres://postgres:<DB_ADMIN_PASSWORD>@127.0.0.1:5432/rsspal_test?sslmode=disable"
go test ./internal/repository/testdb/...
```
