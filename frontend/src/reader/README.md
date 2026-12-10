# Article Reader Interaction Surface (`frontend/src/reader`)

## Overview
Implements the article reader's link-selection and context-action interaction layer, resolving overlapping links from DOM selections, constructing link-set fetch/draft/open/copy actions, and rendering an accessible floating desktop context menu or touch bottom toolbar portal.

## Interface
- Context & types: `[ReaderActionContext.tsx:ReaderActionContext]`, `[types.ts:ReaderLinkTarget]`, `[types.ts:ReaderContextTarget]`, `[types.ts:ReaderContextAction]`, `[types.ts:ReaderActionContextValue]`.
- Selection & action helpers: `[selectionLinks.ts:linkTargetFromAnchor]`, `[selectionLinks.ts:resolveSelectionLinks]`, `[selectionLinks.ts:selectionLinkTargets]`, `[linkSetActions.ts:createLinkSetActions]`.
- Components: `[ReaderContextMenu.tsx:ReaderContextMenu]`, `[ReaderInteractionSurface.tsx:ReaderInteractionSurface]`.

## Invariants
- Anchor & selection filtering: `[selectionLinks.ts:linkTargetFromAnchor]` rejects `.article-anchor-return-link`, missing `href`, or null `normalizeLink(href)`; `[selectionLinks.ts:resolveSelectionLinks]` requires a non-collapsed selection fully contained in `root`, skips anchors inside `pre, code`, requires strict text-offset overlap, and deduplicates by normalized URL in DOM order.
- Action classification & ordering: `[linkSetActions.ts:createLinkSetActions]` classifies target links with precedence `activeURLs` > `fetchedURLs` > `startable` (with `draftURLs` tracked inside `startable`), emits actions in fixed order (`link-set-add`, `link-set-remove`, `link-set-active`, disabled `link-set-fetched`, plus `link-open` and `link-copy` for `long-press-link`), and omits `（N）` count suffixes on `long-press-link`.
- Menu positioning & serialized execution: `[ReaderContextMenu.tsx:ReaderContextMenu]` renders `null` when closed/empty, serializes action execution via `busyActionID`, closes on success or displays `'操作失败，请重试'` on error, clamps desktop positioning within `8px` viewport margins, prevents selection loss via `onPointerDown` `preventDefault()`, and scopes keyboard navigation (`Escape`, `Tab`, `ArrowUp/Down`, `Home/End`, `Enter/Space`) by presentation mode.
- Touch vs. desktop interaction & click suppression: `[ReaderInteractionSurface.tsx:ReaderInteractionSurface]` chooses `'bottom-toolbar'` when `phone` breakpoint or `(pointer: coarse)`, defers `selectionchange` during desktop primary-pointer drag, arms an `800ms` capturing click suppression if desktop `pointerup` lands on a selected `a[href]`, closes on `articleKey` change / desktop scroll / collapsed selection, and restores focus only on desktop when the prior element remains connected.

## Side Effects
- Mounts a portal into `document.body`, binds `window` `resize` and `document` `pointerdown` listeners, reads `getBoundingClientRect()`, focuses active desktop menu buttons, and executes `action.run()`/`onClose()` `[ReaderContextMenu.tsx:ReaderContextMenu]`.
- Toggles `.reader-context-target` on active target anchors, invokes `actionContext.onLinkDiscovered`, subscribes to `matchMedia('(pointer: coarse)')`, capture-phase `window` `scroll`/`pointerup`/`pointercancel`, and `document` `selectionchange`, manages an `800ms` click-suppression `setTimeout`, and restores focus on desktop close `[ReaderInteractionSurface.tsx:ReaderInteractionSurface]`.

## Verification
- Run: `cd frontend && npm run check`
