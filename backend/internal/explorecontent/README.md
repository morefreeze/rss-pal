# explorecontent

## Overview
Implements `ArticleContentService` to fetch, validate, cache, and overlay extracted public-page article content onto `repository.ExploreArticleDetail` records using the PostgreSQL `explore_article_content` table, DB-backed leases, and exponential failure backoff.

## Interface
- Types: `ArticleContentService` `[article_content.go:ArticleContentService]`.
- Functions & methods: `NewArticleContentService(db *sql.DB, client *http.Client) *ArticleContentService` `[article_content.go:NewArticleContentService]`, `(*ArticleContentService).Overlay(ctx, d *repository.ExploreArticleDetail) error` `[article_content.go:ArticleContentService.Overlay]`, `(*ArticleContentService).Fetch(ctx, d *repository.ExploreArticleDetail, charge func() (func(), error)) error` `[article_content.go:ArticleContentService.Fetch]`.

## Invariants
- Cache lookups and updates key on `(article_id, source_url, extraction_version)` matching `rss.ArticleExtractionVersion`; `Overlay` resets `ContentStatus = "feed"`, `ContentError = ""`, `ContentRetryAt = nil` before querying `[article_content.go:ArticleContentService.Overlay]`, `[article_content.go:ArticleContentService.Fetch]`.
- `Overlay` maps expired `"fetching"` leases in-memory to `"failed"` (`"正文抓取中断，请重试"`) and enforces non-regression so cached `"fetched"` content shorter than existing `d.Content` is never overlaid `[article_content.go:ArticleContentService.Overlay]`.
- `Fetch` acquires a 60s lease with a 16-byte random hex `lease_token`, taking over only on `(source_url, extraction_version)` change, expired `"fetching"` lease, due `"failed"` retry, or cached content shorter than `explore_articles.content`; failing to acquire falls back to `Overlay` `[article_content.go:ArticleContentService.Fetch]`.
- If `charge()` returns an error after lease acquisition, `Fetch` deletes its `fetching` row matching `(article_id, source_url, lease_token)` so per-caller admission limits do not block other readers `[article_content.go:ArticleContentService.Fetch]`.
- Outbound fetches enforce a 22s timeout, a 4 MiB body cap, and `html` or `text/plain` `Content-Type` when present; `acceptableBody` requires at least 100 runes, non-regression against existing content length, and absence of anti-bot/paywall stubs when under 2000 runes `[article_content.go:ArticleContentService.Fetch]`, `[article_content.go:acceptableBody]`.
- Failures record exponential retry backoff `30s * 2^min(attempts-1, 6)` (30s–1920s); successful writes require a CAS match on `(article_id, source_url, lease_token)`, active lease, and unchanged `explore_articles.url` + `md5(content)` `[article_content.go:ArticleContentService.Fetch]`.

## Side Effects
- Queries and mutates PostgreSQL tables `explore_article_content` (`SELECT`, `INSERT ... ON CONFLICT DO UPDATE`, `UPDATE`, `DELETE`) and reads `explore_articles`, using detached 5s `context.Background()` timeouts for failure/rollback cleanup `[article_content.go:ArticleContentService.Overlay]`, `[article_content.go:ArticleContentService.Fetch]`.
- Performs outbound HTTP GET via `httpx.FetchBounded` (defaulting client to `httpx.NewClient(22 * time.Second)`) `[article_content.go:NewArticleContentService]`, `[article_content.go:ArticleContentService.Fetch]`.
- Reads 16 random bytes via `crypto/rand.Read`, invokes caller-supplied `charge()` / `release()` callbacks, and mutates caller-supplied `*repository.ExploreArticleDetail` fields `[article_content.go:ArticleContentService.Overlay]`, `[article_content.go:ArticleContentService.Fetch]`.

## Verification
- Run: `cd backend && go test ./internal/explorecontent`
