# sourcedirectory

## Overview
Exposes the public RSSHub/Folo route catalog backed by an embedded normalized JSON snapshot (`snapshot.json`) and an in-memory `Service` that serves snapshots immediately while lazily triggering bounded background refreshes from `SourceURL`. Also provides `Normalize` to whitelist-project and sanitize raw upstream RSSHub route JSON into deterministic `Directory` structures.

## Interface
- Constants: `SourceURL` (`"https://docs.rsshub.app/routes.json"`) `[directory.go:SourceURL]`.
- Data types: `Directory` `[directory.go:Directory]`, `Platform` `[directory.go:Platform]`, `Route` `[directory.go:Route]`, `Parameter` `[directory.go:Parameter]`, `Option` `[directory.go:Option]`, `TopFeed` `[directory.go:TopFeed]`.
- Normalization & service API: `Normalize(data []byte, fetchedAt time.Time) (Directory, error)` `[directory.go:Normalize]`, `Service` `[directory.go:Service]`, `New() *Service` `[directory.go:New]`, `(*Service).Get() Directory` `[directory.go:Service.Get]`.
- Subdirectories:
  - `cmd`: [./cmd/README.md](./cmd/README.md) - Standalone CLI utilities for syncing and normalizing the checked-in source directory snapshot.

## Invariants
- Embedded `snapshot.json` must decode to a `Directory` with `PlatformCount > 0 && RouteCount > 0`; `New()` panics if validation fails `[directory.go:embedded]`, `[directory.go:New]`.
- `Normalize` enforces strict field whitelisting, rejects invalid/empty JSON, missing platform routes, invalid route paths, or zero total routes, sets `Route.ID = namespace + ":" + key` and `Route.Path = paths[0]`, filters out `TopFeeds` with non-empty `ownerUserId != "null"`, and sorts routes by `ID` ascending and platforms by `Heat` descending then `ID` ascending `[directory.go:Normalize]`, `[directory.go:unique]`.
- `safeURL` and `safeExample` permit only `http`/`https` (and `rsshub` with validated namespace host when `allowRSSHub` is true), reject userinfo/opaque URLs, block `localhost`/`*.localhost`/`*.local`/`*.internal`/`*.lan` and non-global/private/loopback/link-local IP literals, and reject URLs containing sensitive query parameter names (`token`, `secret`, `password`, `passwd`, `cookie`, `credential`, `authorization`, `api_key`, `apikey`, `access_key`, `auth`) `[directory.go:safeURL]`, `[directory.go:safeExample]`, `[directory.go:namespacePattern]`.
- `Service` enforces a 24-hour snapshot TTL (`ttl`), marks expired or failed snapshots `Stale = true`, allows at most one concurrent background refresh with a 5-minute retry backoff, uses a 20s timeout with redirects disabled (`http.ErrUseLastResponse`), requires HTTP 200 and response size `<= 20 MiB` (`maxBytes`), and retains the previous snapshot on refresh failure `[directory.go:maxBytes]`, `[directory.go:ttl]`, `[directory.go:New]`, `[directory.go:Service.Get]`, `[directory.go:Service.refresh]`.

## Side Effects
- Embeds `snapshot.json` at compile time via `//go:embed snapshot.json` `[directory.go:snapshot]`.
- `New()` panics if the embedded snapshot is invalid `[directory.go:New]`.
- `Service.Get()` acquires `s.mu`, reads wall-clock time, mutates `s.refreshing`/`s.nextAttempt`, and spawns a background goroutine executing `Service.refresh()` `[directory.go:Service.Get]`.
- `Service.refresh()` executes an outbound HTTP `GET` to `SourceURL` and updates `s.directory`/`s.failed` under `s.mu` `[directory.go:Service.refresh]`.

## Verification
- Run: `cd backend && go test ./internal/sourcedirectory/...`
