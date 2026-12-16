# Weekly Newsletter & Editorial Workbench Design

Date: 2026-12-16
Branch: `morefreeze/growth-100` (fast-forwarded to `master` `fbfddcbb`)
Status: Approved (Brainstorming decisions confirmed by user)

## 1. Product Goal & Confirmed Scope

Build a dedicated weekly Newsletter editorial workbench and public publication surface for RSS Pal covering **AI、科技、阅读**, combining:
- **HN Newsletter-style community ranking**: anonymous cross-user aggregation of likes, saves, deep reads, clicks, and subscriber counts deduplicated by canonical URL across public RSS/HTML subscriptions and public catalog/Explore sources (never exposing individual user identity, never pulling private clips/bookmarklets/extension notes or `editor_note`).
- **BestBlogs-style cold-start curation**: AI editorial pre-screening (0–100 score + 4 dimensions: 深度/实用/创新/主题匹配 + suggested section + 1-sentence reason + digest) + structured weekly sections (**卷首语 + 深度精讲 + AI 前沿 + 科技与工程 + 阅读与思考 + 开源与工具速览**, editable per issue) + manual URL submission.
- **Public web delivery & subscriber capture (V1)**:
  - Admin workbench at `/admin/newsletter` (behind DB-verified `RequireAdmin`).
  - Public archive `/newsletter`, public issue reader `/newsletter/:slug`, public RSS 2.0 feed `/newsletter/rss.xml`.
  - One-click export in Markdown, Email HTML, WeChat rich HTML, and Social bullets.
  - Public email subscriber capture form (`newsletter_subscribers` table with unsubscribe token, ready for future email blast).

## 2. Database Schema (`backend/migrations/088_newsletter_workbench.sql`)

Idempotent migration appended to `docker-compose.yml` `status-migrate`. All 4 tables enable `ENABLE ROW LEVEL SECURITY` + `FORCE ROW LEVEL SECURITY` with admin-bypass-only policy (`USING (app_rls_bypass()) WITH CHECK (app_rls_bypass())`), matching `087_task_budget_overrides.sql`.

### 2.1 `newsletter_issues`
- `id SERIAL PRIMARY KEY`
- `issue_number INT NOT NULL UNIQUE`
- `slug VARCHAR(120) NOT NULL UNIQUE`
- `title VARCHAR(300) NOT NULL`
- `subtitle VARCHAR(500) NOT NULL DEFAULT ''`
- `editorial TEXT NOT NULL DEFAULT ''`
- `sections_json JSONB NOT NULL DEFAULT '[]'::jsonb` — array of `{ "key": string, "title": string, "description": string, "sort_order": int }`
- `period_start TIMESTAMPTZ NOT NULL`
- `period_end TIMESTAMPTZ NOT NULL`
- `status VARCHAR(32) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'archived'))`
- `published_at TIMESTAMPTZ`
- `created_by INT REFERENCES users(id) ON DELETE SET NULL`
- `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
- `updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`

### 2.2 `newsletter_items`
- `id SERIAL PRIMARY KEY`
- `issue_id INT NOT NULL REFERENCES newsletter_issues(id) ON DELETE CASCADE`
- `section_key VARCHAR(64) NOT NULL DEFAULT 'ai'`
- `sort_order INT NOT NULL DEFAULT 0`
- `normalized_url VARCHAR(2048) NOT NULL`
- `url VARCHAR(2048) NOT NULL`
- `title VARCHAR(500) NOT NULL`
- `source_name VARCHAR(255) NOT NULL DEFAULT ''`
- `author VARCHAR(255) NOT NULL DEFAULT ''`
- `published_at TIMESTAMPTZ`
- `summary TEXT NOT NULL DEFAULT ''`
- `editor_comment TEXT NOT NULL DEFAULT ''`
- `tags TEXT[] NOT NULL DEFAULT '{}'`
- `ai_score INT NOT NULL DEFAULT 0`
- `community_score DOUBLE PRECISION NOT NULL DEFAULT 0`
- `like_count INT NOT NULL DEFAULT 0`
- `save_count INT NOT NULL DEFAULT 0`
- `reader_count INT NOT NULL DEFAULT 0`
- `source_origin VARCHAR(32) NOT NULL DEFAULT 'rss'` (`rss`, `explore`, `manual`)
- `article_id INT` (admin internal reference only; omitted from public DTO)
- `created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
- `updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
- `UNIQUE (issue_id, normalized_url)`

### 2.3 `newsletter_candidate_states`
- `normalized_url VARCHAR(2048) PRIMARY KEY`
- `url VARCHAR(2048) NOT NULL`
- `title VARCHAR(500) NOT NULL DEFAULT ''`
- `source_name VARCHAR(255) NOT NULL DEFAULT ''`
- `status VARCHAR(32) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'shortlisted', 'skipped', 'deferred', 'published'))`
- `ai_score INT`
- `ai_dimensions JSONB` (`{"depth":0,"practicality":0,"novelty":0,"relevance":0}`)
- `ai_section VARCHAR(64) NOT NULL DEFAULT ''`
- `ai_reason TEXT NOT NULL DEFAULT ''`
- `ai_summary TEXT NOT NULL DEFAULT ''`
- `ai_scored_at TIMESTAMPTZ`
- `manual_note TEXT NOT NULL DEFAULT ''`
- `updated_by INT REFERENCES users(id) ON DELETE SET NULL`
- `updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`

### 2.4 `newsletter_subscribers`
- `id SERIAL PRIMARY KEY`
- `email VARCHAR(320) NOT NULL`
- `normalized_email VARCHAR(320) NOT NULL UNIQUE`
- `status VARCHAR(32) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'unsubscribed'))`
- `source VARCHAR(64) NOT NULL DEFAULT 'web'`
- `unsubscribe_token VARCHAR(64) NOT NULL UNIQUE`
- `subscribed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()`
- `unsubscribed_at TIMESTAMPTZ`

## 3. Default Sections (BestBlogs-inspired)

```json
[
  {"key": "deep_dive", "title": "深度精讲", "description": "本期最值得精读的 3–5 篇标杆长文与访谈", "sort_order": 0},
  {"key": "ai", "title": "AI 前沿", "description": "大模型、Agent 工程、AI 产品与应用实践", "sort_order": 1},
  {"key": "tech", "title": "科技与工程", "description": "软件架构、开发体验、商业科技与行业观察", "sort_order": 2},
  {"key": "reading", "title": "阅读与思考", "description": "深度长文、书评、思维方法与高密度播客", "sort_order": 3},
  {"key": "tools", "title": "开源与工具速览", "description": "值得试用的开源项目、效率工具与简讯", "sort_order": 4}
]
```

## 4. Dual-Engine Candidate Aggregation & Scoring

Package: `backend/internal/newsletter/`

1. **Public RSS Pool (`articles` + `feeds` + `user_preferences` + `article_events`)**:
   - Filter: `a.is_clip = FALSE`, `f.feed_type IN ('rss', 'html')`, `f.url ~* '^https?://'`, `a.url ~* '^https?://'`, `COALESCE(a.published_at, a.fetched_at) BETWEEN $1 AND $2`.
   - Never select `editor_note` or individual `user_id`s in API responses.
   - Aggregate per `article_id` via SQL subqueries/CTEs: `like_users`, `save_users`, `dislike_users`, `completed_listen_users`, `deep_read_users` (`read_duration >= 120s`), `click_users`, `engaged_users`.
   - Deduplicate across user-owned feeds in Go using `util.NormalizeURL(rawURL)`: sum distinct-user signal counts per canonical URL, track `subscriber_count` (distinct feed owners who received this URL), pick the richest title/summary/source_name/content excerpt.
2. **Public Catalog / Explore Pool (`explore_articles` + `recommended_feeds` + `explore_article_states`)**:
   - Filter: `rf.validation_status = 'valid' AND rf.is_broken = FALSE`, `COALESCE(ea.published_at, ea.fetched_at) BETWEEN $1 AND $2`.
   - Merge into the same canonical URL map (marking `source_origin = 'explore'` if not already in `rss`; adding `explore_article_states.saved` counts to `save_count`, and keeping `health_score`).
3. **Manual Candidates**:
   - Rows in `newsletter_candidate_states` whose `normalized_url` was manually added (or whose `status IN ('shortlisted', 'deferred')`) are also surfaced when matching filters.
4. **Scoring Formulas**:
   - **HN Community Score**:
     `raw = like_count*5 + save_count*4 + completed_listen*3 + deep_readers*2 + click_users*0.5 - dislike_count*6 + unique_engaged_users*2`
     If `raw <= 0`, `community_score = 0`; else `community_score = round(raw / pow(age_hours/24 + 2, 0.8), 2)`.
   - **Cold-start Heuristic Score (0–100)** (used before AI scoring):
     Base from `min(40, subscriber_count*6)` + `health_score*20` + `category_bonus` (AI/科技/阅读 categories get +20) + `summary_bonus` (+10 if summary exists) + `min(25, community_score*2)`.
   - **Combined Score (0–100)**:
     - If `ai_score != nil`: `round(0.55*float64(*ai_score) + 0.45*min(100, community_score*4 + float64(min(subscriber_count*3, 15))))`
     - Else: `round(0.6*heuristic_score + 0.4*min(100, community_score*5))`
   - **Auto Section Hint** (before AI scoring):
     - `ai`, `ai_eng` -> `ai`
     - `cn_tech`, `enterprise`, `business` -> `tech`
     - `blog`, `podcast`, `youtube`, `news`, `health` -> `reading`
5. **BestBlogs-style AI Editorial Scoring**:
   - Uses existing `ai.Summarizer` (via a dedicated method or adapter using small/fast model routing, compact input: title + source + summary or first 1500 runes of content).
   - Bounded to max 15 candidates per request, concurrency 3.
   - Strict JSON output `{score, dimensions:{depth,practicality,novelty,relevance}, suggested_section, reason, summary}` persisted into `newsletter_candidate_states`.
6. **Manual URL Submission**:
   - Validates `http(s)://` URL; uses SSRF-safe `httpx` / `rss.NewPublicFetcher` / `ContentFetcher` to optionally fetch page `<title>` and meta description/excerpt; allows admin-provided title/source/summary override so paywalled/offline URLs always succeed.

## 5. HTTP API Contract

### 5.1 Admin Routes (`/api/admin/newsletter/*`, JWT + `RequireAdmin` DB check + `Cache-Control: no-store`)

- `GET /api/admin/newsletter/candidates`
  - Query: `days` (default 7, 1..90) or `period_start`/`period_end` (RFC3339), `sort` (`combined`|`community`|`ai`|`subscribers`|`recent`), `section` (`all`|`deep_dive`|`ai`|`tech`|`reading`|`tools`), `source_origin` (`all`|`rss`|`explore`|`manual`), `status` (`active`|`all`|`pending`|`shortlisted`|`deferred`|`skipped`|`published`), `min_community` (bool), `q` (search string), `issue_id` (optional int to annotate `in_issue`), `limit` (default 50, max 200), `offset`.
  - Response: `{ "candidates": CandidateDTO[], "total": int, "stats": { "total_candidates": int, "with_community_signals": int, "ai_scored": int, "shortlisted": int, "rss_count": int, "explore_count": int }, "period_start": string, "period_end": string }`
- `POST /api/admin/newsletter/candidates/ai-score`
  - Body: `{ "urls": string[], "limit": int, "days": int, "period_start": string, "period_end": string }` (if `urls` empty, scores top `limit` (default 10, max 15) unscored candidates in window).
  - Response: `{ "scored": int, "failed": int, "results": CandidateAIResult[] }`
- `PATCH /api/admin/newsletter/candidates/state`
  - Body: `{ "url": string, "title": string, "source_name": string, "status": "pending"|"shortlisted"|"skipped"|"deferred", "manual_note": string }`
  - Response: `{ "state": CandidateStateDTO }`
- `POST /api/admin/newsletter/candidates/manual`
  - Body: `{ "url": string, "title": string, "source_name": string, "summary": string, "section_key": string, "issue_id": int }`
  - Fetches metadata safely if `title` empty; upserts `newsletter_candidate_states` (`shortlisted`); if `issue_id > 0`, also adds to `newsletter_items`.
  - Response: `{ "candidate": CandidateDTO, "item": IssueItemDTO | null }`
- `GET /api/admin/newsletter/issues` -> `{ "issues": IssueSummaryDTO[] }`
- `POST /api/admin/newsletter/issues`
  - Body: `{ "title"?: string, "subtitle"?: string, "period_start"?: string, "period_end"?: string }`
  - Response (201): `{ "issue": IssueDetailDTO }`
- `GET /api/admin/newsletter/issues/:id` -> `{ "issue": IssueDetailDTO }`
- `PUT /api/admin/newsletter/issues/:id`
  - Body: `{ "title": string, "subtitle": string, "slug": string, "editorial": string, "sections": SectionDef[], "period_start": string, "period_end": string }`
  - Response: `{ "issue": IssueDetailDTO }`
- `POST /api/admin/newsletter/issues/:id/publish` -> `{ "issue": IssueDetailDTO }`
- `POST /api/admin/newsletter/issues/:id/unpublish` -> `{ "issue": IssueDetailDTO }`
- `DELETE /api/admin/newsletter/issues/:id` -> `{ "deleted": true }` (only draft/archived or explicit)
- `POST /api/admin/newsletter/issues/:id/items`
  - Body: `{ "url": string, "title": string, "source_name": string, "author": string, "published_at"?: string, "section_key": string, "summary": string, "editor_comment": string, "tags": string[], "ai_score": int, "community_score": float, "like_count": int, "save_count": int, "reader_count": int, "source_origin": string, "article_id"?: int }`
  - Response (201): `{ "item": IssueItemDTO }`
- `PUT /api/admin/newsletter/issues/:id/items/:item_id` -> `{ "item": IssueItemDTO }`
- `POST /api/admin/newsletter/issues/:id/items/reorder`
  - Body: `{ "items": [{ "id": int, "section_key": string, "sort_order": int }] }`
  - Response: `{ "issue": IssueDetailDTO }`
- `DELETE /api/admin/newsletter/issues/:id/items/:item_id` -> `{ "deleted": true }`
- `POST /api/admin/newsletter/issues/:id/generate-editorial`
  - Response: `{ "title_suggestions": string[], "editorial": string }`
- `GET /api/admin/newsletter/issues/:id/export?format=markdown|html|wechat|social`
  - Response: `{ "format": string, "filename": string, "content_type": string, "content": string }`
- `GET /api/admin/newsletter/subscribers`
  - Query: `status` (`active`|`all`|`unsubscribed`), `format` (`json`|`csv`)
  - Response: `{ "active_count": int, "total_count": int, "subscribers": SubscriberDTO[] }` (or `text/csv` when `format=csv`)

### 5.2 Public Routes (No Auth, Rate-Limited, Safe Snapshot Only)

- `GET /api/public/newsletter/issues` -> `{ "issues": PublicIssueSummaryDTO[], "subscriber_count": int }`
- `GET /api/public/newsletter/issues/:slug` -> `{ "issue": PublicIssueDetailDTO, "prev_slug": string, "next_slug": string }` (404 if not `published`)
- `GET /api/public/newsletter/rss.xml` -> `application/rss+xml; charset=utf-8` (RSS 2.0 feed of last 20 published issues)
- `POST /api/public/newsletter/subscribe` (rate-limited, e.g. 10/min/IP)
  - Body: `{ "email": string, "source"?: string }`
  - Response: `{ "ok": true, "message": "订阅成功，新一期周刊发布时我们会通知你。" }`
- `GET /api/public/newsletter/unsubscribe?token=...` -> clean JSON or confirmation status `{ "ok": true, "message": "已取消订阅" }`

## 6. Frontend Structure & Nginx

- **Admin**:
  - `frontend/src/api/newsletter.ts`: typed client for admin & public newsletter APIs (admin via `api` JWT client, public via bare `axios` matching `SharePage.tsx` convention).
  - `frontend/src/components/AdminLayout.tsx`: add `{ to: '/admin/newsletter', label: '周刊工作台', icon: 'newspaper' }` (register `newspaper` icon in `UiIcon.tsx`).
  - `frontend/src/pages/admin/AdminNewsletterPage.tsx` + `AdminNewsletterPage.css`: full workbench with Issue switcher, Dual-Engine Candidate Pool (HN signals + BestBlogs AI scoring + filters + manual URL add), Issue Editor (sections, item editing/reordering, AI editorial generator), Preview & Export modal (Web preview, Markdown, Email HTML, WeChat, Social), and Subscribers drawer.
- **Public**:
  - `frontend/src/pages/NewsletterArchivePage.tsx` + `NewsletterPublic.css`: `/newsletter` masthead, email subscribe form, RSS link (`/newsletter/rss.xml`), latest issue card, past archive.
  - `frontend/src/pages/NewsletterIssuePage.tsx`: `/newsletter/:slug` editorial reader with Markdown editorial, section navigation, curated cards, prev/next issue links, email subscribe box.
  - `frontend/src/App.tsx`: register public `/newsletter`, `/newsletter/:slug`, and admin `/admin/newsletter` BEFORE catch-all `*` redirect.
  - `frontend/src/pages/LandingPage.tsx`: add subtle header/footer link to `/newsletter`.
- **Nginx**:
  - `frontend/nginx.conf`: add `location = /newsletter/rss.xml` proxying to `http://api:8080/api/public/newsletter/rss.xml` (preventing SPA fallback to `index.html`).

## 7. Security, Privacy & Verification Plan

- **Privacy**: Candidate aggregation strictly filters `is_clip = FALSE` and `feed_type IN ('rss', 'html')`, never queries `editor_note`, and returns only anonymous aggregate counts (`like_count`, `save_count`, `reader_count`, `subscriber_count`).
- **RLS**: All 4 new tables have `FORCE ROW LEVEL SECURITY` with `app_rls_bypass()`-only policy. Add explicit RLS isolation test verifying `rsspal_app` cannot read/write any of the 4 tables.
- **SSRF**: Manual URL metadata fetch uses existing SSRF-safe `httpx` public client (blocking private IPs / metadata / non-http(s) schemes).
- **XSS / HTML export**: Email HTML & WeChat HTML escape all untrusted strings (`html/template` or `html.EscapeString`) and validate links start with `http://` or `https://`.
- **Tests**:
  - Backend unit + integration tests (`go test ./...`): migration idempotency + RLS isolation, URL deduplication + HN scoring + privacy exclusion (`is_clip`, `saved` feeds), issue CRUD + publish/unpublish + public 404 on draft, RSS 2.0 XML validity, export escaping, subscriber upsert/unsubscribe, admin auth check (401/403).
  - Frontend tests + production build (`npm run build` + `npm test` / vitest).
  - Independent read-only code review by Super Relay Pi (`superrelay/model_api/seed-serving-dev-test-20261128`).
  - Merge to `master`, push, wait for `.github/workflows/deploy-tencent.yml`, verify live `/newsletter`, `/newsletter/rss.xml`, `/api/public/newsletter/issues`, and `/admin/newsletter` bundle on production.
