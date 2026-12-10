# youtuberelay

## Overview
Resolves YouTube video metadata (defaulting to a `yt-dlp` subprocess), selects bitrate-capped adaptive MP4/M4A or progressive MP4 formats hosted on `googlevideo.com`, probes MP4 `ftyp`/`moov`/`sidx` byte ranges to synthesize static DASH MPD manifests, and manages ticketed in-memory relay sessions that proxy upstream `GET`/`HEAD` byte-range requests with one-time `403`/`410` URL refresh.

## Interface
- Constants & sentinels: `MaxCombinedKbps` (`4000.0`) `[types.go:MaxCombinedKbps]`, `ErrInvalidVideoID` `[types.go:ErrInvalidVideoID]`, `ErrResolveFailed` `[types.go:ErrResolveFailed]`, `ErrNoCompatibleMedia` `[types.go:ErrNoCompatibleMedia]`, `ErrCapacity` `[types.go:ErrCapacity]`, `ErrSessionNotFound` `[types.go:ErrSessionNotFound]`, `ErrInvalidRange` `[types.go:ErrInvalidRange]`, `ErrUpstream` `[types.go:ErrUpstream]`, `ErrMP4Incomplete` `[mp4.go:ErrMP4Incomplete]`, `StreamKind` (`StreamVideo`, `StreamAudio`, `StreamProgressive`) `[service.go:StreamKind]`.
- Metadata & format types: `Format` `[types.go:Format]`, `VideoInfo` `[types.go:VideoInfo]`, `Selection` `[types.go:Selection]`, `ResolvedMedia` `[types.go:ResolvedMedia]`, `ByteRange` `[mp4.go:ByteRange]`, `MP4IndexRanges` `[mp4.go:MP4IndexRanges]`.
- Parsing, selection & manifest generation: `ParseMP4IndexRanges(prefix []byte)` `[mp4.go:ParseMP4IndexRanges]`, `SelectFormats(info VideoInfo, maxCombinedKbps float64)` `[selector.go:SelectFormats]`, `GenerateMPD(ticket string, durationSeconds float64, selection Selection, videoRanges, audioRanges MP4IndexRanges)` `[mpd.go:GenerateMPD]`.
- Resolver: `CommandRunner` `[resolver.go:CommandRunner]`, `YTDLPResolver` `[resolver.go:YTDLPResolver]`, `NewYTDLPResolver()` `[resolver.go:NewYTDLPResolver]`, `(*YTDLPResolver).Resolve(ctx, videoID)` `[resolver.go:YTDLPResolver.Resolve]`.
- Relay service: `Resolver` `[service.go:Resolver]`, `StartRequest` `[service.go:StartRequest]`, `Playback` `[service.go:Playback]`, `ServiceOptions` `[service.go:ServiceOptions]`, `Service` `[service.go:Service]`, `NewService(options)` `[service.go:NewService]`, `(*Service).Start(ctx, req)` `[service.go:Service.Start]`, `(*Service).Manifest(ticket)` `[service.go:Service.Manifest]`, `(*Service).Open(ctx, method, ticket, kind, rangeHeader, ifRange)` `[service.go:Service.Open]`, `(*Service).Close()` `[service.go:Service.Close]`.

## Invariants
- Video IDs must match `^[A-Za-z0-9_-]{11}$` (`ErrInvalidVideoID` otherwise) `[resolver.go:youtubeIDPattern]`; relay tickets are 32 random bytes base64url-encoded to 43 chars matching `^[A-Za-z0-9_-]{43}$` `[service.go:newTicket]`, `[mpd.go:ticketPattern]`.
- Default upstream allowlist permits only `https` URLs on `googlevideo.com` or `*.googlevideo.com`, enforced across format selection, session start, refresh, prefix probing, and upstream open `[selector.go:safeMediaURL]`, `[service.go:Service.selectionAllowed]`, `[service.go:Service.openUpstream]`.
- `YTDLPResolver` caps stdout at 16 MiB and stderr at 64 KiB, defaults timeout to 45s, and requires decoded `info.ID == videoID && info.Duration > 0` `[resolver.go:maxResolverOutput]`, `[resolver.go:YTDLPResolver.Resolve]`.
- `SelectFormats` defaults non-positive bitrate caps to `4000.0` kbps, requires adaptive video (`mp4`, `avc1`, `acodec == "none"`, `720 <= Height <= 1080`, `FPS <= 30`) + adaptive audio (`m4a`/`mp4`, `vcodec == "none"`, `mp4a`) within combined cap, or falls back to progressive (`mp4`, `avc1`, `mp4a`, `0 < Height <= 720`, `FPS <= 30`), returning `ErrNoCompatibleMedia` if neither exists `[selector.go:SelectFormats]`, `[selector.go:adaptiveVideoCompatible]`, `[selector.go:adaptiveAudioCompatible]`, `[selector.go:progressiveCompatible]`.
- `ParseMP4IndexRanges` scans at most 64 top-level boxes, requires `ftyp`, `moov`, and `sidx`, and returns `ErrMP4Incomplete` on truncated buffers `[mp4.go:ParseMP4IndexRanges]`; `Service.Start` probes 1 MiB first and retries once at 4 MiB on `ErrMP4Incomplete`, falling back to progressive mode when probing fails and a progressive format exists `[service.go:Service.Start]`, `[service.go:Service.probeFormat]`.
- `Service` enforces `len(sessions) + pending < maxSessions` (default `MaxSessions = 2`, `IdleTTL = 10m`, `AbsoluteTTL = 6h`), reuses active sessions by `<UserID>:<ArticleID>` owner key, expires sessions exceeding idle or absolute TTL, and returns a defensive copy from `Manifest` (or `ErrSessionNotFound` for progressive-only/missing sessions) `[service.go:NewService]`, `[service.go:Service.Start]`, `[service.go:Service.cleanupExpiredLocked]`, `[service.go:Service.Manifest]`.
- `Service.Open` permits only `GET`/`HEAD` and single byte ranges matching `^bytes=(?:[0-9]+-[0-9]*|-[0-9]+)$` (`ErrInvalidRange` otherwise), forces `Accept-Encoding: identity`, forwards only `User-Agent`/`Referer`/`Origin` from format headers, and refreshes upstream URLs at most once per session on `403`/`410` (requiring all previously selected format IDs to reappear and pass `upstreamAllowed`) `[service.go:Service.Open]`, `[service.go:singleRangePattern]`, `[service.go:Service.refresh]`.

## Side Effects
- Reads `YOUTUBE_POT_PROVIDER_URL` from the environment `[resolver.go:NewYTDLPResolver]`.
- Executes `yt-dlp` (or configured `Binary`) as a subprocess with `--js-runtimes deno` and optional POT provider extractor args `[resolver.go:execCommandRunner.Output]`.
- Performs outbound HTTP `GET`/`HEAD` requests to upstream media URLs during prefix probing and stream proxying `[service.go:Service.fetchPrefix]`, `[service.go:Service.openUpstream]`.
- Mutates in-memory session maps (`sessions`, `byOwner`, `pending`) under `sync.Mutex` (`s.mu`) and runs a background 1-minute cleanup ticker goroutine until `Close()` `[service.go:NewService]`, `[service.go:Service.cleanupLoop]`, `[service.go:Service.Close]`.
- Reads 32 bytes from `crypto/rand` per new session ticket `[service.go:newTicket]`.

## Verification
- Run: `cd backend && go test ./internal/youtuberelay`
