# YouTube Extension Bridge & MPD Builder (`frontend/src/youtube`)

## Overview
Implements the browser-side `window.postMessage` client protocol for detecting and querying the RSS Pal YouTube browser extension with strict runtime schema validation, alongside an ISO-BMFF MPEG-DASH MPD XML generator for resolved adaptive video/audio tracks.

## Interface
- Extension bridge protocol & types: `[bridge.ts:ByteRange]`, `[bridge.ts:AdaptiveTrack]`, `[bridge.ts:ProgressiveTrack]`, `[bridge.ts:BrowserPlayback]`, `[bridge.ts:MIN_YOUTUBE_BRIDGE_VERSION]` (`'1.8.4'`), `[bridge.ts:YouTubeBridgeErrorCode]`, `[bridge.ts:YouTubeBridgeError]`, `[bridge.ts:detectYouTubeBridge]`, `[bridge.ts:resolveYouTubePlayback]`.
- MPEG-DASH manifest serializer: `[mpd.ts:buildYouTubeMpd]`.

## Invariants
- Strict origin & exact-key message validation: `[bridge.ts:detectYouTubeBridge]` and `[bridge.ts:resolveYouTubePlayback]` accept messages only when `event.source === window` and `event.origin === window.location.origin`, and verify exact own keys via `Reflect.ownKeys` (rejecting extra or symbol keys).
- Version & video ID checks: `[bridge.ts:detectYouTubeBridge]` validates strict semver (no leading zeros) and sets `compatible: true` iff `version >= '1.8.4'`; `[bridge.ts:resolveYouTubePlayback]` validates `videoId` against `/^[A-Za-z0-9_-]{11}$/` and correlates responses by `requestId`.
- Playback payload hardening: `[bridge.ts:resolveYouTubePlayback]` enforces future `expiresAt` (`<= 64` chars), `quality` in `[1, 4320]`, `https:` `googlevideo.com` / `*.googlevideo.com` URLs on `/videoplayback` without credentials (`<= 16384` chars), bounded byte ranges (`[0, 64 MiB - 1]`, `end >= start`, span `<= 16 MiB`), bounded MIME/codec/bitrate/duration/dimension/rate metadata, single settlement (`settled`), idempotent cancel (`cancelPosted`), `AbortError` on abort, `EXTENSION_UNAVAILABLE` on timeout, and `INTERNAL_ERROR` on malformed payloads.
- XML manifest validity: `[mpd.ts:buildYouTubeMpd]` requires `playback.mode === 'dash'` with both `video` and `audio` tracks, validates non-empty strings, positive safe integers, and valid byte ranges, rejects invalid XML 1.0 characters, escapes XML entities, and derives `mediaPresentationDuration` from `Math.max(video.durationMs, audio.durationMs)`.

## Side Effects
- `[bridge.ts:detectYouTubeBridge]` posts `RSS_PAL_YOUTUBE_BRIDGE_PING` via `window.postMessage` to `window.location.origin`, attaches/removes a `window` `'message'` listener, and schedules/clears a timeout (`600` ms default).
- `[bridge.ts:resolveYouTubePlayback]` calls `crypto.randomUUID()`, posts `RSS_PAL_YOUTUBE_RESOLVE_REQUEST` (and `RSS_PAL_YOUTUBE_RESOLVE_CANCEL` on abort/timeout) via `window.postMessage` to `window.location.origin`, attaches/removes `window` `'message'` and `AbortSignal` `'abort'` listeners, and manages a timeout (`50000` ms default).

## Verification
- Run: `cd frontend && npm run check`
