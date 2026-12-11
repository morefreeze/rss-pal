# Admin User Analytics Dashboard Design (`/admin/users`)

* **Author:** Antigravity (Coordinator)
* **Date:** 2026-12-11
* **Status:** Finalized (4-Lens Goldfish Reviewed: Design, Codebase Details, Zoom-Out, Implementation Readiness)

## The Problem

RSS Pal already provides SRE/operational monitoring (`/admin/monitoring` — queues, failure events, AI tokens, task budgets, anonymous short-window 1h–168h traffic/funnel) and user feedback triage (`/admin/feedback`), plus an offline SSH-based Python script (`growth-dashboard/`). However, there is no in-app web admin view to inspect **overall user scale, daily growth trends, active users (DAU/WAU/MAU), retention cohorts, user lifecycle milestones, identity composition, and a searchable user directory** directly inside the production admin console.

## Goals

1. Add a dedicated admin page at `/admin/users` (`用户数据` in `AdminLayout.tsx`, title `用户数据` in `pageTitle.ts`) restricted strictly to real-time DB-verified administrators.
2. Derive trustworthy, transparently-defined user analytics strictly from existing PostgreSQL tables with **zero schema migrations** and **zero new client tracking** so historical data is immediately visible upon deployment.
3. Support an `exclude_admins=true|false` toggle across both overview metrics and the user directory so early-stage scale, activity, and retention are not distorted by administrator dogfooding.
4. Expose two independent, read-only, pool-safe endpoints (`GET /api/admin/users/overview` and `GET /api/admin/users/list`) registered **before** `apiGroup.Use(userTaskBudget, userRLS)` in `backend/cmd/server/main.go`.
5. Reuse existing admin UI patterns (accessible CSS Flex bar charts from `AdminMonitoringPage.tsx`, `AccountProviderIcon.tsx`, `UiIcon.tsx`, and the 5-theme CSS variable tokens in `index.css`) with zero new frontend dependencies.

## Non-Goals

- Duplicating anonymous `site_page_views` or `funnel_events` charts already rendered on `/admin/monitoring` (link directly to `/admin/monitoring` instead).
- Adding a per-request `users.last_active_at` write column or an append-only `user_activity_days` table in v1 (can be considered in v2 if immutable historical retention is later needed).
- Account mutations (ban/delete/promote/password reset), CSV export, or exposing any sensitive PII (`password_hash`, `bookmarklet_token`, `account_identities.email`, `account_identities.subject`, `refresh_tokens.token_hash`, `mobile_push_subscriptions.endpoint/auth/p256dh`, or private feed/article contents).

---

## Architecture & Exact Contracts

### 1. Timezone & Sargable Timestamp Normalization

Existing tables mix naive `TIMESTAMP` (stored in Postgres session timezone) and `TIMESTAMPTZ`:

- **Naive `TIMESTAMP` columns**: `users.created_at` (nullable), `feeds.created_at` (nullable), `reading_progress.last_read_at` (nullable), `playback_progress.last_played_at` (nullable), `article_events.occurred_at`, `explore_article_events.occurred_at`, `refresh_tokens.created_at`, `refresh_tokens.last_used_at` (nullable).
- **`TIMESTAMPTZ` columns**: `reading_history.opened_at`.

**Exact Normalization Rules:**
1. Reporting timezone is fixed to `Asia/Shanghai` (Beijing Time, UTC+8).
2. Naive `TIMESTAMP` → `TIMESTAMPTZ`: `(col AT TIME ZONE current_setting('TIMEZONE'))`.
3. Beijing calendar date `YYYY-MM-DD`:
   - From `TIMESTAMP`: `((col AT TIME ZONE current_setting('TIMEZONE')) AT TIME ZONE 'Asia/Shanghai')::date`
   - From `TIMESTAMPTZ`: `(col AT TIME ZONE 'Asia/Shanghai')::date`
4. **Sargable lower-bound pushdown (required for performance on 1GB / 8MB `work_mem` Postgres)**:
   Compute exact Beijing midnight window floor in Go as UTC `time.Time` (`floorUTC`) and filter **before** timezone date casting in every branch:
   - `TIMESTAMPTZ` branch: `opened_at >= $floorUTC`
   - Naive `TIMESTAMP` branch: `col >= ($floorUTC::timestamptz AT TIME ZONE current_setting('TIMEZONE'))`
5. Never apply `AT TIME ZONE current_setting('TIMEZONE')` to a `TIMESTAMPTZ` column.
6. All API timestamp strings serialize in RFC3339 UTC; daily bucket keys are `YYYY-MM-DD` in `Asia/Shanghai`.

### 2. Active User Definition (7 High-Signal Sources, Zero Passive Exposure Noise)

A user is **active** on Beijing calendar day `D` (or has an activity timestamp `ts`) if they have at least one non-null record across any of these 7 active-intent sources:

1. `reading_history`: `user_id`, `opened_at` (`TIMESTAMPTZ`)
2. `reading_progress`: `user_id IS NOT NULL AND last_read_at IS NOT NULL`, `last_read_at` (`TIMESTAMP`)
3. `playback_progress`: `user_id IS NOT NULL AND last_played_at IS NOT NULL`, `last_played_at` (`TIMESTAMP`)
4. `article_events`: `event_type <> 'exposure'`, `occurred_at` (`TIMESTAMP`) — excludes passive feed-list exposures
5. `explore_article_events`: `event_type <> 'exposure'`, `occurred_at` (`TIMESTAMP`) — excludes passive explore impressions
6. `feeds`: `owner_id IS NOT NULL AND created_at IS NOT NULL AND COALESCE(feed_type, 'rss') NOT IN ('clip', 'oneoff_link_set')`, `created_at` (`TIMESTAMP`)
7. `refresh_tokens`: emit **both** `created_at` (always) AND `last_used_at` (when `last_used_at IS NOT NULL`) as two separate branches (`TIMESTAMP`) so token refreshes never erase the original login day.

**Known Lower-Bound Caveat (surfaced in UI Methodology Footer):** `reading_history.opened_at`, `reading_progress.last_read_at`, `playback_progress.last_played_at`, and `refresh_tokens.last_used_at` are updated in place on repeat actions, and `article_events` is pruned after 90 days. Historical daily active counts and cohort retention therefore represent a conservative lower bound.

### 3. Real Subscriptions, Onboarding & Nullable Column Guardrails

- **`users.is_admin`** is nullable (`003_user_system.sql`): ALWAYS use `COALESCE(u.is_admin, false)`.
- **Real personal feeds** (used in `subscribed_users`, `total_personal_feeds`, `active_personal_feeds`, `feed_count`, `active_feed_count`, and `segment=subscribed|no_feeds`):
  - `f.owner_id = u.id AND COALESCE(f.feed_type, 'rss') NOT IN ('clip', 'oneoff_link_set')`
  - Active personal feed: additionally `COALESCE(f.status, 'active') = 'active' AND COALESCE(f.is_active, true) = true` (matching `opsmonitor/service.go:202`).
- **Completed onboarding (`onboarded`)**: matches `NOT needs_nickname` (`repository/user.go:81,376-384`):
  ```sql
  NOT (
    COALESCE(u.nickname_setup_required, false)
    AND COALESCE(u.nickname, '') = ''
    AND u.nickname_prompted_at IS NULL
    AND NOT EXISTS (
      SELECT 1 FROM account_identities ai
      WHERE ai.user_id = u.id AND ai.provider = 'qq' AND COALESCE(ai.display_name, '') <> ''
    )
  )
  ```
- **User display name (`display_name`)**: `COALESCE(NULLIF(u.nickname, ''), qq.display_name, '')` where `qq` is `account_identities` with `provider = 'qq'`.
- **User `read_count` (directory)**: `COUNT(*)` from `reading_history WHERE user_id = u.id` (genuine article/explore opens since migration 073, unaffected by bulk `MarkAllRead` rows in `reading_progress`).
- **Invite code attribution (`invite_code_users`)**: `EXISTS (SELECT 1 FROM invite_codes ic WHERE ic.used_by = u.id)` (never raw `LEFT JOIN` to avoid duplicate rows).

### 4. Security, Pool Protection & Middleware Placement

- **Route Registration (`backend/cmd/server/main.go`)**: Register `/admin/users/overview` and `/admin/users/list` on `apiGroup` **BEFORE** `apiGroup.Use(userTaskBudget, userRLS)` (line 411, next to `/admin/monitoring` and `/admin/feedback`), so analytics queries never consume user task budgets or pin an idle `rsspal_app` RLS transaction.
- **Authorization**: Check `uid := getUserID(c); if uid <= 0` → `401 {"error": "unauthorized"}`. Then query `SELECT COALESCE(is_admin, false) FROM users WHERE id = $1` on `adminDB` (3s timeout). If `sql.ErrNoRows` or `!isAdmin` → `403 {"error": "admin only"}`. On DB error → `503 {"error": "用户数据暂时不可用"}`.
- **Headers**: Set `Cache-Control: no-store` and `Vary: Authorization` on all responses.
- **`adminDB` Pool Protection (`MaxOpenConns=10`)**:
  - `useranalytics.Service` maintains a short **15-second in-memory TTL cache** for `Overview` keyed by `(days, exclude_admins)` (bypassed when `refresh=true`? No—keep endpoint clean and simple; 15s TTL is short enough that manual clicks are fresh after 15s, or support optional `nocache`? Better: no extra query param needed, 15s TTL prevents burst storms while staying near-real-time; tests can pass `cacheTTL = 0` via option!).
  - Bounded non-blocking semaphores: max **2** concurrent DB queries for `Overview` and max **2** for `List`. When saturated, fail fast with `503 {"error": "用户数据查询繁忙，请稍后重试"}` instead of starving `TaskBudgetMiddleware`.
  - Every query runs inside `tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})` with `SET LOCAL statement_timeout = '7500ms'` (overview, Go timeout `8s`) or `'4500ms'` (list, Go timeout `5s`).
- **Zero PII Exposure**: Never select or serialize `password_hash`, `bookmarklet_token`, `account_identities.email`, `account_identities.subject`, `refresh_tokens.token_hash`, `mobile_push_subscriptions.endpoint/auth/p256dh`.

---

### 5. Exact HTTP API Contracts

#### 5.1 `GET /api/admin/users/overview`

Query parameters (empty string falls back to default):
- `days`: exact integer in `{7, 30, 90}`, default `30`. Invalid → `400 {"error": "days must be 7, 30, or 90"}`.
- `exclude_admins`: strict `"true"` or `"false"`, default `"false"`. Invalid → `400 {"error": "exclude_admins must be true or false"}`.

Exact Calendar Windows (`today` = current date in `Asia/Shanghai`):
- `new_today`: `reg_day = today`
- `new_yesterday`: `reg_day = today - 1`
- `new_7d`: `reg_day BETWEEN today - 6 AND today` (7 calendar days)
- `new_prev_7d`: `reg_day BETWEEN today - 13 AND today - 7` (disjoint prior 7 calendar days)
- `new_30d`: `reg_day BETWEEN today - 29 AND today` (30 calendar days)
- `dau`: active on `today`
- `wau`: active on any day in `[today - 6, today]`
- `mau`: active on any day in `[today - 29, today]`
- `daily_series`: exact length `days`, ascending from `today - (days - 1)` to `today`, zero-filled; `cumulative_users` = pre-window baseline (`reg_day < today - (days - 1)`) + running sum of `new_users` (final day's `cumulative_users == summary.scoped_users`).
- Activity CTE scan floor = `min(today - (days - 1), today - 37)` so `days=7` never truncates `MAU` or 30-day matured retention cohorts.
- **Matured Retention Cohorts (excludes incomplete `today` target day)**:
  - `d1_eligible`: scoped users with `reg_day BETWEEN today - 31 AND today - 2`; `d1_retained`: active on `reg_day + 1`.
  - `w1_eligible`: scoped users with `reg_day BETWEEN today - 37 AND today - 8`; `w1_retained`: active on any day in `[reg_day + 1, reg_day + 7]`.
  - `d7_eligible`: scoped users with `reg_day BETWEEN today - 37 AND today - 8`; `d7_retained`: active on `reg_day + 7`.

Response (`200 OK`, all slices initialized to `[]`, never `null`):
```json
{
  "generated_at": "2026-12-11T10:50:00Z",
  "timezone": "Asia/Shanghai",
  "days": 30,
  "exclude_admins": false,
  "summary": {
    "total_users": 128,
    "regular_users": 126,
    "admin_users": 2,
    "scoped_users": 128,
    "new_today": 5,
    "new_yesterday": 3,
    "new_7d": 24,
    "new_prev_7d": 18,
    "new_30d": 62,
    "dau": 19,
    "wau": 47,
    "mau": 82
  },
  "daily_series": [
    {
      "day": "2026-11-12",
      "new_users": 2,
      "cumulative_users": 68,
      "active_users": 14
    }
  ],
  "retention": {
    "cohort_window_days": 30,
    "d1_eligible": 58,
    "d1_retained": 18,
    "w1_eligible": 44,
    "w1_retained": 16,
    "d7_eligible": 44,
    "d7_retained": 9
  },
  "milestones": [
    { "key": "registered", "label": "累计注册", "users": 128 },
    { "key": "subscribed", "label": "已添加订阅源", "users": 74 },
    { "key": "reading", "label": "产生过阅读或播放", "users": 89 },
    { "key": "onboarded", "label": "完成资料引导", "users": 115 },
    { "key": "active_30d", "label": "近30天活跃", "users": 82 }
  ],
  "identity_breakdown": [
    { "provider": "email", "users": 45 },
    { "provider": "password_only", "users": 41 },
    { "provider": "qq", "users": 30 },
    { "provider": "github", "users": 12 }
  ],
  "adoption": {
    "total_personal_feeds": 612,
    "active_personal_feeds": 540,
    "invite_code_users": 15,
    "share_users": 11,
    "mobile_push_users": 9
  }
}
```
Notes:
- `summary.total_users`, `regular_users`, `admin_users` always reflect global account totals; `scoped_users` and all other fields respect `exclude_admins`.
- `milestones` are independent counts out of `scoped_users` (NOT strictly monotonic sequential subsets; frontend divides each milestone by `scoped_users`).
- `identity_breakdown` counts users per `account_identities.provider` (`email`, `qq`, `github`, `google`, `apple` — non-mutually-exclusive because one user may bind multiple providers) plus `password_only` (users with zero `account_identities` rows), omitting 0-count rows, ordered by `users DESC, provider ASC`.

#### 5.2 `GET /api/admin/users/list`

Query parameters (empty string falls back to default):
- `q`: optional search text, `strings.TrimSpace`. Must be valid UTF-8, contain no `\x00` or ASCII control chars (`< 0x20` or `0x7f`), and `utf8.RuneCountInString(q) <= 64` (invalid → `400 {"error": "invalid search query"}`).
  - Matches exact `u.id = $id` ONLY when `q` parses via `strconv.ParseInt(q, 10, 32)` with `id > 0` (overflowing digits fall back safely to text-only search).
  - Text match uses `ILIKE $pattern ESCAPE '\'` (escaping `\`, `%`, `_` in that order) against `u.username`, `u.nickname`, and linked QQ `account_identities.display_name`.
- `segment`: allowlisted in `{all, active_7d, inactive_30d, subscribed, no_feeds}`, default `all`. Invalid → `400 {"error": "invalid segment"}`.
  - `active_7d`: active on any day in `[today - 6, today]`.
  - `inactive_30d`: NOT active on any day in `[today - 29, today]` (includes users with `last_active_at IS NULL`).
  - `subscribed`: `>= 1` real personal feed (`feed_type NOT IN ('clip', 'oneoff_link_set')`).
  - `no_feeds`: `0` real personal feeds.
- `exclude_admins`: strict `"true"` or `"false"`, default `"false"`. Invalid → `400 {"error": "exclude_admins must be true or false"}`.
- `sort`: allowlisted in `{created_desc, last_active_desc, feeds_desc}`, default `created_desc`. Invalid → `400 {"error": "invalid sort"}`.
  - `created_desc`: `ORDER BY u.created_at DESC NULLS LAST, u.id DESC`
  - `last_active_desc`: `ORDER BY last_active_at DESC NULLS LAST, u.id DESC`
  - `feeds_desc`: `ORDER BY feed_count DESC, u.id DESC`
- `limit`: integer `1..50`, default `20`. Invalid → `400 {"error": "limit must be 1..50"}`.
- `offset`: integer `0..100000`, default `0`. Invalid → `400 {"error": "offset must be 0..100000"}`.

**Query Strategy for `/list` (Performance):**
- For `sort IN (created_desc, feeds_desc)`: filter + count + paginate `users` first (`LIMIT $limit OFFSET $offset`), then enrich ONLY the `<= 50` returned `user_id`s (`WHERE user_id = ANY($page_ids)`) for `last_active_at`, `providers`, `read_count`, `feed_count`, `active_feed_count`.
- For `sort = last_active_desc`: pre-aggregate `SELECT user_id, MAX(ts) FROM ... GROUP BY user_id` inside each of the 7 activity branches before `UNION ALL`, so outer `MAX(ts)` merges at most `7 * N_users` rows.

Response (`200 OK`, `items` and `providers` always `[]`, never `null`):
```json
{
  "total": 128,
  "limit": 20,
  "offset": 0,
  "items": [
    {
      "id": 42,
      "username": "alice",
      "display_name": "Alice",
      "is_admin": false,
      "providers": ["email", "qq"],
      "created_at": "2026-12-01T08:12:00Z",
      "last_active_at": "2026-12-11T09:45:00Z",
      "feed_count": 12,
      "active_feed_count": 10,
      "read_count": 64
    }
  ]
}
```
- `providers`: deduplicated and ordered deterministically (`email`, `qq`, `github`, `google`, `apple`, alphabetical fallback); `[]` for password-only accounts (frontend renders `纯密码`).
- `last_active_at`: RFC3339 UTC string or JSON `null` when user has zero activity records.

---

### 6. Frontend UX & Implementation Contract

1. **Routing, Navigation & Title**:
   - **Modify** `frontend/src/components/AdminLayout.tsx`: add `<NavLink to="/admin/users"><UiIcon name="user" /> 用户数据</NavLink>` as the first link in `#admin-sidebar-nav`.
   - **Modify** `frontend/src/App.tsx`: add `<Route path="users" element={<AdminUsersPage user={user} />} />` inside `<Route path="admin" ...>` (keep `<Route index element={<Navigate to="feed-catalog" replace />} />` intact).
   - **Modify** `frontend/src/utils/pageTitle.ts`: add `'/admin/users': '用户数据'` to `STATIC_ROUTE_TITLES`.
2. **API Client (`Create: frontend/src/api/adminUsers.ts`)**:
   - Export TypeScript interfaces matching Section 5 exactly + `getAdminUsersOverview(params, signal)` and `listAdminUsers(params, signal)` using `client.ts` axios instance.
3. **Page Component (`Create: frontend/src/pages/AdminUsersPage.tsx` + `AdminUsersPage.css`)**:
   - **Guard & Error Isolation**:
     - If `!user?.is_admin`, skip all fetches and render permission message (`仅管理员可访问用户数据`).
     - Overview and directory load independently with separate loading/error states, `AbortController`, and request-generation counters. On `403`, show explicit permission-denied message; on partial failure, display scoped retry banner without hiding the healthy panel.
     - Manual refresh button reloads both panels (no auto-polling).
   - **Header & Controls**: Title "用户数据总览", `generated_at` timestamp + `北京时间 (UTC+8)` badge, range tabs (`近 7 天` / `近 30 天` / `近 90 天`), checkbox `排除管理员`, `刷新` button, and subtle link `查看站外流量与转化漏斗 →` pointing to `/admin/monitoring`.
   - **Row 1 — 6 KPI Cards** (responsive grid: 3 cols desktop, 2 cols tablet, 1 col mobile):
     1. `累计用户`: `scoped_users`（副标：`全站 X · 普通 Y · 管理员 Z`）
     2. `今日新增`: `new_today`（副标：`昨日新增 X`）
     3. `近 7 天新增`: `new_7d`（副标：`较前 7 天 ±Z% · 近 30 天新增 Y`；当 `new_prev_7d === 0` 时，若 `new_7d === 0` 显示 `0%`，否则显示 `+${new_7d}（前7天为0）`，绝不出现 `NaN`/`Infinity`）
     4. `今日活跃 (DAU)`: `dau`（副标：`占当前范围 X%`，分母为 0 显示 `—`）
     5. `近 7 天活跃 (WAU)`: `wau`（副标：`占当前范围 X%`）
     6. `近 30 天活跃 (MAU)`: `mau`（副标：`黏性 DAU/MAU X%`）
   - **Row 2 — Daily Trend Chart (Accessible CSS Flex Bars)**:
     - Two-tab switcher: `每日新增` / `每日活跃 (DAU)`.
     - Window summary strip: 区间累计新增、日均新增、日均活跃、峰值日.
     - Follows `AdminMonitoringPage.tsx` `EventTrend` pattern: roving `tabIndex`, `ArrowLeft`/`ArrowRight`/`Escape`, `aria-label`, `aria-describedby` → `role="tooltip"` displaying `日期 / 每日新增 / 累计用户 / 每日活跃`.
     - Horizontal scroll container for 90-day mobile density + sparse X-axis date labels (start / mid / end) + collapsible `<details><summary>查看每日趋势明细</summary>` table.
   - **Row 3 — 2-Column Insights Grid** (collapses to 1 col on mobile):
     - Left: **留存与里程碑** — 3 retention cards (`次日留存 D1`, `7日内回访 W1`, `第7日留存 D7`, each showing `%` + `分子/分母`, `—` when `eligible === 0`, `样本较小` badge when `0 < eligible < 10`) + 5 independent **用户生命周期里程碑** horizontal bars (`% of scoped_users`).
     - Right: **账号结构与核心使用** — `identity_breakdown` bars (scaled by `scoped_users`, noting users may bind multiple identities, using `AccountProviderIcon` where applicable) + compact adoption stat grid (`个人订阅源总数` / `活跃订阅源` / `人均订阅源` / `邀请码注册` / `分享用户` / `移动推送用户`).
   - **Row 4 — User Directory**:
     - Search input (300ms debounce, placeholder `搜索用户名、昵称或 ID`) + 5 segment pills (`全部` / `近7天活跃` / `30天未活跃` / `已订阅` / `未订阅`) + 3-option sort select (`最新注册` / `最近活跃` / `订阅最多`). Changing any filter/search/sort/`exclude_admins` resets `offset = 0`.
     - Responsive `overflow-x: auto` table: ID、用户（`display_name` + `@username` + `管理员` badge）、登录方式（provider badges or `纯密码`）、注册时间、最近活跃（relative time + exact timestamp title, `暂无记录` when `null`）、订阅源（`active_feed_count / feed_count`）、阅读记录（`read_count`）.
     - Differentiated empty states (`暂无用户` vs `当前筛选条件下无匹配用户` + one-click reset) and pagination (`上一页` / `下一页`, `第 X–Y 条，共 Z 位用户`).
   - **Methodology Footer**: Compact collapsible/footnote explaining Beijing Time (`UTC+8`), the 7 active-user behavior tables (excluding passive exposures), matured retention cohorts, and conservative lower-bound semantics for in-place-updated timestamps.
   - **Styling**: Use existing 5-theme CSS variables (`--bg`, `--surface`, `--surface-hover`, `--fg`, `--fg-muted`, `--accent`, `--accent-soft`, `--accent-fg`, `--border`, `--danger-fg`).

---

## Detailed Implementation Plan

### Workstream A — Backend (Codex `gpt-6.1-sol` + `medium`, child worktree `admin-users-be`)
- **Create** `backend/internal/useranalytics/types.go` — DTO structs, validation constants, zero-slice helpers.
- **Create** `backend/internal/useranalytics/service.go` — `Service` with 15s overview TTL cache, 2-slot semaphores for overview & list, read-only tx + `statement_timeout`, sargable Beijing-time SQL queries, two-phase directory pagination.
- **Create** `backend/internal/useranalytics/service_test.go` — Real Postgres (`testdb.New`) tests covering: Beijing day-boundary (`15:59 UTC` vs `16:00 UTC`) across `TIMESTAMP` & `TIMESTAMPTZ`, `exclude_admins` + nullable `is_admin`, `article_events` / `explore_article_events` `exposure` exclusion, `refresh_tokens` dual timestamps (`created_at` + `last_used_at`), `feeds` `clip`/`oneoff_link_set` exclusion, matured D1/W1/D7 retention cohorts, QQ `display_name` onboarding + search, `last_active_at NULLS LAST`, `q` wildcard escaping & >`int32` numeric safety, and `days=7` non-truncation of MAU/retention.
- **Create** `backend/internal/api/admin_users.go` — `AdminUsersHandler` with real-time DB `requireAdmin`, `Cache-Control: no-store`, `Vary: Authorization`, strict param validation, `400`/`401`/`403`/`503` handling.
- **Create** `backend/internal/api/admin_users_test.go` — HTTP + `testdb.NewAsApp` RLS-verified tests covering: unauthenticated `401`, non-admin `403`, revoked-admin (stale admin JWT) `403`, admin `200` with `Cache-Control: no-store`, all `400` validation branches, and PII absence assertions on raw response JSON.
- **Modify** `backend/cmd/server/main.go` — Wire `useranalytics.NewService(adminDB)` and register `/admin/users/overview` + `/admin/users/list` on `apiGroup` **before** `apiGroup.Use(userTaskBudget, userRLS)`.

### Workstream B — Frontend (Super Relay `claude` `auto_model/alwaysday1` + `medium`, child worktree `admin-users-fe`)
- **Create** `frontend/src/api/adminUsers.ts` — Typed axios API client matching Section 5.
- **Create** `frontend/src/pages/AdminUsersPage.tsx` & `frontend/src/pages/AdminUsersPage.css` — Full responsive, 5-theme, accessible dashboard per Section 6.
- **Create** `frontend/src/pages/__tests__/AdminUsersPage.test.tsx` — Vitest + Testing Library unit tests covering: non-admin guard skips fetch, live `403` error display, range/`exclude_admins`/segment/sort/search query params & `offset=0` reset, zero-denominator & small-cohort & `last_active_at: null` formatting (no `NaN`/`Infinity`), partial failure isolation, and chart keyboard navigation (`ArrowRight`, `Escape`, `role="tooltip"`).
- **Modify** `frontend/src/components/AdminLayout.tsx` — Add `用户数据` nav link (`/admin/users`).
- **Modify** `frontend/src/App.tsx` — Add `<Route path="users" element={<AdminUsersPage user={user} />} />`.
- **Modify** `frontend/src/utils/pageTitle.ts` — Add `'/admin/users': '用户数据'`.
