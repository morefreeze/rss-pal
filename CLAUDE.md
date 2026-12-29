# CLAUDE.md

RSS Pal is a personal RSS reader with AI summaries and personalized recommendations. Go API (`backend/cmd/server`) + Go worker (`backend/cmd/worker`) + React/TypeScript SPA (`frontend`) + PostgreSQL 15, orchestrated by `docker-compose.yml` with an RSSHub sidecar. UI and AI prompts are in Chinese. Non-Claude harnesses read `AGENTS.md`, which indexes this file.

## Delivery workflow

For implementation changes, once development and the relevant full verification are complete, merge the feature branch into `master`, push `master`, and deploy to Tencent production unless the user explicitly opts out. Do not stop at an integration-choice prompt.

- A `master` push triggers `.github/workflows/deploy-tencent.yml`; wait for the workflow to finish and verify its exact head commit.
- Treat `tencent-rss-pal:/opt/rss-pal` as the production runtime and connect directly from the local machine unless the user explicitly requests another path.
- Verify the remote revision, running containers, local/public API health, and the public frontend bundle or affected UI as applicable before reporting completion.
- Preserve unrelated working-tree files, including untracked backup artifacts.

## Common commands

```bash
docker-compose up -d --build              # all services; logs -f api / worker
cd backend && go test ./...               # one package: go test ./internal/rss/...
cd frontend && npm install && npm run build   # npm run dev proxies /api to :8080
```

Full verification matrix (frontend, extension, status-monitor, growth-dashboard, scripts): `README.md#System Verification`.

## Non-negotiable invariants

- **RLS is load-bearing.** Per-user tables are `ENABLE + FORCE ROW LEVEL SECURITY`. JWT routes run inside `api.RLSTxMiddleware`'s per-request transaction (`app.user_id`); worker and CLI pools bypass via `repository.NewBypassDB`. Never touch a per-user table outside a request transaction (HTTP) or a bypass pool (worker/CLI). `article_shares` is the deliberate no-RLS exception: signed-token resolution must precede any user identity.
- **Personal AI keys never reach the backend.** They live in account-scoped browser storage (`frontend/src/lib/localAI.ts`), are sent only by explicit user actions with credentials omitted, and are never logged, exported, or restored. `/settings/ai` returns 410 and `user_ai_configs.api_key` is constrained to empty. Site-operated AI stays independent.
- **Feeds are private by default.** Every interactive feed creation, including admin, OPML import, and one-off link sets, sets `owner_id` to the authenticated user; admin status must never publish a feed. Only `owner_id IS NULL` rows are shared public sources. Subscribe by owner+URL and never reuse another user's feed. Article-share snapshots are independent of feed ownership.
- **Public share surface stays minimal.** `SHARE_SECRET` is ≥32 bytes and independent of `JWT_SECRET`; `SHORT_SHARE_ORIGIN` must equal `https://r.morefreeze.top`; all invalid, expired, revoked, and database-failure public cases return the same 404 with `no-store`; snapshots expose no ownership, feed URL, reader state, or tags.
- Auth is JWT HS256 (7-day). First run creates admin via `/api/auth/init`; further users register via invite codes or active share links, always with a server-verified captcha.
- Article dedupe is the `(feed_id, url)` unique constraint, scraped content is capped at 50,000 chars, and `expand_links=true` feeds materialize linked child articles (`parent_article_id`).
- Module path `github.com/bytedance/rss-pal` (Go 1.25); no ORM — handwritten SQL with positional parameters (`$1`, `$2`, ...).

## Where the detail lives

- Architecture (binaries, packages, frontend, RSSHub), migrations (`001`–`089`; `status-migrate` replays `037`–`089`), and key tables: `docs/operations/architecture.md`. System map and global invariants: `README.md#System Overview`.
- RLS how-to (new table/repository/endpoint/worker task/CLI, testing isolation, Phase 3 role switch): `docs/operations/multi-tenant-rls.md`; symbol-level anchors: `backend/internal/repository/README.md` and `backend/internal/api/README.md`.
- Article sharing contract: `docs/operations/article-sharing.md`.
- Environment variables: `docs/operations/environment-variables.md` and `.env.example` (105 keys).
- Admin operations monitoring (event allowlist, retention, queue and budget panels): `docs/superpowers/specs/2026-09-16-admin-operations-monitoring-design.md`.
- Personal AI (BYOK) operations: `docs/operations/local-user-ai.md`.
- Per-directory setup and tests: `backend/README.md`, `frontend/README.md`, `extension/README.md`, `status-monitor/README.md`, `growth-dashboard/README.md`, `scripts/README.md`.
- Context budget gate: `scripts/check-context-budget.py` (root `CLAUDE.md`/`AGENTS.md` hard limit 2,000 tok).
