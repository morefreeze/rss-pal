# feedcatalog

## Overview
Implements `FeedCatalogService` to validate and normalize public RSS catalog entries, persist catalog mutations through `repository.FeedCatalogRepository`, and run live RSS verification checks with optimistic revision guards and sanitized failure messages.

## Interface
- Sentinel errors: `ErrCatalogInput` `[service.go:ErrCatalogInput]`, `ErrCatalogCheck` `[service.go:ErrCatalogCheck]`.
- Types & constructors: `FeedCatalogService` `[service.go:FeedCatalogService]`, `NewFeedCatalogService(repo *repository.FeedCatalogRepository, verify func(context.Context, string) error) *FeedCatalogService` `[service.go:NewFeedCatalogService]`, `CatalogRSSVerifier(base string) func(context.Context, string) error` `[service.go:CatalogRSSVerifier]`.
- Methods: `(*FeedCatalogService).Save(ctx, id, actor int, in repository.FeedCatalogInput)` `[service.go:FeedCatalogService.Save]`, `(*FeedCatalogService).Check(ctx, id, actor, revision int, publish bool)` `[service.go:FeedCatalogService.Check]`.

## Invariants
- `normalizeCatalogURL` enforces `http`/`https`, non-empty dotted hostname, no userinfo, rejects `localhost`/`*.localhost`/`*.local`/`*.internal` and private/loopback/unspecified/link-local/multicast IP literals, permits only empty/`80`/`443` ports (stripping default ports), clears fragments, defaults empty path to `"/"`, preserves raw query string, and returns `ErrCatalogInput` on violation `[service.go:normalizeCatalogURL]`.
- `Save` trims `Title`/`Category`/`Description` and requires non-empty `Title <= 200` runes, non-empty `Category <= 80` runes, `Description <= 1000` runes, normalized `URL <= 2048` bytes, `0 <= SortOrder <= 1000000`, and `Revision >= 1` for updates (`id > 0`), returning `ErrCatalogInput` otherwise `[service.go:FeedCatalogService.Save]`.
- `Check` enforces optimistic concurrency (`revision == e.Revision`, returning `repository.ErrCatalogConflict` on mismatch), bounds verification to a 30s timeout, sanitizes transport/parser errors via `catalogCheckFailure` before persisting, and returns `ErrCatalogCheck` when `publish` is requested on a failed check `[service.go:FeedCatalogService.Check]`, `[service.go:catalogCheckFailure]`.

## Side Effects
- Reads and writes catalog records via `s.Repo.Save`, `s.Repo.Get`, and `s.Repo.RecordCheck` `[service.go:FeedCatalogService.Save]`, `[service.go:FeedCatalogService.Check]`.
- Executes outbound RSS feed checks via `s.verify` (wired to `rss.NewPublicFetcher(base).CheckFeed` by `CatalogRSSVerifier`) `[service.go:CatalogRSSVerifier]`, `[service.go:FeedCatalogService.Check]`.

## Verification
- Run: `cd backend && go test ./internal/feedcatalog`
