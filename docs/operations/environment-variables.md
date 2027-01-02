# Environment variables

Detail sink for the root `CLAUDE.md` / `AGENTS.md`. `.env.example` is the authoritative key
list (106 keys); this table covers the ones that change behaviour or break a deploy
when wrong. Code defaults come from `backend/internal/config/config.go`.

| Variable | Code default | Purpose |
|----------|--------------|---------|
| `SERVER_PORT` | `8080` | API server port |
| `DB_HOST/PORT/USER/PASSWORD/NAME` | `localhost:5432/postgres/postgres/rsspal` | PostgreSQL connection |
| `DB_SSLMODE` | `disable` | PostgreSQL SSL mode |
| `DB_ADMIN_USER/PASSWORD` | falls back to `DB_USER`/`DB_PASSWORD` | Privileged connection for backup/restore (`repository.NewAdminDB`); set after the Phase 3 `rsspal_app` switch |
| `CLAUDE_API_KEY` | (empty) | Required for AI summaries; accepts comma-separated keys |
| `CLAUDE_BASE_URL` | `https://api.anthropic.com` | OpenAI-compatible API base URL; `.env.example` ships `https://api.openai.com/v1` |
| `CLAUDE_MODEL` | `glm-5.3` | Chat model for summaries/classification/digests |
| `AI_FALLBACK_PROVIDER/BASE_URL/API_KEY/MODEL` | (empty) | Optional platform fallback provider; enable only together |
| `ADAPTION_API_KEY` | (empty) | Optional Adaption Labs priority channel; auto-disables on credit/quota exhaustion and falls back to default provider |
| `ADAPTION_BASE_URL` | `https://api.prod.adaptionlabs.ai/api/v1` | Optional override for Adaption Labs OpenAI-compatible base URL |
| `ADAPTION_MODEL` | `glm-5.3-flash` | Optional override for Adaption Labs model ID |
| `JWT_SECRET` | `rss-pal-default-secret-change-me` | JWT signing key (change in production; Compose requires it) |
| `SHARE_SECRET` | (empty; required by Compose) | Separate share-token signing key; minimum 32 bytes and never reuse `JWT_SECRET` |
| `SHORT_SHARE_ORIGIN` | (empty; required) | Must be exactly `https://r.morefreeze.top` |
| `AUTH_PASSWORD` | `admin` | Initial admin password |
| `AUTH_PUBLIC_REGISTRATION` | `false` | Allow invite-only vs open registration |
| `RSSHUB_BASE_URL` | `http://rsshub:1200` | RSSHub instance URL |
| `BACKUP_DIR` | `/backups` | Database backup directory |
| `BILIBILI_COOKIE` | (empty) | Bilibili auth cookie for RSSHub routes |
| `TASK_AI_AUTO_DAILY` | `1000` | Per-user daily cap for background `ai_auto` AI calls (UTC reset); a `task_budget_overrides` row written from `/admin/ai` wins over this default |
| `TASK_AI_AUTO_GLOBAL_DAILY` | `10000` | Global daily cap for background `ai_auto` AI calls (one unit per AI HTTP call, never tokens); a `task_budget_overrides` row written from `/admin/ai` wins over this default |
| `OPS_MONITOR_UNIT_PRICES`, `OPS_MONITOR_DAILY_COST_BUDGET` | (empty) | Optional cost estimates and daily budget for admin monitoring |
| `JINA_API_KEY` | (empty) | Jina API key (if used) |

Anything not listed here (OAuth/QQ/GitHub/Apple, captcha, SMTP/SES, Web Push, Umami/RUM,
`OPS_ALERT_*`, memory limits, …) is documented inline in `.env.example` and mirrored in
[`README.md#环境变量`](../../README.md) and [`docker-compose.yml`](../../docker-compose.yml).
