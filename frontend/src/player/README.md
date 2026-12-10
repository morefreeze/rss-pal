# Global Audio Player (`frontend/src/player`)

## Overview
Provides the global podcast/audio playback React context backed by a hidden `<audio>` element, MediaSession integration, periodic backend playback-progress persistence, and media proxy URL rewriting.

## Interface
- Context & hook: `[PlayerContext.tsx:PlayableArticle]`, `[PlayerContext.tsx:PlayerProvider]`, `[PlayerContext.tsx:usePlayer]` (exposes playback state `articleId`, `title`, `feedTitle`, `src`, `duration`, `position`, `playing`, `speed`, `loading`, `error`, controls `playArticle`, `toggle`, `seek`, `skip`, `setSpeed`, `close`, and `audioRef`).
- Media URL helpers: `[mediaURL.ts:isLennyPodcastEnclosure]`, `[mediaURL.ts:playableMediaURL]`.

## Invariants
- Context boundary: `[PlayerContext.tsx:usePlayer]` throws `Error('usePlayer must be used inside <PlayerProvider>')` if called outside `<PlayerProvider>`.
- Track switching & resume safety: `[PlayerContext.tsx:PlayerProvider]` no-ops `playArticle` when `!article.media_url` or `!audioRef.current`, flushes prior article progress before switching tracks, resets resume position to `0` if backend progress has `is_completed: true`, removes any pending `loadedmetadata` resume listener before attaching a new one to prevent stale seeks, and only seeks after `loadedmetadata` fires.
- Position clamping & flushing: `[PlayerContext.tsx:PlayerProvider]` clamps `seek` to `>= 0` and `skip` to `[0, duration || Infinity]`, floors `position` via `Math.floor` before saving, and swallows persistence errors.
- Proxy URL rules: `[mediaURL.ts:isLennyPodcastEnclosure]` matches only `https://www.lennysnewsletter.com/p/...` paired with `https://api.substack.com` or same-origin `/feed/podcast/<digits>/<32-hex>.mp3` URLs without credentials; `[mediaURL.ts:playableMediaURL]` rewrites all `http://`/`https://` URLs to `/api/proxy/media?url=...` (appending `&source=...` only for Lenny podcast enclosures) and passes non-HTTP(S) URLs through unchanged.

## Side Effects
- Renders a hidden `<audio preload="metadata">` element, mutates its `src`/`playbackRate`/`currentTime`/playback state, and binds `loadedmetadata`, `timeupdate`, `play`, `playing`, `waiting`, `pause`, `ended`, and `error` listeners `[PlayerContext.tsx:PlayerProvider]`.
- Calls backend APIs `getPlayback(article.id)` on load and `putPlayback(articleId, ...)` every `10_000` ms while playing, on `pause`/`ended`/track switch/`close`/unmount `[PlayerContext.tsx:PlayerProvider]`.
- Starts/clears a `10_000` ms `window.setInterval` while playing and mutates `navigator.mediaSession.metadata` and action handlers (`play`, `pause`, `seekforward`, `seekbackward`) `[PlayerContext.tsx:PlayerProvider]`.

## Verification
- Run: `cd frontend && npm run check`
