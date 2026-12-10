# Frontend Application Source (`frontend/src`)

## Overview
Entrypoint and root orchestration layer for the RSS Pal React single-page application. `main.tsx` initializes the persisted theme, clears transient reading-mode DOM classes across startup and bfcache restores, and mounts `<App />`; `App.tsx` switches between the short-share host (`r.morefreeze.top`) and main-site router, hydrates authenticated user sessions, gates admin-only preview routes, and coordinates onboarding and logout teardown; `version.ts` exports the frontend build version constant.

## Interface
- Root application components & constants:
  - `[App.tsx:User]` — Authenticated user profile interface (`id`, `username`, `is_admin`, optional nickname/QQ/onboarding flags).
  - `[App.tsx:SHORT_SHARE_HOSTNAME]` (`'r.morefreeze.top'`) & `[App.tsx:isShortShareHostname]` — Hostname matcher routing short-link traffic away from the main site shell.
  - `[App.tsx:ShortShareRoutes]` (`/:shortCode` via `[App.tsx:ExactShortShareRoute]`, `*`) — Minimal router for short-link share pages.
  - `[App.tsx:AppRoutes]` — Main-site route table covering public routes (`/`, `/packs`, `/packs/:slug`, `/packs/*`, `/login`, `/register`, `/auth/complete`, `/share/:token`, `/extension-config`, `/capture`), authenticated routes under `[App.tsx:RequireAuth]` (`feeds`, `feeds/health`, `articles`, `articles/:id`, `clip`, `saved`, `interests`, `insights`, `stats`, `history`, `settings`, `admin/*` with `feed-catalog`, `monitoring`, `status`, `integrations/englife`, `ai`), conditional preview routes (`briefing`, `daily`, `weekly`, `explore`, `explore/articles/:id`), and `*` fallback to `/articles`.
  - `[App.tsx:MainSiteApp]` & default export `[App.tsx:App]` — Top-level session/router shells.
  - `[version.ts:VERSION]` (`'v0.0.11'`) — Frontend application version marker.
  - `[main.tsx:ReactDOM.createRoot]` — Browser mount entrypoint attaching `<App />` inside `<React.StrictMode>` to `#root`.
- Subdirectories:
  - [API Client (`./api/README.md`)](./api/README.md) — Typed `/api` Axios client, JWT/OAuth auth, NDJSON summary streaming, and account-scoped article detail LRU cache.
  - [UI Components (`./components/README.md`)](./components/README.md) — Shared application shell, article/tweet/markdown readers, media players, briefings, Explore/directory drawers, sharing modals, and settings widgets.
  - [Static Editorial Datasets (`./data/README.md`)](./data/README.md) — Hardcoded landing samples, source categories, and onboarding starter packs.
  - [Englife Extension Bridge (`./englife/README.md`)](./englife/README.md) — Same-origin `window.postMessage` RPC bridge for the englife browser extension.
  - [React Hooks (`./hooks/README.md`)](./hooks/README.md) — Custom hooks for capture drafts, detail prefetching, breakpoints, keep-alive, Explore feed/actions, exposure tracking, infinite scroll, reader settings, reading chrome, and reading history.
  - [Local AI Client (`./lib/README.md`)](./lib/README.md) — Browser-only BYOK LLM configuration, CORS-verified provider presets, and direct inference client.
  - [Route Pages (`./pages/README.md`)](./pages/README.md) — 27 top-level route pages spanning public marketing/share, auth, reading/feeds/briefings/Explore, settings, and admin consoles.
  - [Global Audio Player (`./player/README.md`)](./player/README.md) — Persistent `<audio>` playback context, MediaSession controls, progress syncing, and media proxy URL rewriting.
  - [Article Reader Interaction Surface (`./reader/README.md`)](./reader/README.md) — Selection-to-link resolution, link-set action construction, and desktop/touch context menu portal.
  - [Reader & Theme Utilities (`./util/README.md`)](./util/README.md) — Markdown section anchoring/round-trip return, math/image normalization, persisted themes, private image blob loading, and weekly status formatting.
  - [Frontend Utilities (`./utils/README.md`)](./utils/README.md) — Auth intents/CAPTCHA/QQ popup, article navigation/continuation/progress queue, URL/OPML/RSSHub validation, search highlighting/pinyin, funnel telemetry, Web Push, and X share formatting.
  - [Multi-Pane Reading Workspace (`./workspace/README.md`)](./workspace/README.md) — Responsive split-pane workspace shell, portal slots, route sanitization, and per-account destination memory.
  - [YouTube Extension Bridge & MPD Builder (`./youtube/README.md`)](./youtube/README.md) — Strict schema-validated YouTube extension `postMessage` bridge and DASH MPD XML builder.

## Invariants
- Short-share host isolation: `[App.tsx:isShortShareHostname]` normalizes trailing dots and case; matching `window.location.hostname` mounts only `<ShortShareRoutes />` (omitting `MainSiteApp`, `RoutePageTitle`, and `SiteTraffic`), and `[App.tsx:ExactShortShareRoute]` accepts only `/^\/[0-9A-Za-z]{12}$/` `[App.tsx:App]`.
- Auth, onboarding & admin-preview gating: `[App.tsx:RequireAuth]` redirects to `/login` when `!isLoggedIn()` and mounts `<AccountOnboarding key={user.id} />` only once `onboardingReady` is confirmed; `[App.tsx:MainSiteApp]` enables preview routes (`allowPreviews = onboardingReady && user?.is_admin === true`) either once server `getMe()` confirms `user.is_admin === true` on boot or immediately when `handleLogin(updated)` sets `user = updated`, `onboardingReady = true`, and `checkingPreviewRole = false` upon login/registration/OAuth completion, holds `[App.tsx:AppRoutes]` at `null` while `checkingPreviewRole && isPreviewPath(pathname)` to prevent premature fallback redirects, and drops stale `getMe()` responses if `localStorage['user']` changed during flight `[App.tsx:MainSiteApp]`.
- Transient reading-mode cleanup: `[main.tsx:clearReadingClasses]` synchronously strips `reading-mode-active` and `reading-chrome-visible` from `document.body` before render and on every `pageshow` event so reading mode never leaks across reloads or bfcache restores `[main.tsx:clearReadingClasses]`.

## Side Effects
- Bootstraps theme via `applyInitialTheme()`, strips reading-mode classes on `document.body`, registers a persistent `window` `'pageshow'` listener, and mounts React into `document.getElementById('root')!` `[main.tsx:applyInitialTheme]`, `[main.tsx:clearReadingClasses]`, `[main.tsx:ReactDOM.createRoot]`.
- Reads `window.location.hostname`, registers the push Service Worker via `prepareMobilePush()` when supported, calls `getMe()` and updates `localStorage['user']` on authenticated startup, runs `useConnectionKeepAlive(loggedIn)` inside `RequireAuth`, mounts `<RoutePageTitle />` and `<SiteTraffic />`, and clears session state + redirects `window.location.href = '/login'` on logout `[App.tsx:App]`, `[App.tsx:MainSiteApp]`, `[App.tsx:RequireAuth]`.

## Verification
- Run: `cd frontend && npm run check`
