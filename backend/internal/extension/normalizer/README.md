# Extension Normalizer

## Overview
Defines the browser-extension ingest request/response contracts, the `Normalizer` interface for converting site-specific adapter payloads into `*model.Article` records, and `TwitterNormalizer` for translating `twitter:*` tweet payloads via `internal/rss` formatting and reading-metrics helpers.

## Interface
- `IngestRequest` `[types.go:IngestRequest]`: JSON payload struct for `POST /api/extension/ingest` carrying `SourceKind`, `SourceID`, `SourceName`, and `Items []json.RawMessage`.
- `IngestResponse` `[types.go:IngestResponse]`: JSON response struct reporting `Accepted`, `Skipped`, `Errors`, and optional `FeedID`/`FeedName`.
- `Normalizer` `[types.go:Normalizer]`: Interface defining `SourceKindPrefix() string` and `Normalize(raw json.RawMessage, feed *model.Feed) (*model.Article, error)`.
- `TweetItem` `[types.go:TweetItem]`: Adapter payload struct matching browser extension Twitter payloads (`ID`, `Author`, `DisplayName`, `Text`, `CreatedAt`, `URL`, `MediaURLs`, `QuotedURL`, `Likes`, `Retweets`, `Replies`, `Views`).
- `TwitterNormalizer` / `NewTwitterNormalizer()` `[twitter.go:TwitterNormalizer]`, `[twitter.go:NewTwitterNormalizer]`: Stateless `Normalizer` implementation for `twitter:*` sources.
- `(*TwitterNormalizer).SourceKindPrefix()` `[twitter.go:TwitterNormalizer.SourceKindPrefix]`: Returns `"twitter:"`.
- `(*TwitterNormalizer).Normalize(raw json.RawMessage, feed *model.Feed)` `[twitter.go:TwitterNormalizer.Normalize]`: Decodes `TweetItem`, builds `*rss.TweetCapture`, and returns a populated `*model.Article` using `rss.BuildTweetTitle`, `rss.BuildTweetContent`, and `rss.ComputeMetrics`.

## Invariants
- `Normalize` returns a wrapped `"decode tweet: %w"` error if `json.Unmarshal` fails `[twitter.go:TwitterNormalizer.Normalize]`.
- Both `item.URL` and `item.ID` must be non-empty; otherwise `Normalize` returns `"tweet missing url or id"` `[twitter.go:TwitterNormalizer.Normalize]`.
- `TweetCapture.Quote` is populated only when `item.QuotedURL != ""` `[twitter.go:TwitterNormalizer.Normalize]`.
- `Article.PublishedAt` is `nil` when `item.CreatedAt.IsZero()`, and otherwise points to a copy of `item.CreatedAt` `[twitter.go:TwitterNormalizer.Normalize]`.
- Normalized articles always have `FeedID: feed.ID`, `IsClip: true`, `Kind: "tweet"`, and `WordCount`/`ReadingMinutes` computed from the rendered content; engagement counters (`Likes`, `Retweets`, `Replies`, `Views`) are decoded into `TweetItem` but not copied onto `model.Article` `[twitter.go:TwitterNormalizer.Normalize]`.
- `TwitterNormalizer.SourceKindPrefix` is fixed to `"twitter:"` `[twitter.go:TwitterNormalizer.SourceKindPrefix]`.

## Side Effects
- None

## Verification
- Run: `cd backend && go test ./internal/extension/normalizer`
