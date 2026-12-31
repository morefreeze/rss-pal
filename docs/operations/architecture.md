# rss-pal architecture and database reference

Detail sink for the root `CLAUDE.md` / `AGENTS.md`. The canonical system map,
subdirectory boundaries, global invariants and side effects live in
[`README.md#System Overview`](../../README.md) and [`backend/README.md`](../../backend/README.md);
this file keeps the runtime wiring facts an agent needs mid-change.

## Backend binaries

Two primary Go binaries share the `internal/` package:

- **`cmd/server`** — Gin HTTP API serving `/api/*` routes. JWT-based auth (`golang-jwt/jwt/v4` with HS256, 7-day expiry). Middleware extracts user from JWT in `Authorization: Bearer` header.
- **`cmd/worker`** — Background loop polling RSS feeds every 1 minute with concurrency limits (5 feeds, 3 content fetches, 2 AI summaries). Also runs: transcript backfill, summary backfill, article classification, link-set candidate detection, daily interest generation, and daily DB backups.

Additional binaries: `cmd/backfill_content`, `cmd/backfill_metrics`, `cmd/seed`, plus operational CLIs enumerated in [`backend/cmd/README.md`](../../backend/cmd/README.md).

Backend layering (no ORM, handwritten SQL with `$1, $2, ...` positional parameters):

`api/` (HTTP handlers) → `service/` (business logic) → `repository/` (SQL via `database/sql` + `lib/pq`) → `model/`

## Key backend packages

- **`internal/ai`** — Calls an OpenAI-compatible API. Code defaults: `CLAUDE_BASE_URL=https://api.anthropic.com`, `CLAUDE_MODEL=glm-5.3`; `.env.example` points the base URL at `https://api.openai.com/v1` instead. Generates brief/detailed summaries, extracts topics, produces interest analyses, classifies articles into categories, and generates weekly digests. Prompts are in Chinese.
- **`internal/rss`** — `Fetcher` parses RSS/Atom via `gofeed` with HTTP cache headers (ETag/If-Modified-Since). `ContentFetcher` scrapes full article content from URLs using `goquery`. Also handles video/media detection, link-set extraction, and HTML feed scraping.
- **`internal/transcript`** — Fetches video/audio transcripts from YouTube CC, Bilibili CC, and HTML page scraping. Returns combined text appended to article content.
- **`internal/backup`** — Scheduled daily PostgreSQL backup (pg_dump) with retention and restore. See [`docs/backup-operations.md`](../backup-operations.md).
- **`internal/service`** — Business logic for feed health scoring, link-set ranking, and summarizer orchestration.
- **`internal/config`** — All config from environment variables with sensible defaults (see [`docs/operations/environment-variables.md`](./environment-variables.md)).

## Frontend

- React 18 + React Router 6 + Vite. No state management library.
- Single API client at `src/api/client.ts` using axios with `withCredentials: true`.
- Markdown rendering via `react-markdown` + `remark-gfm` + `rehype-highlight` + `remark-math`/`rehype-katex`.
- Vite dev server proxies `/api` to `localhost:8080`. In production, nginx handles the proxy.
- Audio/video player with playback progress tracking (`src/player/PlayerContext.tsx`).

## RSSHub

- Docker Compose includes a `diygod/rsshub:chromium-bundled` sidecar for routes requiring browser-mode (e.g. Bilibili). Requires `BILIBILI_COOKIE` in `.env` for authenticated routes.
- Authenticated feed preview uses `rss.NewPublicFetcher`: user-controlled, discovered, and probed URLs use the DNS/redirect/rebinding-safe `httpx` client. Only supported-platform URLs safely derived onto the configured RSSHub origin use the trusted RSSHub client, whose redirects are confined to that exact canonical origin. Worker fetches retain `rss.NewFetcher` for trusted stored workflows.

## Database

PostgreSQL 15.

- **Migration head**: `backend/migrations/` holds 96 `.sql` files; the highest-numbered migration is `090_batch_feed_import.sql`. Five numbers are used twice (`046`, `047`, `048`, `083`, `084`), so the directory listing order — not the number alone — decides ordering. There is no single-file "head" to bump blindly; check `ls backend/migrations/` before adding a new script.
- **First start**: the Docker entrypoint (`/docker-entrypoint-initdb.d`) auto-runs migrations only on a fresh volume.
- **Existing volumes**: Compose's one-shot `status-migrate` service (`docker-compose.yml`) applies `037_service_heartbeats.sql` through `090_batch_feed_import.sql` in explicit order before `api` and `worker` start; both wait on `service_completed_successfully`. Any new migration must also be appended to that `command` list, otherwise existing deployments never see it.
- **Known gap**: `053_explore_retry_states.sql` exists on disk but is absent from the `status-migrate` command list; it is also non-idempotent on blind replay (see [`backend/migrations/README.md`](../../backend/migrations/README.md)), so verify its applied state instead of replaying it blindly.
- **Manual form**: `psql -U postgres -d rsspal -f backend/migrations/001_init.sql`.

Key tables: `users`, `feeds`, `articles`, `user_preferences`, `interest_topics`, `interest_categories`, `reading_progress`, `playback_progress`, `article_events`, `user_insights`, `user_tags`, `article_user_tags`, `saved_articles`, `feed_health_metrics`, `weekly_digests`, `article_shares`, `ai_templates`, `link_set_candidates`, and the subscription Explore tables.

Per-user tables are RLS-protected; see [`docs/operations/multi-tenant-rls.md`](./multi-tenant-rls.md) for the transaction model and the rules for adding tables, repositories, endpoints, worker tasks and CLIs.
