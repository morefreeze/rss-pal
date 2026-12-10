# Extension Twitter Adapters

## Overview
Implements MV3 DOM scraper adapters for `x.com` bookmarks (`/i/bookmarks`), list timelines (`/i/lists/<id>`), and user profile timelines (`/<handle>`). Each adapter self-registers into `globalThis.__rssPalAdapters` and extracts OpenCLI-compatible `TweetItem` records directly from rendered tweet articles, paired with a standalone Node/jsdom smoke check (`smoke-test.js`).

## Interface
- Global adapter registrations via `globalThis.__rssPalAdapters.register(...)`:
  - `[bookmarks.js:register]`: `{ site: 'twitter', name: 'bookmarks', sourceKind: 'twitter:bookmarks', domain: 'x.com', urlPattern: /^\/i\/bookmarks/, pullable: true, passive: true, extract }`.
  - `[list-tweets.js:register]`: `{ site: 'twitter', name: 'list-tweets', sourceKind: 'twitter:list', domain: 'x.com', urlPattern: /^\/i\/lists\/(\d+)/, pullable: true, passive: true, extract }`.
  - `[tweets.js:register]`: `{ site: 'twitter', name: 'tweets', sourceKind: 'twitter:user', domain: 'x.com', urlPattern: /^\/([^/]+)\/?$/, pullable: true, passive: true, extract }`.
- CommonJS exports (`module.exports = { extract }`):
  - `[bookmarks.js:extract]`, `[list-tweets.js:extract]`, `[tweets.js:extract]`: `(document) => { items, sourceID, sourceName, hasMore: false }`, where each item contains `{ id, author, display_name, text, created_at, url, media_urls, quoted_url, likes, retweets, replies, views }`.
- DOM selectors read: `article[data-testid="tweet"]` (`[bookmarks.js:extract]`, `[list-tweets.js:extract]`, `[tweets.js:extract]`); per-tweet selectors (`[bookmarks.js:extractTweetArticle]`, `[list-tweets.js:extractTweetArticle]`, `[tweets.js:extractTweetArticle]`) `a[href*="/status/"]`, `[data-testid="User-Name"] span`, `[data-testid="tweetText"]`, `time[datetime]`, `img[src*="twimg.com/media"]`, `video[poster]`, `div[role="link"] a[href*="/status/"]`, `[data-testid="reply"]`, `[data-testid="retweet"]`, `[data-testid="like"]`, `a[href*="/analytics"]`; page headers `h2 [dir="ltr"]` (`[list-tweets.js:extract]`) and `div[data-testid="UserName"] span` (`[tweets.js:extract]`).
- Smoke-test CLI script (`[smoke-test.js:tests]`, `[smoke-test.js:MINIMAL_HTML]`): running `node extension/adapters/twitter/smoke-test.js` executes directly at module top level to validate registration and extraction shape for `list-tweets.js`, `tweets.js`, and `bookmarks.js` against synthetic `MINIMAL_HTML` in jsdom.

## Invariants
- Pathname gating returns `{ items: [], sourceID: '', sourceName: '', hasMore: false }` on mismatch: `/^\/i\/bookmarks/` (`[bookmarks.js:extract]`), `/^\/i\/lists\/(\d+)/` with numeric capture group 1 as `sourceID` (`[list-tweets.js:extract]`), and `/^\/([^/]+)\/?$/` excluding lowercased `[tweets.js:RESERVED_TOP_PATHS]` (`home`, `explore`, `notifications`, `messages`, `search`, `settings`, `compose`, `tos`, `privacy`, `login`, `signup`, `logout`, `i`) (`[tweets.js:extract]`).
- Profile timeline filtering keeps only tweets whose lowercased `item.author === handle`, dropping retweets or replies by other authors (`[tweets.js:extract]`).
- Status parsing requires `/^\/?([^/]+)\/status\/(\d+)/`, lowercases `author`, constructs canonical `https://x.com/<author>/status/<id>`, and drops articles without a valid status link (`[bookmarks.js:parseStatusHref]`, `[list-tweets.js:parseStatusHref]`, `[tweets.js:parseStatusHref]`).
- Deduplication and error isolation deduplicate by `item.id` via `Set`, swallow per-article extraction exceptions, and always return `hasMore: false` (`[bookmarks.js:extract]`, `[list-tweets.js:extract]`, `[tweets.js:extract]`).
- Text extraction recursively walks `tweetText` nodes, emitting full `href` for `http(s)` `<a>` links instead of truncated display text and `alt` for `<img>` (`[bookmarks.js:extractTweetText]`, `[list-tweets.js:extractTweetText]`, `[tweets.js:extractTweetText]`).
- Quoted tweet extraction selects the first `div[role="link"] a[href*="/status/"]` whose parsed `id !== id`, prefixed with `https://x.com` (`[bookmarks.js:extractTweetArticle]`, `[list-tweets.js:extractTweetArticle]`, `[tweets.js:extractTweetArticle]`).
- Engagement count parsing strips commas, supports `K`/`M`/`B` multipliers, rounds via `Math.round`, returns `0` on invalid input, and checks `aria-label` before inner `span` text (`[bookmarks.js:parseCount]`, `[list-tweets.js:parseCount]`, `[tweets.js:parseCount]`).
- Registration and exports are guarded on `globalThis.__rssPalAdapters` and `typeof module !== 'undefined' && module.exports` (`[bookmarks.js:register]`, `[list-tweets.js:register]`, `[tweets.js:register]`).

## Side Effects
- Registers each adapter into `globalThis.__rssPalAdapters` on script load (`[bookmarks.js:register]`, `[list-tweets.js:register]`, `[tweets.js:register]`); `extract()` performs read-only DOM queries with no mutations, network calls, or storage writes.
- Top-level execution in `[smoke-test.js:tests]` mutates `globalThis` (`window`, `document`, `location`, `__rssPalAdapters`) and `require.cache`, logs to stdout/stderr, and terminates with `process.exit(failed ? 1 : 0)`.

## Verification
- Run: `cd extension && npm run check`
