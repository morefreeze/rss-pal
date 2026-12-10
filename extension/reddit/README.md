# Extension Reddit Discovery

## Overview
Collects Reddit top posts via the user's authenticated browser session (`discovery.js`) and exposes subscription and manual-run controls in the extension popup (`popup.js`). The collector synchronizes subscribed subreddits with RSS Pal, opens inactive Reddit tabs to execute a `MAIN`-world `/r/<subreddit>/top.json` scrape, and uploads filtered listings with rate-limited checkpointing.

## Interface
- Global namespace `globalThis.__rssPalReddit` (`[discovery.js:__rssPalReddit]`):
  - `[discovery.js:createCollector]`: `({ chromeApi, fetchImpl, now }) => { tick, configure, requestRun, state, addSubreddit, removeSubreddit, syncSubreddits }`.
  - `[discovery.js:readListing]`: `async (subreddit, period) => { kind: 'Listing', data: { children } }` (self-contained function injected into Reddit `MAIN` world).
  - `[discovery.js:JOBS]`: 8 default jobs covering `BOARDS` (`programming`, `MachineLearning`, `LocalLLaMA`, `artificial`) x `['week', 'month']`.
  - `[discovery.js:detectSubreddit]`: `(address) => string | null` extracts a normalized subreddit from Reddit URLs.
  - `[discovery.js:getBoards]`: `async (chromeApi) => string[]` resolves effective boards from server cache or default + local subscriptions.
- Backend HTTP endpoints (Bearer token, 20s timeout):
  - `GET /api/extension/reddit-subreddits` (`[discovery.js:syncSubreddits]`).
  - `POST /api/extension/reddit-subreddits` (`[discovery.js:addSubreddit]`).
  - `DELETE /api/extension/reddit-subreddits/<name>` (`[discovery.js:removeSubreddit]`).
  - `POST /api/extension/reddit-discovery` (`[discovery.js:tick]`).
- In-page Reddit endpoint: `GET /r/<subreddit>/top.json?t=<period>&limit=100&raw_json=1` with `credentials: 'include'` and 20s timeout (`[discovery.js:readListing]`).
- Extension runtime messages sent by popup (`[popup.js:send]`): `redditDiscoverySync`, `redditDiscoveryAdd`, `redditDiscoveryRemove`, `redditDiscoveryConfigure`, `redditDiscoveryRun`.
- Popup DOM hooks (`[popup.js:DOM]`): `#redditAuto`, `#redditRun`, `#redditStatus`, `#redditAdd`, `#redditAddStatus`, `#redditBoards`, `#redditCurrent`, `#redditCurrentName`.
- Storage keys: `serverUrl`/`token` (`chrome.storage.sync`); `redditDiscovery`, `redditDiscoveryEnabled`, `redditDiscoveryRequestedAt`, `redditDiscoverySubscriptions`, `redditDiscoveryServerBoards` (`chrome.storage.local`); `redditDiscoveryTab` (`chrome.storage.session`).

## Invariants
- Subreddit and period validation: lowercased subreddit must match `/^[a-z0-9_]{1,21}$/`, must not start with `u_`, and cannot be `all`, `popular`, `friends`, or `mod`; `period` must be `'week'` or `'month'` (`[discovery.js:normalizeSubreddit]`, `[discovery.js:readListing]`).
- URL detection only accepts `http:`/`https:` URLs on `reddit.com`, `www.reddit.com`, `old.reddit.com`, `new.reddit.com`, or `m.reddit.com` matching `/^\/r\/([^/]+)(?:\/|$)/i` (`[discovery.js:detectSubreddit]`).
- Config validation and owner isolation: requires `token` and `serverUrl` using `https:` or `http://localhost`/`http://127.0.0.1` (`[discovery.js:validateConfig]`); derives `owner` as SHA-256 hex of `serverUrl + '\n' + token`, throws if config changes mid-flight in `syncSubreddits`/`addSubreddit`, and resets local job state on owner change (`[discovery.js:configOwner]`, `[discovery.js:tick]`).
- In-page scrape validation: `readListing` requires `location.origin === 'https://www.reddit.com'`, HTTP `ok`, `kind === 'Listing'`, `<= 100` `t3` children matching the target subreddit, keeps only safe integer `score >= 100`, and strips posts to 10 allowlisted fields (`id`, `score`, `subreddit`, `url`, `url_overridden_by_dest`, `is_self`, `is_video`, `is_gallery`, `over_18`, `promoted`) (`[discovery.js:readListing]`).
- Subscription bounds and serialization: mutations serialize through a promise chain, cap custom (non-default) subscriptions at `50`, verify returned `result.subreddit === name`, and map HTTP `403` to `'需要 RSS Pal 管理员 Token'` (`[discovery.js:addSubreddit]`, `[discovery.js:removeSubreddit]`).
- Scheduling, checkpointing, and retry rules: `tick()` guards re-entrancy with `busy`, runs at most 1 job per tick with a `60000` ms global cooldown and 6-hour per-job interval, migrates mixed-case job keys to lowercase, recovers crashed `'collecting'` jobs without `pending` as `'interrupted'`, expires cached `pending` payloads after 12 hours, drops `pending` on permanent HTTP errors (`400`, `401`, `403`, `409`, `413`) while retrying others after 5 minutes, and truncates stored error strings to 250 chars (`[discovery.js:tick]`).
- Tab cleanup guarantee: `waitForTab` times out after `25000` ms, `collect` closes the tab and clears `redditDiscoveryTab` in `finally`, and `cleanup()` removes any leaked session tab (`[discovery.js:waitForTab]`, `[discovery.js:collect]`, `[discovery.js:cleanup]`).
- Popup controls disable `#redditAdd` when the active tab's subreddit is already subscribed and reject runtime responses unless `response?.ok` (`[popup.js:renderCurrent]`, `[popup.js:send]`).

## Side Effects
- Assigns `globalThis.__rssPalReddit` at script load (`[discovery.js:__rssPalReddit]`).
- Executes authenticated HTTP requests to RSS Pal and credentialed `fetch` calls inside `www.reddit.com` (`[discovery.js:syncSubreddits]`, `[discovery.js:addSubreddit]`, `[discovery.js:removeSubreddit]`, `[discovery.js:tick]`, `[discovery.js:readListing]`).
- Creates, monitors, injects scripts (`chrome.scripting.executeScript` in `MAIN` world), and closes background Reddit tabs while tracking `redditDiscoveryTab` in `chrome.storage.session` (`[discovery.js:collect]`, `[discovery.js:cleanup]`).
- Reads `chrome.storage.sync` and reads/writes `chrome.storage.local` state keys (`[discovery.js:tick]`, `[discovery.js:syncSubreddits]`, `[discovery.js:addSubreddit]`, `[discovery.js:removeSubreddit]`).
- Popup queries active tabs, dispatches runtime messages (triggering `redditDiscoverySync` on load), subscribes to `chrome.storage.onChanged`, and mutates popup DOM elements (`[popup.js:init]`, `[popup.js:render]`, `[popup.js:renderCurrent]`).

## Verification
- Run: `cd extension && npm run check`
