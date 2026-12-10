# Reader & Theme Utilities (`frontend/src/util`)

## Overview
Provides client-side Markdown anchoring and summary-to-article round-trip return controls, Markdown math/image cleanup transforms mirroring backend normalization, persisted theme management, authenticated/proxied article image loading, and weekly digest empty-state formatting.

## Interface
- Article anchoring & round-trip return: `[articleAnchors.ts:ARTICLE_ANCHOR_RE]`, `[articleAnchors.ts:ArticleAnchorKind]`, `[articleAnchors.ts:ArticleAnchor]`, `[articleAnchors.ts:parseArticleAnchor]`, `[articleAnchors.ts:normalizeArticleAnchorSource]`, `[articleAnchors.ts:findArticleAnchors]`, `[articleAnchors.ts:annotateArticleMarkdown]`, `[articleAnchors.ts:createArticleAnchorRemarkPlugin]`, `[articleAnchors.ts:createSourceTOCRemarkPlugin]`, `[articleAnchorRoundTrip.ts:startArticleAnchorRoundTrip]`, `[articleAnchorRoundTrip.ts:clearArticleAnchorRoundTrip]`.
- Markdown cleanup: `[imageAlt.ts:flattenImageAltBlankLines]`, `[mathShadow.ts:escapeAmbiguousMathDollars]`, `[mathShadow.ts:stripMathShadow]`.
- Theme, images & weekly status: `[theme.ts:Theme]`, `[theme.ts:getTheme]`, `[theme.ts:setTheme]`, `[theme.ts:applyInitialTheme]`, `[theme.ts:useTheme]`, `[useArticleImageSource.ts:useArticleImageSource]`, `[weeklyGenerationStatus.ts:weeklyEmptyStateMessage]`.

## Invariants
- Single active round-trip anchor: `[articleAnchorRoundTrip.ts:startArticleAnchorRoundTrip]` allows at most one module-global `activeRoundTrip` (replacing any prior one), no-ops on disconnected nodes, scrolls back only on plain primary clicks (`button === 0`, no modifiers), focuses `source` only for keyboard activation (`detail === 0`), and suppresses `auxclick`.
- Non-mutating Markdown anchoring: `[articleAnchors.ts:parseArticleAnchor]` accepts only `#article-section-NNN` (`>= 001`); `[articleAnchors.ts:findArticleAnchors]` assigns sequential IDs on normalized Markdown while skipping fenced/indented code, thematic breaks, and standalone image blocks; `[articleAnchors.ts:annotateArticleMarkdown]` is a byte-preserving identity function; `[articleAnchors.ts:createArticleAnchorRemarkPlugin]` binds each anchor to at most one AST block node; `[articleAnchors.ts:createSourceTOCRemarkPlugin]` preserves canonical article anchors while rewriting same-page TOC links.
- Idempotent math/image normalization: `[imageAlt.ts:flattenImageAltBlankLines]` collapses blank lines inside `![alt](url)` only; `[mathShadow.ts:escapeAmbiguousMathDollars]` escapes digit-led prose `$...$` pairs while preserving compact algebra and LaTeX syntax; `[mathShadow.ts:stripMathShadow]` drops post-math Jina Unicode shadow runs only when containing a `SIGNAL_RANGES` code point.
- Theme & image routing boundaries: `[theme.ts:getTheme]` restricts themes to `'paper' | 'quiet' | 'pearl' | 'night' | 'neon'` (default `'quiet'`) with one-time legacy migration from `rsspal:reader-settings`; `[useArticleImageSource.ts:useArticleImageSource]` loads private `/api/articles/:id/images/*` exclusively via authenticated blob fetch (never falling back to anonymous URLs), passes public share assets through directly, and proxies all other URLs through `/api/proxy/image?url=...`.
- Weekly status formatting: `[weeklyGenerationStatus.ts:weeklyEmptyStateMessage]` formats `'scheduled'` timestamps in `Asia/Shanghai` (`YYYY-MM-DD HH:mm`, 24-hour `h23`) and returns `null` for `'ready'`.

## Side Effects
- Injects/removes DOM return controls (`a.article-anchor-return-link`, optional `div.article-anchor-return-row`), binds `click`/`auxclick` listeners, runs a `document.body` `MutationObserver`, queries `matchMedia('(prefers-reduced-motion: reduce)')`, and calls `scrollIntoView`/`focus` `[articleAnchorRoundTrip.ts:startArticleAnchorRoundTrip]`, `[articleAnchorRoundTrip.ts:clearArticleAnchorRoundTrip]`.
- Mutates remark AST nodes in place (`data.hProperties`, `node.url`) `[articleAnchors.ts:createArticleAnchorRemarkPlugin]`, `[articleAnchors.ts:createSourceTOCRemarkPlugin]`.
- Reads/writes `localStorage` keys `'rsspal:theme'` and `'rsspal:reader-settings'`, mutates `document.body` `data-theme`, dispatches/listens to `window` `'rsspal-theme-change'` and `'storage'` events `[theme.ts:getTheme]`, `[theme.ts:setTheme]`, `[theme.ts:applyInitialTheme]`, `[theme.ts:useTheme]`.
- Fetches private article images via `api.get(..., { responseType: 'blob', signal })` with `no-cache`/`no-store` headers and creates/revokes blob object URLs `[useArticleImageSource.ts:useArticleImageSource]`.

## Verification
- Run: `cd frontend && npm run check`
