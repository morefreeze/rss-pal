# Public Static Assets & Service Worker (`frontend/public`)

## Overview
Hosts static files served directly from the frontend web root: the Web Push Service Worker (`push-worker.js`), the standalone bookmarklet capture receiver popup (`bookmarklet-receiver.html`), the PWA web app manifest (`manifest.webmanifest`), the static privacy policy (`privacy.html`), and search-engine crawler metadata (`robots.txt`, `sitemap.xml`).

## Interface
- Service Worker event listeners & helpers: `[push-worker.js:install]`, `[push-worker.js:push]`, `[push-worker.js:notificationclick]`, `[push-worker.js:digestTag]` (`'rss-pal-unread'`), `[push-worker.js:articleURL]`, `[push-worker.js:showDigest]`, `[push-worker.js:openArticles]`.
- Bookmarklet receiver popup: `[bookmarklet-receiver.html:script]` (expects URL fragment `#<base64(UTF8 JSON)>` with `{ token, url, title?, html }`), `[bookmarklet-receiver.html:postCapture]`, `[bookmarklet-receiver.html:handleResponse]`, `[bookmarklet-receiver.html:renderDuplicatePrompt]`, `[bookmarklet-receiver.html:escapeText]`.
- PWA manifest & static pages/metadata: `[manifest.webmanifest:id]` (`"/"`), `[manifest.webmanifest:start_url]` (`"/articles"`), `[manifest.webmanifest:display]` (`"standalone"`), `[manifest.webmanifest:icons]` (`192x192`, `512x512`), `[privacy.html:document]`, `[robots.txt:User-agent]`, `[robots.txt:Allow]`, `[robots.txt:Disallow]`, `[robots.txt:Sitemap]`, `[sitemap.xml:urlset]`, `[sitemap.xml:loc]`.

## Invariants
- Push notification navigation allowlist: `[push-worker.js:articleURL]` allows only `/^\/articles(?:\/[1-9][0-9]*)?$/`, defaulting all other values to `'/articles'`.
- Resilient push payload & badge handling: `[push-worker.js:showDigest]` catches invalid JSON payloads (defaulting body to `'查看未读文章'`), updates the app badge only when `Number.isSafeInteger(count) && count >= 0`, and `[push-worker.js:openArticles]` prefers reusing an existing same-origin window before falling back to `clients.openWindow`.
- Bookmarklet secret scrubbing & duplicate confirmation: `[bookmarklet-receiver.html:script]` requires non-empty `token`, `url`, and `html` from the fragment, immediately clears `location.hash` via `history.replaceState` to keep the bearer token out of browser history, submits with `force: false` first, and requires explicit overwrite confirmation (`force: true`) when the API responds `status === 'duplicate'` `[bookmarklet-receiver.html:handleResponse]`, `[bookmarklet-receiver.html:renderDuplicatePrompt]`.

## Side Effects
- Service Worker lifecycle & browser APIs: `[push-worker.js:install]` calls `self.skipWaiting()`; `[push-worker.js:showDigest]` displays notifications via `self.registration.showNotification` (`tag: 'rss-pal-unread'`), calls `self.navigator.setAppBadge(count)`, and broadcasts `'rss-pal-refresh-unread'` via `client.postMessage` to visible window clients; `[push-worker.js:notificationclick]` closes the notification and navigates/focuses/opens a client window `[push-worker.js:openArticles]`.
- Bookmarklet network, history & window effects: `[bookmarklet-receiver.html:script]` mutates URL history via `history.replaceState(null, '', location.pathname)`, sends `POST /api/bookmarklet/capture` with `Authorization: Bearer <token>` `[bookmarklet-receiver.html:postCapture]`, mutates `#box` `innerHTML` and button `onclick` handlers, and schedules `setTimeout(() => window.close(), 2500)` on non-duplicate success `[bookmarklet-receiver.html:render]`.

## Verification
- Run: `cd frontend && npm run check`
