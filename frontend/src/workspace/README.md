# Multi-Pane Reading Workspace (`frontend/src/workspace`)

## Overview
Implements the multi-pane reading workspace shell (`sidebar + cached list pane + reader/overview pane`), including portal slots for sidebar/overview/empty-reader regions, responsive drawer/rail/resizable-pane layout, route resolution and sanitization, and per-account destination memory.

## Interface
- Route resolution: `[workspaceRoutes.ts:WorkspaceModule]`, `[workspaceRoutes.ts:WorkspaceRoute]`, `[workspaceRoutes.ts:isPreviewPath]`, `[workspaceRoutes.ts:safeListPath]`, `[workspaceRoutes.ts:resolveWorkspaceRoute]`.
- Per-account destination memory: `[workspaceDestinations.ts:WorkspaceDestinations]`, `[workspaceDestinations.ts:readWorkspaceDestinations]`, `[workspaceDestinations.ts:rememberWorkspaceDestination]`, `[workspaceDestinations.ts:moduleDestination]`.
- Context & portal slots: `[ReadingWorkspaceContext.tsx:ReadingWorkspaceValue]`, `[ReadingWorkspaceContext.tsx:ReadingWorkspaceContext]`, `[ReadingWorkspaceContext.tsx:useReadingWorkspace]`, `[ReadingWorkspaceContext.tsx:WorkspaceSidebar]`, `[ReadingWorkspaceContext.tsx:WorkspaceOverview]`, `[ReadingWorkspaceContext.tsx:WorkspaceEmptyReader]`.
- Workspace shell: `[ReadingWorkspace.tsx:ReadingWorkspace]` (default export).

## Invariants
- Path sanitization & module boundaries: `[workspaceRoutes.ts:safeListPath]` accepts only `/articles`, `/clip`, `/explore`, `/daily`, or `/weekly` (optional query, no `#`, `\`, or CR/LF); `[workspaceRoutes.ts:resolveWorkspaceRoute]` suppresses preview routes when `!allowPreviews`, prevents `/explore` origins from leaking into `/articles/:id` (and vice versa), and sets `returnPath = '/history'` only when `state.from === '/history'`.
- Destination persistence scoping: `[workspaceDestinations.ts:readWorkspaceDestinations]` and `[workspaceDestinations.ts:rememberWorkspaceDestination]` no-op when `accountId == null`; `[workspaceDestinations.ts:rememberWorkspaceDestination]` validates `safeListPath(path)` only before storing under `module`, while module-resolution verification (`resolveWorkspaceRoute(...)?.module === module`) is enforced on read in `[workspaceDestinations.ts:readWorkspaceDestinations]`; `[workspaceDestinations.ts:moduleDestination]` only substitutes `/articles`, `/articles?view=clip`, `/explore`, and `/briefing`.
- Portal suppression & single list mount: `[ReadingWorkspaceContext.tsx:WorkspaceSidebar]`, `[ReadingWorkspaceContext.tsx:WorkspaceOverview]`, and `[ReadingWorkspaceContext.tsx:WorkspaceEmptyReader]` render `null` for inactive cached modules or unmet layout preconditions; `[ReadingWorkspace.tsx:ReadingWorkspace]` updates its `cached` list map synchronously during render so opening a reader never mounts duplicate list `<Routes>`.
- Responsive geometry & focus trapping: `[ReadingWorkspace.tsx:ReadingWorkspace]` clamps list pane width to `[280, Math.max(280, Math.min(480, viewportWidth - sidebarWidth - 360))]` (sidebar `64px` rail / `220px` expanded / `0px` non-desktop), auto-closes the drawer on route or breakpoint change, resets `focusMode` outside reader views, sets `inert` on occluded panes, traps `Tab` focus inside the open drawer, and restores `scrollTop` only on `visibleListKey` transitions.

## Side Effects
- Reads/writes `sessionStorage` key `reading-workspace-destinations:${accountId}` `[workspaceDestinations.ts:readWorkspaceDestinations]`, `[workspaceDestinations.ts:rememberWorkspaceDestination]`.
- Mounts React portals via `createPortal` `[ReadingWorkspaceContext.tsx:WorkspaceSidebar]`, `[ReadingWorkspaceContext.tsx:WorkspaceOverview]`, `[ReadingWorkspaceContext.tsx:WorkspaceEmptyReader]`.
- Reads/writes `localStorage` keys `'reading-workspace-sidebar-collapsed'` and `'reading-workspace-list-width'`, toggles `'reading-workspace-mounted'` and `overflow` lock on `document.body`, binds `window` `resize` and `document` `keydown` listeners, mutates DOM `inert`/`scrollTop`/focus/pointer-capture, calls `window.scrollTo(0, 0)`, and invokes router navigation via `useNavigate()` `[ReadingWorkspace.tsx:ReadingWorkspace]`.

## Verification
- Run: `cd frontend && npm run check`
