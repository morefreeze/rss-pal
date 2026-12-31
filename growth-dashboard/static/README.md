# Growth Dashboard Static Frontend

## Overview
Vanilla HTML/JS frontend assets for the RSS Pal Growth Console. Provides the main operational dashboard (`index.html` + `app.js`) for growth KPIs, conversion funnels, SVG trend charts, channel/XHS compliance monitoring, patrol cooldowns, ops logs, and scheduled publish queue management, plus a standalone draft inspection and review page (`review.html` + `review.js`).

## Interface
- Review page KPI band: `[review.html:review-insight]` mounts `#review-kpi` (headline numbers: total users/net-new, 24h/7d signups + landing UV, 100-user goal progress) and `#review-chart` (native SVG with three series, legend, today divider, weekday labels, and hover/focus tooltips). `[review.js:renderInsight]` paints it from `window.__REVIEW_BOOTSTRAP__.insight` and `[review.js:refreshInsightInBackground]` only re-fetches `/api/dashboard` when the bootstrap held a stale/snapshot source; `[review.js:targetBlock]` now renders a 「发布目标」 block for any item carrying `target_title`/`target_url` (Reddit/Zhihu/Juejin long-form), not just comments.
- Static page entrypoints:
  - `[index.html:script]` loads `/styles.css` and `/app.js`; `[review.html:script]` loads `/styles.css`, `/review.css` and `/review.js`. Both scripts execute in strict IIFEs and export no globals.
- Route and SSR bootstrap hooks:
  - `[review.js:getItemId]` resolves draft ID from `/review/:id` pathname (`decodeURIComponent`) or `?id=` query parameter.
  - `[review.js:window.__REVIEW_BOOTSTRAP__]` consumes optional server-injected `{ item, error, insight }` before falling back to `GET /api/queue/:id`.
  - `[app.js:renderPublishQueue]` links queue cards to `/review/<encoded-id>` (`target="_blank" rel="noopener"`).
- Backend HTTP API calls:
  - `GET /api/dashboard` and `POST /api/refresh` (`[app.js:loadDashboard]`).
  - `POST /api/queue` and `PATCH /api/queue/:id` with `{ platform, scheduled_at, title, body, topics, strategy_note, reopen: true }` (`[app.js:queue-form]`, `[review.js:bindActions]`).
  - `POST /api/queue/:id/review` with `{ decision, note }` (`[app.js:submitQueueReview]`, `[review.js:submit]`).
  - `DELETE /api/queue/:id` (`[app.js:submitQueueDelete]`, `[review.js:bindActions]`).
  - `GET /api/queue/:id` (`[review.js:loadItem]`).
- Key DOM mount points and controls:
  - Dashboard (`[index.html:topbar]`, `[index.html:shell]`, `[index.html:queue-panel]`, `[index.html:queue-modal]`, `[index.html:lightbox-modal]`): `#window-switch`, `#refresh-btn`, `#alert-banner`, `#goal-progress-fill`, `#queue-filter`, `#queue-new-btn`, `#queue-list` (`[data-qact]`, `[data-qid]`, `[data-lightbox-src]`), `#chart-switch`, `#chart-stage`, `#cooldown-grid`, `#channel-summary-grid`, `#xhs-notes-body`, `#platform-filter`, `#actions-body`, `#recent-users-body`, `#queue-modal`, `#queue-form`, `#lightbox-modal`.
  - The dedicated review page passes the loaded queue revision as `expected_revision` on edits and decisions, or `X-Review-Revision` on deletion. Editing below the article temporarily hides decisions until save or cancel.
  - Review page (`[review.html:main]`, `[review.html:lightbox-modal]`): `#review-reload-btn`, `#review-alert`, `#review-root` (mounts `#inline-edit-form`, `#review-note-input`, `#act-approve`, `#act-reject`, `#act-pending`, `#act-edit`, `#act-delete`), `#lightbox-modal`.

## Invariants
- HTML escaping and path encoding: `[app.js:esc]` and `[review.js:esc]` escape `&`, `<`, `>`, `"`, `'` for dynamic HTML interpolation, while alerts and captions use `textContent`; all queue IDs in API/review paths use `encodeURIComponent` (`[app.js:submitQueueReview]`, `[review.js:loadItem]`). External/image URLs are HTML-escaped without a URL-scheme allowlist (`[app.js:renderChannels]`, `[review.js:render]`).
- Filter and aggregation rules: default state is `windowKey="7d"`, `chartTab="traffic"`, `platformFilter="all"`, `queueFilter="upcoming"` (`[app.js:state]`); `"upcoming"` excludes `"published"` and `"awaiting_qr"`, `"approved"` matches `"approved" | "ai_approved"`, `"rejected"` matches `"rejected" | "ai_rejected"`, and `"published"` matches `"published" | "awaiting_qr"` (`[app.js:renderPublishQueue]`); XHS metric totals aggregate only `!n.deprecated` notes (`[app.js:renderChannels]`).
- Finality and confirmation rules: statuses `"published"` and `"ai_reviewing"` suppress edit/review/delete controls (`[app.js:renderPublishQueue]`, `[review.js:render]`); dashboard reject requires `window.prompt` (aborting on `null`) and delete requires `window.confirm` (`[app.js:queue-list]`, `[review.js:bindActions]`).
- Form normalization and error checks: create/edit forms normalize `scheduled_at` via `.replace("T", " ")`, trim text inputs, and always send `reopen: true` (`[app.js:queue-form]`, `[review.js:bindActions]`); queue API callers verify both `resp.ok` and `data.ok` (`[app.js:submitQueueReview]`, `[review.js:submit]`).
- Insight band is read-only: it never triggers a live `psql` call on page open (server uses `[db_client.py:ProdDBClient.peek_metrics]`), stays hidden in iframe `?embed` mode, and the SVG has no third-party charting/CDN dependency (`[review.js:chartSvgMarkup]`).
- Local-only countdown tick: a 15-second `setInterval` updates cooldown and publish-queue countdowns locally using `elapsedSinceLoadSec()` without background network polling (`[app.js:950-955]`, `[app.js:elapsedSinceLoadSec]`).

## Side Effects
- Executes `fetch` requests against `/api/dashboard`, `/api/refresh`, `/api/queue`, `/api/queue/:id`, and `/api/queue/:id/review` (`[app.js:loadDashboard]`, `[app.js:queue-form]`, `[app.js:submitQueueReview]`, `[app.js:submitQueueDelete]`, `[review.js:loadItem]`, `[review.js:submit]`, `[review.js:bindActions]`).
- Rewrites dashboard/review DOM (`innerHTML`, `textContent`, `document.title`, modal/lightbox visibility, and `aria-selected`) (`[app.js:renderAll]`, `[review.js:render]`).
- Invokes browser dialogs (`window.prompt`, `window.confirm`, `window.alert`), schedules an uncancelled 15s `setInterval` on the dashboard (`[app.js:950-955]`), and redirects `window.location.href = "/"` 600ms after draft deletion (`[review.js:bindActions]`).

## Verification
- Run: `cd growth-dashboard && python3 -m unittest discover -s tests -v`
