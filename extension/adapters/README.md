# Extension Adapters

## Overview
Provides the MV3 content-script global adapter registry (`window.__rssPalAdapters`) that site-specific DOM scrapers use to self-register and that `content.js` queries to match an adapter for the active page URL. Also records third-party attribution and DOM-scraping architectural notes (`THIRD_PARTY_NOTICES.md`) alongside site-specific adapter implementations.

## Interface
- Global registry `[registry.js:window.__rssPalAdapters]`:
  - `[registry.js:register]`: `register(adapter)` registers an adapter descriptor `{ site, name, sourceKind, domain, urlPattern, pullable, passive, extract }`.
  - `[registry.js:findFor]`: `findFor(loc)` returns the first registered adapter matching `loc.hostname` (when `domain` is set) and `loc.pathname` (when `urlPattern` is set), or `null`.
  - `[registry.js:listPullable]`: `listPullable()` returns all adapters with truthy `pullable`.
  - `[registry.js:_all]`: exposes the backing `adapters` array directly.
- Third-party policy & schema reference: `[THIRD_PARTY_NOTICES.md:OpenCLI reference]` documents the OpenCLI-compatible `TweetItem` fields (`id`, `author`, `display_name`, `text`, `created_at`, `url`, `media_urls`, `quoted_url`, `likes`, `retweets`, `replies`, `views`) and Apache-2.0 attribution rules.
- Subdirectories:
  - [twitter](./twitter/README.md) — `x.com` bookmarks, list timeline, and user timeline DOM scrapers plus their jsdom smoke test.

## Invariants
- Idempotent bootstrap: exits immediately if `window.__rssPalAdapters` is already defined so repeated content-script injection never wipes registered adapters (`[registry.js:window.__rssPalAdapters]`).
- Registration validation: ignores falsy adapters or adapters whose `extract` is not a function, logging a warning (`[registry.js:register]`).
- First-match precedence: `findFor` iterates in registration order and treats omitted/falsy `domain` or `urlPattern` as wildcards (`[registry.js:findFor]`).
- Zero bundled third-party code: adapters scrape rendered DOM under MV3 rather than injecting main-world GraphQL Bearer scrapers; borrowing OpenCLI code in the future requires upstream commit headers, Apache-2.0 NOTICE preservation, and updating `THIRD_PARTY_NOTICES.md` (`[THIRD_PARTY_NOTICES.md:OpenCLI reference]`, `[THIRD_PARTY_NOTICES.md:Reddit browser discovery]`).

## Side Effects
- Initializes `window.__rssPalAdapters` on load (`[registry.js:window.__rssPalAdapters]`).
- Mutates the shared `adapters` (`_all`) array on `register()` (`[registry.js:register]`).
- Emits `console.warn` when an adapter without an `extract` function is passed to `register()` (`[registry.js:register]`).

## Verification
- Run: `cd extension && npm run check`
