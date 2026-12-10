# User Feedback Mechanism Design

* **Author:** morefreeze
* **Date:** 2026-12-10
* **Status:** Finalized (Goldfish Reviewed & Resolved)

## The Problem

RSS Pal has no user-facing channel to report bugs, propose features, or flag login/share-page issues. Existing `explore_feedback` records only algorithmic preference signals, and the lone "联系支持" text in `AccountAuthComplete.tsx` is non-interactive. Users experiencing broken feeds, summary errors, mobile layout glitches, or registration/login failures have no built-in way to reach the operator, attach screenshots, or check whether a reported issue was resolved.

## Overview

This design adds an end-to-end user feedback system supporting both logged-in users and anonymous visitors (`1B`), backed by PostgreSQL tables and an admin triage console at `/admin/feedback` (`2A`), with up to 3 image screenshots per submission and in-app status/reply visibility for logged-in users (`3A`). New submissions trigger an asynchronous Feishu notification that reuses all configured operations alert Feishu channels (`OPS_ALERT_FEISHU_APP_*` with `SQLFeishuTargetStore` and/or `OPS_ALERT_FEISHU_WEBHOOK_URL` / `OPS_ALERT_FEISHU_SECRET`) unless overridden by a dedicated `FEEDBACK_FEISHU_WEBHOOK_URL`.

```mermaid
flowchart LR
  User["Logged-in User"] -->|"POST /api/feedback (JWT + DB user rate limit)"| Nginx["Nginx (18m on feedback POST)"]
  Anon["Anonymous Visitor"] -->|"POST /api/public/feedback (DB IP/global limit + X-Captcha-Response)"| Nginx
  Nginx --> API["Go API Server"]
  API -->|"Tx (RLS / adminDB)"| PG[("PostgreSQL: user_feedback & attachments")]
  API -->|"Validated PNG/JPEG/WebP"| Disk[("<BackupDir>/feedback_attachments/<id>/")]
  API -.->|"Post-commit bounded async notify"| Feishu["Feishu Bot Webhook"]
  User -->|"GET /api/feedback (RLS scoped)"| API
  Admin["Admin (/admin/feedback)"] -->|"GET/PATCH/DELETE /api/admin/feedback (DB is_admin + adminDB)"| API
```

## Goals

- Logged-in users can open `FeedbackModal` from desktop `UserMenu`, mobile `MoreSheet` (via `MobileTabBar`), and `SettingsPage` (`#feedback` tab) without losing reading position.
- Anonymous visitors on public main-origin pages (`LandingPage`, `LoginPage`, `RegisterPage`, `PublicArticleReader` on main host, `AccountAuthComplete`) can submit feedback protected by the existing Tencent Captcha / Cloudflare Turnstile verifier and DB-backed rate limiting. On the short-share host (`r.morefreeze.top`), the footer "意见反馈" link redirects to `${MAIN_SITE_ORIGIN}/?feedback=1` (preserving `r.morefreeze.top`'s minimal API surface), and `LandingPage` auto-opens `FeedbackModal` when `?feedback=1` is present.
- Submissions support categories (`bug`, `feature`, `experience`, `other`), optional title (≤ 200 runes), required content (1–5000 trimmed runes), optional contact (≤ 200 runes), opt-in `page_url` & allowlisted `client_context`, and 0–3 screenshots (clipboard paste or file picker; PNG/JPEG/WebP, ≤ 5 MiB each).
- Logged-in users can view their submitted feedback history, authenticated screenshot thumbnails, current status (`open`, `in_progress`, `resolved`, `closed`), and public `admin_reply` under Settings → `意见反馈` (`#feedback`).
- Administrators can triage all feedback (logged-in and anonymous) at `/admin/feedback`: view status counters, filter by status/category/source/search, inspect environment context and screenshots, update status, write public `admin_reply` and private `admin_note`, and delete records (removing disk attachments).
- New submissions send a non-blocking, sanitized Feishu text notification post-commit using `OPS_ALERT_FEISHU_*` by default.

## Non-Goals

- Multi-turn user/admin reply threads or outbound email replies to users.
- Public/anonymous status tracking URLs or anonymous attachment downloads.
- Public issue tracker / community voting board.
- Adding `user_feedback` to `internal/backup` JSON subscription snapshots.

---

## Architecture & Exact Contracts

### 1. Database Schema & Migration (`backend/migrations/084_user_feedback.sql`)

Idempotent `BEGIN; ... COMMIT;` migration (matching `083_article_summary_history.sql`) registered at the end of `status-migrate` in `docker-compose.yml` line 134.

```sql
CREATE TABLE IF NOT EXISTS user_feedback (
    id SERIAL PRIMARY KEY,
    user_id INTEGER NULL REFERENCES users(id) ON DELETE SET NULL,
    category VARCHAR(32) NOT NULL CHECK (category IN ('bug', 'feature', 'experience', 'other')),
    title VARCHAR(200) NOT NULL DEFAULT '',
    content TEXT NOT NULL CHECK (char_length(content) BETWEEN 1 AND 5000),
    contact VARCHAR(200) NOT NULL DEFAULT '',
    page_url VARCHAR(500) NOT NULL DEFAULT '',
    client_context JSONB NOT NULL DEFAULT '{}'::jsonb,
    status VARCHAR(32) NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'in_progress', 'resolved', 'closed')),
    admin_reply TEXT NOT NULL DEFAULT '',
    admin_note TEXT NOT NULL DEFAULT '',
    replied_by INTEGER NULL REFERENCES users(id) ON DELETE SET NULL,
    replied_at TIMESTAMPTZ NULL,
    resolved_at TIMESTAMPTZ NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS user_feedback_attachments (
    id SERIAL PRIMARY KEY,
    feedback_id INTEGER NOT NULL REFERENCES user_feedback(id) ON DELETE CASCADE,
    user_id INTEGER NULL REFERENCES users(id) ON DELETE SET NULL,
    storage_key VARCHAR(128) NOT NULL,
    content_type VARCHAR(64) NOT NULL CHECK (content_type IN ('image/png', 'image/jpeg', 'image/webp')),
    size_bytes INTEGER NOT NULL CHECK (size_bytes > 0 AND size_bytes <= 5242880),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (feedback_id, storage_key)
);

CREATE INDEX IF NOT EXISTS idx_user_feedback_user_created
    ON user_feedback (user_id, created_at DESC, id DESC) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_user_feedback_created
    ON user_feedback (created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_user_feedback_attachments_feedback
    ON user_feedback_attachments (feedback_id, id);
```

- **RLS policies** (both tables `ENABLE` + `FORCE ROW LEVEL SECURITY`, idempotent via `DROP POLICY IF EXISTS`):
  - `user_feedback_user_isolation` on `user_feedback`:
    `USING (app_rls_bypass() OR user_id = app_current_user_id()) WITH CHECK (app_rls_bypass() OR user_id = app_current_user_id())`
  - `user_feedback_attachments_user_isolation` on `user_feedback_attachments`:
    `USING (app_rls_bypass() OR (user_id = app_current_user_id() AND EXISTS (SELECT 1 FROM user_feedback f WHERE f.id = feedback_id)))`
    `WITH CHECK (app_rls_bypass() OR (user_id = app_current_user_id() AND EXISTS (SELECT 1 FROM user_feedback f WHERE f.id = feedback_id)))`
  - Anonymous rows (`user_id IS NULL`) evaluate `NULL = <int>` -> UNKNOWN (falsy), so regular `rsspal_app` sessions can never read or attach to anonymous rows or other users' rows.
- **Least-privilege grants**: Inside `DO $$ BEGIN IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'rsspal_app') THEN ... END IF; END $$;`, grant **only `SELECT, INSERT`** on `user_feedback` and `user_feedback_attachments` (never `UPDATE, DELETE`, since mutations are admin-only via `adminDB`), plus `USAGE, SELECT` on both sequences.

### 2. Rate Limiting, Concurrency & Captcha Security

- **Upload concurrency guard**: Non-blocking 6-slot semaphore channel shared by `POST /api/feedback` and `POST /api/public/feedback`; if full, immediately return `429` with `Retry-After: 5` and `{"error": "当前提交人数较多，请稍后重试", "code": "rate_limited"}`.
- **Persistent DB-backed rate limits** (reusing existing `AuthRateLimitRepository` / `auth_rate_limits` and `authClientNetwork(c.ClientIP())` IPv6 `/64` masking):
  - `POST /api/public/feedback` (all checked **before** reading request body):
    - Per-network (checked before captcha): `5` requests / `15m` (`feedback:pub:net:<hashed_net>`)
    - Captcha verification (`X-Captcha-Response`)
    - Global public cap (charged only **after** captcha succeeds so unverified floods cannot exhaust it): `30` requests / `1h` (`feedback:pub:global`)
  - `POST /api/feedback` (checked after JWT auth, **before** parsing multipart body):
    - Per-user: `10` requests / `1h` (`feedback:user:<user_id>`)
  - Exceeding any limit returns `429` with `Retry-After` header and `{"error": "提交过于频繁，请稍后再试", "code": "rate_limited"}`.
- **Pre-body Captcha Verification on `POST /api/public/feedback`**:
  - Client sends captcha proof in HTTP header **`X-Captcha-Response`** (UTF-8 string ≤ 2048 bytes: for Turnstile, the widget token string; for Tencent Captcha, `JSON.stringify({ticket, randstr})`, identical to `Register`).
  - Server verifies `X-Captcha-Response` **before** calling `ParseMultipartForm` so unverified anonymous traffic cannot allocate multipart upload buffers in RAM.
  - Extend `TurnstileVerifier` (`backend/internal/api/turnstile.go`) with `VerifyAction(ctx, token, clientIP, expectedAction string) error`; keep `Verify(ctx, token, clientIP)` delegating to `"signup"`. Define `ActionVerifier` interface; anonymous feedback calls `VerifyAction(..., "feedback")` when supported, else `Verify(...)` (used by `TencentCaptchaVerifier`).
  - Export `NewRegistrationVerifier(cfg config.AuthConfig) RegistrationVerifier` in `backend/internal/api/auth.go` and share between `AuthHandler` and `FeedbackHandler`.
  - Error responses (fail closed):
    - Missing/invalid/rejected proof: `403` `{"error": "请重新完成人机验证", "code": "captcha_required"}`
    - Unconfigured/upstream error: `503` `{"error": "验证服务暂时不可用，请稍后重试", "code": "captcha_unavailable"}`

### 3. Attachment Validation, Atomic Storage & Serving

- **Nginx (`frontend/nginx.conf`, `deploy/nginx/rss-pal-tencent.conf`, `scripts/ensure_image_proxy_nginx.py`)**: Add narrow `location = /api/feedback` and `location = /api/public/feedback` blocks inside the `rss.morefreeze.top` server block (and ensure `ensure_image_proxy_nginx.py` patches private container `nginx.prod.conf` accordingly) with `client_max_body_size 18m;` and `proxy_read_timeout 60s;` (keeping the global `5m` limit intact).
- **Multipart-only submission** (handles 0–3 screenshots uniformly):
  - `http.MaxBytesReader(w, r.Body, 16<<20 + 512<<10)` (16.5 MiB hard cap -> `413` `{"error": "请求体过大，最多支持 3 张 5MB 以内截图", "code": "payload_too_large"}`).
  - Call `ParseMultipartForm(4 << 20)` and immediately `defer c.Request.MultipartForm.RemoveAll()` so `/tmp` spill files never leak.
- **Image validation (`backend/internal/feedback/storage.go`)**:
  - Max `3` parts under exact multipart field name **`attachments`** (`> 3` -> `400` `{"error": "最多上传 3 张截图", "code": "validation_error"}`).
  - Each file read up to `5<<20 + 1` bytes (`> 5 MiB` -> `413` `{"error": "单张截图不能超过 5MB", "code": "attachment_too_large"}`).
  - Never trust client `Content-Type` or filename. Verify magic bytes (`PNG`, `JPEG`, `WebP`) + `http.DetectContentType` against exact allowlist `image/png`, `image/jpeg`, `image/webp`. Reject SVG/HTML/GIF/PDF (`400` `{"error": "仅支持 PNG、JPEG、WebP 格式图片", "code": "invalid_attachment"}`).
  - Call `image.DecodeConfig` (using `image/png`, `image/jpeg`, `golang.org/x/image/webp`). Reject corrupt images or dimensions outside `1..10000` or total pixels `width * height > 25_000_000` (`400`, `code: "invalid_attachment"`).
  - Generate `storage_key` as `<32-char lowercase hex from crypto/rand>.<ext>` (`.png` / `.jpg` / `.webp`) matching `^[0-9a-f]{32}\.(png|jpg|webp)$`.
- **Disk budget cap**: Before writing attachments, check total bytes under `<cfg.Backup.Dir>/feedback_attachments/` (with a lightweight cached/walked check) does not exceed `512 MiB` (536,870,912 bytes); if exceeded, return `503` `{"error": "附件存储空间已满，请去掉截图后重试或联系管理员", "code": "storage_full"}`.
- **Transaction & Cleanup Atomicity**:
  - **Logged-in `POST /api/feedback`** (under `RLSTxMiddleware(db)`):
    1. Insert `user_feedback` and `user_feedback_attachments` rows via `repo.WithCtx(c)`.
    2. Register `afterRollback(c, func() { _ = feedback.RemoveFeedbackDir(baseDir, id) })` BEFORE writing files.
    3. Write validated files atomically (temp file + `os.Rename`) to `<baseDir>/feedback_attachments/<id>/<storage_key>`. On error, call `c.Error(err)` and return `500` (triggering `RLSTxMiddleware` rollback + `afterRollback` disk cleanup).
    4. Register `afterCommit(c, func() { notifier.NotifyAsync(item) })`.
    5. Return via `jsonAfterCommit(c, http.StatusCreated, userDTO)` so `201` is only sent after `tx.Commit()` succeeds.
  - **Anonymous `POST /api/public/feedback`** (root router, explicit 5s tx on `adminDB`):
    1. All rate-limit, captcha, input, and image validation completes BEFORE acquiring a DB connection.
    2. Open tx on `adminDB` with 5s timeout, insert `user_feedback` (`user_id = NULL`) + `user_feedback_attachments`, write files atomically, commit tx; on any error roll back tx and `os.RemoveAll` the feedback directory.
    3. Only after `tx.Commit()` succeeds, call `notifier.NotifyAsync(item)` and respond `201`.
- **Attachment Serving**:
  - Exclude `^/api/(admin/)?feedback/[0-9]+/attachments/[0-9]+$` in `backend/internal/api/compression.go` (`ResponseCompression`).
  - Set `Cache-Control: private, no-store` and `Vary: Authorization` pre-auth in `ArticleImageCacheControl()` (`article_images.go`) for `/api/feedback/*/attachments/*` and `/api/admin/feedback/*/attachments/*`.
  - Serving response headers: `Content-Type: <stored content_type>`, `X-Content-Type-Options: nosniff`, `Content-Security-Policy: default-src 'none'; sandbox`, `Cache-Control: private, no-store`, `Content-Disposition: inline; filename="feedback-<feedbackID>-<attachmentID>.<ext>"`.
  - Validate `storage_key` matches `^[0-9a-f]{32}\.(png|jpg|webp)$` before `filepath.Join`. Missing DB row or missing file on disk both return `404` `{"error": "附件不存在", "code": "not_found"}`.

### 4. Exact HTTP API Contract

All JSON responses use `snake_case`. Error responses always return `{"error": "<chinese message>", "code": "<machine_code>"}`.

#### Shared DTOs

- **`FeedbackAttachmentDTO`**:
  ```json
  {
    "id": 12,
    "content_type": "image/png",
    "size_bytes": 184320,
    "created_at": "2026-12-10T11:00:00Z"
  }
  ```
- **`UserFeedbackDTO`** (never contains `admin_note` or `replied_by`; `attachments` is always `[]` when empty, never `null`):
  ```json
  {
    "id": 42,
    "category": "bug",
    "title": "移动端目录遮挡",
    "content": "详细描述...",
    "contact": "",
    "page_url": "/articles/123",
    "status": "open",
    "admin_reply": "",
    "replied_at": null,
    "resolved_at": null,
    "created_at": "2026-12-10T11:00:00Z",
    "updated_at": "2026-12-10T11:00:00Z",
    "attachments": []
  }
  ```
- **`PublicFeedbackReceiptDTO`** (returned by `POST /api/public/feedback`, `201 Created`):
  ```json
  {
    "id": 43,
    "category": "bug",
    "status": "open",
    "attachment_count": 1,
    "created_at": "2026-12-10T11:00:00Z"
  }
  ```
- **`AdminFeedbackDTO`** (used in both list and detail):
  ```json
  {
    "id": 42,
    "user_id": 7,
    "username": "alice",
    "nickname": "Alice",
    "category": "bug",
    "title": "移动端目录遮挡",
    "content": "详细描述...",
    "contact": "alice@example.com",
    "page_url": "/articles/123",
    "client_context": {
      "viewport": "390x844",
      "user_agent": "Mozilla/5.0 ...",
      "language": "zh-CN",
      "platform": "iPhone",
      "theme": "dark"
    },
    "status": "open",
    "admin_reply": "",
    "admin_note": "",
    "replied_by": null,
    "replied_at": null,
    "resolved_at": null,
    "created_at": "2026-12-10T11:00:00Z",
    "updated_at": "2026-12-10T11:00:00Z",
    "attachments": []
  }
  ```
  (For anonymous feedback or deleted users: `user_id: null`, `username: ""`, `nickname: ""`.)

#### Input Validation Rules (`POST /api/feedback` & `POST /api/public/feedback`)

Multipart form fields:
- `category` (required): one of `bug`, `feature`, `experience`, `other` -> else `400` `validation_error`.
- `title` (optional): trimmed, `0..200` UTF-8 runes -> else `400` `validation_error`.
- `content` (required): trimmed, `1..5000` UTF-8 runes (whitespace-only rejected) -> else `400` `validation_error`.
- `contact` (optional): trimmed, `0..200` UTF-8 runes -> else `400` `validation_error`.
- `page_url` (optional): trimmed, `0..500` UTF-8 runes; if non-empty must start with `/` (not `//`) or `http://` or `https://` (rejects `javascript:`, `data:`, etc.) -> else `400` `validation_error`.
- `client_context` (optional): JSON object string ≤ `4096` bytes; unmarshaled into strict allowlisted struct (`viewport` ≤ 64 runes, `user_agent` ≤ 300 runes, `language` ≤ 32 runes, `platform` ≤ 64 runes, `theme` ≤ 32 runes, `app_version` ≤ 64 runes). Malformed/oversized JSON -> `400` `validation_error`. Empty string defaults to `{}`.
- `attachments` (optional, repeated 0..3 times): validated PNG/JPEG/WebP ≤ 5 MiB each.

#### Endpoint Matrix

| Method & Path | Auth / Guard | Request / Query | Response |
| --- | --- | --- | --- |
| `POST /api/public/feedback` | Public + Concurrency + DB IP/Global limit + `X-Captcha-Response` | `multipart/form-data` | `201` `PublicFeedbackReceiptDTO` |
| `POST /api/feedback` | JWT + `RLSTxMiddleware` + Concurrency + DB User limit | `multipart/form-data` | `201` `UserFeedbackDTO` |
| `GET /api/feedback` | JWT + `RLSTxMiddleware` | `?limit=20&offset=0` (default 20, max 50) | `200` `{"items": UserFeedbackDTO[], "total": int, "limit": int, "offset": int}` |
| `GET /api/feedback/:id/attachments/:attachment_id` | JWT + `RLSTxMiddleware` | — | `200` image bytes or `404` |
| `GET /api/admin/feedback` | JWT + DB `RequireAdmin` (`adminDB`) | `?status=&category=&source=all\|user\|anonymous&q=&limit=20&offset=0` (default 20, max 50; sort `created_at DESC, id DESC`; invalid filter values -> `400`) | `200` `{"items": AdminFeedbackDTO[], "total": int, "limit": int, "offset": int, "counts": {"open": int, "in_progress": int, "resolved": int, "closed": int, "total": int}}` (`counts` are global totals across all feedback; `q` ≤ 100 runes, escapes `\`, `%`, `_`, matches `title`/`content`/`contact`/`username`/`nickname` via `ILIKE` AND exact `id` if `q` is digits or `#<digits>`) |
| `GET /api/admin/feedback/:id` | JWT + DB `RequireAdmin` (`adminDB`) | — | `200` `AdminFeedbackDTO` or `404` |
| `PATCH /api/admin/feedback/:id` | JWT + DB `RequireAdmin` (`adminDB`) | JSON `{"status"?: string, "admin_reply"?: string, "admin_note"?: string}` (pointer fields: omitted = unchanged, `""` = clear; `admin_reply` & `admin_note` ≤ 5000 runes; all status transitions between the 4 statuses allowed) | `200` `AdminFeedbackDTO` or `400`/`404` |
| `DELETE /api/admin/feedback/:id` | JWT + DB `RequireAdmin` (`adminDB`) | — | `200` `{"deleted": true}` or `404` (deletes DB row then removes `<BackupDir>/feedback_attachments/<id>/` best-effort with error logging) |
| `GET /api/admin/feedback/:id/attachments/:attachment_id` | JWT + DB `RequireAdmin` (`adminDB`) | — | `200` image bytes or `404` |

**`PATCH /api/admin/feedback/:id` Timestamp Rules**:
- `admin_reply`: if field is present and its trimmed value differs from current `admin_reply`:
  - if new value is non-empty -> set `replied_by = adminUserID`, `replied_at = NOW()`.
  - if new value is empty (`""`) -> set `replied_by = NULL`, `replied_at = NULL`.
  - if unchanged -> preserve existing `replied_by` and `replied_at`.
- `status`:
  - transitioning into `resolved` or `closed` when `resolved_at IS NULL` -> set `resolved_at = NOW()`.
  - staying within `{resolved, closed}` (e.g. `resolved` -> `closed`) -> preserve existing `resolved_at`.
  - transitioning into `open` or `in_progress` -> clear `resolved_at = NULL`.
- Always update `updated_at = NOW()`.

### 5. Feishu Notification (Reusing Alert Robot)

- **`backend/internal/opsmonitor/feishu_app.go` & `notifications.go`**:
  - Extract `func (f *FeishuChannel) sendTextAt(ctx context.Context, text string, at time.Time) error` (preserving exact `at.Unix()` signing so `TestFeishuPayloadSignatureAndResponse` stays 100% deterministic).
  - `Send(ctx, n)` delegates to `f.sendTextAt(ctx, n.text(), n.At)`.
  - Add exported `func (f *FeishuChannel) SendText(ctx context.Context, text string) error` delegating to `f.sendTextAt(ctx, text, time.Now())`.
  - Export `ValidateFeishuWebhookURL(raw string) (string, error)` (HTTPS, non-empty host, no userinfo) and `NewFeishuAppChannelFromEnv(store FeishuTargetStore) (*FeishuAppChannel, string)` so both `alertChannelsWithTargetStore()` and the feedback notifier share identical validation and env parsing.
  - Export `func (f *FeishuAppChannel) SendResolvedText(ctx context.Context, text string) error` to resolve the dynamic `SQLFeishuTargetStore` target (or static env fallback) and deliver text.
- **Config & Notifier Routing (`backend/internal/config/config.go`, `backend/internal/feedback/notifier.go`, `.env.example`, `docker-compose.yml`)**:
  - `FEEDBACK_FEISHU_ENABLED` (default `true`): when `false`, notifications are disabled.
  - When `FEEDBACK_FEISHU_WEBHOOK_URL` is explicitly set (`FeishuDedicated = true`), notifications go **only** to that dedicated webhook (using `FEEDBACK_FEISHU_SECRET` only, never inheriting `OPS_ALERT_FEISHU_SECRET`).
  - Otherwise (default), the notifier assembles every valid ops alert Feishu channel: `OPS_ALERT_FEISHU_WEBHOOK_URL` (`FeishuChannel`) and/or `OPS_ALERT_FEISHU_APP_*` (`FeishuAppChannel` backed by `opsmonitor.NewSQLFeishuTargetStore(adminDB)`), logging only channel names at startup (never URLs or secrets).
  - Forward all three `FEEDBACK_FEISHU_*` variables in `docker-compose.yml` under `api.environment` (while `OPS_ALERT_FEISHU_*` is already forwarded via `x-monitoring-environment`).
- **Safety & Rate Protection (`backend/internal/feedback/notifier.go`, `redact.go`)**:
  - Non-blocking concurrency semaphore (`cap = 4`; full -> drop & log).
  - Local token/window cap (`20` messages / `10m`) so feedback spikes cannot rate-limit critical ops alerts sharing the same robot.
  - Sanitize all untrusted text before building message: replace `<` and `>` with full-width `＜` / `＞` (preventing `<at user_id="all">` mention injection), strip ASCII control chars (`\x00-\x1f` except `\n`), collapse newlines in single-line fields, and truncate `content` preview to 200 UTF-8 runes.
  - Redact share capability tokens (`/share/<token>` -> `/share/:token`, `/s/<code>` -> `/s/:code`) in `page_url` before DB persistence (`api/feedback.go`), before Feishu delivery (`feedback/notifier.go`), and in the frontend modal (`FeedbackModal.tsx`).

### 6. Frontend Integration & UX

- **CORS (`backend/cmd/server/main.go:207`)**: Add `PATCH` to `Access-Control-Allow-Methods`.
- **Icons & Titles**:
  - Add `feedback` (`MessageSquare` from `lucide-react`) to `frontend/src/components/UiIcon.tsx`.
  - Add `'/admin/feedback': '用户反馈'` to `STATIC_ROUTE_TITLES` in `frontend/src/utils/pageTitle.ts`.
- **Captcha (`frontend/src/components/RegistrationChallenge.tsx`)**:
  - Add optional `action?: string` prop (default `'signup'`) passed to `window.turnstile.render(..., { action })`.
- **API Client (`frontend/src/api/feedback.ts`)**:
  - `submitFeedback(formData)` uses `api.post('/feedback', formData, { timeout: 60000 })`.
  - `submitPublicFeedback(formData, captchaResponse)` uses bare `axios.post('/api/public/feedback', formData, { timeout: 60000, headers: { 'X-Captcha-Response': captchaResponse } })`.
  - `listMyFeedback`, `fetchFeedbackAttachmentBlob` (user/admin via `api.get(..., { responseType: 'blob' })`), `listAdminFeedback`, `getAdminFeedback`, `updateAdminFeedback`, `deleteAdminFeedback`.
- **`FeedbackModal` (`frontend/src/components/FeedbackModal.tsx` + `.css`)**:
  - Follows `ShareDialog` overlay/dialog styling (theme-aware CSS vars, bottom sheet on `≤ 640px`, Escape key & overlay click to close).
  - Category selector (`bug` / `feature` / `experience` / `other`), optional title, required content with rune counter (`0/5000`), screenshot uploader (`input[type=file]` + `onPaste` `Ctrl/Cmd+V`, max 3 files, client-side 5 MiB & MIME validation, preview thumbnails with remove + `URL.revokeObjectURL`), optional contact, opt-in environment checkbox (default checked; attaches `page_url` + `{viewport, user_agent, language, platform, theme}`).
  - Anonymous mode: fetches `getRegistrationConfig()`, shows `<RegistrationChallenge action="feedback" />` for Turnstile or invokes `verifyTencentCaptcha()` on submit for Tencent Captcha. If `!config.available`, displays clear unavailable notice and disables submit. On `403` `captcha_required`, resets Turnstile widget cleanly. Maps `429` to localized Chinese error.
  - Inline success state inside modal (with feedback `#id` confirmation) so public pages (no `<Toaster/>`) always show unmistakable feedback; logged-in mode also triggers `toast.success(...)`.
- **Entry Points**:
  - Desktop logged-in: `UserMenu` in `Layout.tsx` ("意见反馈" button opening `FeedbackModal`).
  - Mobile logged-in: `Layout.tsx` passes `onOpenFeedback` -> `MobileTabBar.tsx` -> `MoreSheet.tsx` (`action: 'logout' | 'feedback'`), mounting `FeedbackModal` inside `Layout.tsx` so closing `MoreSheet` does not unmount the modal.
  - Settings (`SettingsPage.tsx`): add `'feedback'` to `TabId`, `TABS` (label: `意见反馈`), and `readTabFromHash()`; renders `MyFeedbackSection` with "提交反馈" button, paginated list ("加载更多" when `items.length < total`), status/category badges, authenticated screenshot thumbnails (`FeedbackAttachmentImage`), and highlighted `管理员回复` block.
  - Public pages: `LandingPage.tsx` (footer button + `?feedback=1` auto-open), `LoginPage.tsx` (footer button), `RegisterPage.tsx` (footer button), `AccountAuthComplete.tsx` (wire "联系支持" to open `FeedbackModal` with `defaultCategory="bug"`), `PublicArticleReader.tsx` (main host opens `FeedbackModal`; short-share host `r.morefreeze.top` links to `${MAIN_SITE_ORIGIN}/?feedback=1`).
- **Admin Console (`AdminFeedbackPage.tsx` + `.css`, `AdminLayout.tsx`, `App.tsx`)**:
  - Route `/admin/feedback` + nav link "用户反馈" in `AdminLayout.tsx`.
  - Global status KPI cards (clickable to filter by status), filter bar (`status`, `category`, `source`, search `q`, refresh), paginated list + detail inspector (submitter info, contact, safe `page_url` link only if `http(s)://` or `/`, collapsible `client_context`, authenticated screenshot thumbnails with full-size lightbox, status select, `admin_reply` public reply box, `admin_note` internal note box, Save & Delete with confirm).

## Alternatives Considered

1. **Login-only feedback (`1A`)**: Rejected by author — excludes users stuck on broken login/register or public share pages.
2. **External GitHub Issues / webhook-only (`2B`)**: Rejected by author — non-technical users lack GitHub accounts, private feed screenshots should not be public, and no DB storage prevents in-app status tracking.
3. **Text-only V1 without screenshots (`3B`)**: Rejected by author — screenshots are critical for bug triage; `cfg.Backup.Dir` and authenticated image serving already exist.
4. **Separate mandatory Feishu webhook**: Rejected by author — reusing `OPS_ALERT_FEISHU_*` activates production notifications immediately with zero `.env` edits, while optional `FEEDBACK_FEISHU_*` overrides are still wired cleanly.

---

## Detailed Implementation Plan

### Workstream A — Backend & Infrastructure (Codex Worker 1, child worktree `codex/feedback-backend`)

1. `backend/migrations/084_user_feedback.sql` (new) — idempotent schema, indexes, RLS policies (including parent `EXISTS` on attachments), least-privilege `SELECT, INSERT` grants for `rsspal_app`.
2. `docker-compose.yml` (modify) — append `084_user_feedback.sql` to `status-migrate` command (line 134) and forward `FEEDBACK_FEISHU_ENABLED`, `FEEDBACK_FEISHU_WEBHOOK_URL`, `FEEDBACK_FEISHU_SECRET` in `api.environment`.
3. `.env.example` (modify) — document optional `FEEDBACK_FEISHU_*` env vars with fallback note.
4. `frontend/nginx.conf` (modify) — add `location = /api/feedback` and `location = /api/public/feedback` with `client_max_body_size 18m;` and `proxy_read_timeout 60s;` in the `rss.morefreeze.top` server block.
5. `backend/internal/config/config.go` (modify) — add `FeedbackConfig` with fallback to `OPS_ALERT_FEISHU_*` (secret falls back only if URL falls back).
6. `backend/internal/opsmonitor/notifications.go` & `notifications_test.go` (modify) — extract `sendTextAt(ctx, text, at)` + exported `SendText(ctx, text)` + exported `ValidateFeishuWebhookURL`; keep deterministic `Send` tests green and test `SendText`.
7. `backend/internal/api/turnstile.go` & `auth.go` (modify) — add `VerifyAction` + `ActionVerifier` on `TurnstileVerifier`, export `NewRegistrationVerifier(cfg.Auth)` in `auth.go`.
8. `backend/internal/api/compression.go` & `article_images.go` (modify) — exclude feedback attachment paths from gzip; apply pre-auth `Cache-Control: private, no-store` + `Vary: Authorization` to feedback attachment paths.
9. `backend/internal/model/feedback.go` (new) — models, DTOs (`UserFeedbackDTO`, `PublicFeedbackReceiptDTO`, `AdminFeedbackDTO`, `FeedbackAttachmentDTO`, `FeedbackStatusCounts`, `FeedbackClientContext`), valid enum helpers.
10. `backend/internal/feedback/storage.go` & `storage_test.go` (new) — magic-byte + `image.DecodeConfig` validation (PNG/JPEG/WebP, ≤ 5 MiB, `1..10000`, ≤ 25M pixels), disk budget check (512 MiB), atomic write + `RemoveFeedbackDir`.
11. `backend/internal/feedback/notifier.go` & `notifier_test.go` (new) — bounded non-blocking async Feishu notifier with rate cap (20/10m), `<`/`>` sanitization, rune truncation, URL validation.
12. `backend/internal/repository/feedback.go` (new) — `Querier + WithCtx` repository implementing user create/list/attachment and admin list/counts/get/update/delete/attachment with `ILIKE` escaping and numeric `#id` search.
13. `backend/internal/api/feedback.go` & `feedback_test.go` (new) — `FeedbackHandler` implementing all 9 endpoints with concurrency semaphore, DB-backed rate limits (`AuthRateLimitRepository`), pre-body `X-Captcha-Response` check, `afterRollback`/`afterCommit`/`jsonAfterCommit` lifecycle, DB real-time `RequireAdmin`, and comprehensive unit/HTTP tests.
14. `backend/cmd/server/main.go` (modify) — add `PATCH` to CORS `Access-Control-Allow-Methods`, wire `FeedbackRepository`/`FeedbackHandler`/notifier/routes.
15. `backend/internal/repository/rls_leak_test.go` & `backend/internal/api/rls_http_leak_test.go` (modify) — cover `user_feedback` and `user_feedback_attachments` (including hiding anonymous `user_id IS NULL` rows from regular users and verifying `rsspal_app` cannot UPDATE/DELETE).

### Workstream B — Frontend (Codex Worker 2, child worktree `codex/feedback-frontend`)

1. `frontend/src/api/feedback.ts` (new) — typed client matching exact API contracts above, `timeout: 60000` for multipart submissions, `X-Captcha-Response` header for public submissions, blob attachment fetchers.
2. `frontend/src/components/UiIcon.tsx` & `frontend/src/utils/pageTitle.ts` (modify) — add `feedback` (`MessageSquare`) icon and `/admin/feedback` route title.
3. `frontend/src/components/RegistrationChallenge.tsx` (modify) — add optional `action?: string` prop (default `'signup'`).
4. `frontend/src/components/FeedbackAttachmentImage.tsx` (new) — authenticated blob thumbnail & lightbox preview with `URL.revokeObjectURL` cleanup.
5. `frontend/src/components/FeedbackModal.tsx` & `FeedbackModal.css` (new) — shared logged-in & anonymous modal with clipboard paste + file picker (≤3 files, ≤5MB), opt-in context checkbox, captcha integration, inline success/error banners, mobile bottom sheet.
6. `frontend/src/components/Layout.tsx`, `MobileTabBar.tsx`, `MoreSheet.tsx` (modify) — add desktop `UserMenu` and mobile `MoreSheet` triggers opening `FeedbackModal` mounted in `Layout.tsx`.
7. `frontend/src/pages/SettingsPage.tsx` (modify) — add `'feedback'` tab (`意见反馈`) with `MyFeedbackSection` (list, status/category badges, thumbnails, admin replies, pagination, "提交反馈" CTA).
8. `frontend/src/pages/LandingPage.tsx`, `LoginPage.tsx`, `RegisterPage.tsx`, `AccountAuthComplete.tsx`, `frontend/src/components/PublicArticleReader.tsx` (modify) — wire public feedback entry points (with `r.morefreeze.top` linking to `${MAIN_SITE_ORIGIN}/?feedback=1` and `LandingPage` auto-opening on `?feedback=1`).
9. `frontend/src/components/AdminLayout.tsx`, `frontend/src/App.tsx`, `frontend/src/pages/AdminFeedbackPage.tsx` & `.css` (new/modify) — wire `/admin/feedback` console with global status cards, filters, detail view, attachment lightbox, status/reply/note editing, and delete.
10. `frontend/src/components/__tests__/FeedbackModal.test.tsx` & `frontend/src/pages/__tests__/AdminFeedbackPage.test.tsx` (new) — Vitest unit/component tests for all critical user and admin flows.

### Verification Plan

- Backend: `cd backend && go test ./...` (and DB-backed RLS tests if PostgreSQL test DB is reachable).
- Frontend: `cd frontend && npm run check && npm run build`.
- Independent Codex code review on merged diff against this spec.
- Merge into `master`, push `master`, wait for `.github/workflows/deploy-tencent.yml` to succeed on exact head commit, and verify `tencent-rss-pal:/opt/rss-pal` containers, migration 084, API health, and live frontend bundle.
