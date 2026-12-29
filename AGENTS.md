# AGENTS.md

RSS Pal: Go API (`backend/cmd/server`) + Go worker (`backend/cmd/worker`) + React/TypeScript SPA (`frontend`) + PostgreSQL 15 via `docker-compose.yml` with an RSSHub sidecar. Rules, invariants and detail pointers live once in [`CLAUDE.md`](./CLAUDE.md); read it first.

## Commands

```bash
docker-compose up -d --build    # all services
cd backend && go test ./...     # one package: ./internal/rss/...
cd frontend && npm run dev      # proxies /api; build with npm run build
```

Full verification matrix: [`README.md#System Verification`](./README.md). Per-directory setup: `backend`, `frontend`, `extension`, `status-monitor`, `growth-dashboard`, `scripts` READMEs.

## Hard constraints (`CLAUDE.md` is authoritative)

- Merge to `master`, push, and deploy to Tencent production after full verification unless opted out.
- Per-user tables use RLS: HTTP inside the request transaction, worker/CLI on a bypass pool, `article_shares` excepted.
- Personal AI keys stay in the browser, feeds stay owner-scoped, public share routes return one `no-store` 404.
