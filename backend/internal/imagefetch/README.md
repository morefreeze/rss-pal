# ImageFetch

## Overview
Resolves local PDF-extracted article images directly on disk or fetches remote article images through an SSRF-validated HTTP client, decodes (JPEG/PNG/GIF/WebP), optionally downscales, and atomically caches them as JPEG files under `<Dir>/<articleID>/<idx>.jpg`, alongside TTL-based cache cleanup.

## Interface
- `Config` `[imagefetch.go:Config]`: Configuration struct (`Dir`, `LocalArticleImagesDir`, `MaxLongSide`, `TTL`, `Validate func(raw string) (*url.URL, error)`, `Client *http.Client`).
- `FetchAndStore(ctx context.Context, articleID int, urls []string, cfg Config) (paths []string, gotURLs []string, err error)` `[imagefetch.go:FetchAndStore]`: Resolves local article images or downloads/resizes/caches remote images, returning 1:1 aligned `(paths, gotURLs)` slices while skipping per-URL failures.
- `CleanupExpired(ctx context.Context, cfg Config) (int, error)` `[imagefetch.go:CleanupExpired]`: Removes regular files older than `cfg.TTL` inside immediate subdirectories of `cfg.Dir` and removes emptied subdirectories, returning the removed file count.

## Invariants
- `FetchAndStore` requires non-empty `cfg.Dir`, defaults `MaxLongSide` to `1024` and `Client` to `httpx.NewClient(30 * time.Second)`, and maintains 1:1 index alignment between `paths` and `gotURLs` by omitting failed URLs from both slices `[imagefetch.go:FetchAndStore]`.
- URLs matching `^/api/articles/(\d+)/images/(\d+)\.([a-z0-9]+)$` resolve directly to `<LocalArticleImagesDir>/<m[1]>/<m[2]>.<m[3]>` (using the URL's article ID), require non-empty `LocalArticleImagesDir` and an existing non-empty file, and are never copied or mutated `[imagefetch.go:fetchOne]`, `[imagefetch.go:localArticleImageRE]`.
- Remote URLs must pass `cfg.Validate` (default `httpx.ValidateURL`); cache hits (`Size() > 0`) refresh mtime and skip network download; remote responses must be HTTP 2xx and `<= 10 MiB` (`maxDownload`); writes are atomic via `<dest>.tmp` → `jpeg.Encode` (quality 85) → `Close` → `os.Rename` with `.tmp` removed on error `[imagefetch.go:fetchOne]`.
- `resizeIfNeeded` downscales with `draw.BiLinear` only when `max(w, h) > maxLongSide`, preserving aspect ratio and clamping dimensions to `>= 1` `[imagefetch.go:resizeIfNeeded]`.
- `CleanupExpired` requires non-empty `cfg.Dir` and `cfg.TTL > 0`, returns `(0, nil)` when `cfg.Dir` does not exist, inspects only immediate subdirectories of `cfg.Dir` (never `LocalArticleImagesDir`), deletes only non-directory files older than `now - cfg.TTL`, removes a subdirectory only when `remaining == 0`, and honors `ctx.Done()` between subdirectories `[imagefetch.go:CleanupExpired]`.

## Side Effects
- Package-level blank imports globally register `golang.org/x/image/webp`, `image/gif`, and `image/png` image decoders `[imagefetch.go:16-20]`.
- Performs outbound HTTP `GET` requests with `User-Agent: httpx.UserAgent` and origin `Referer`, performs filesystem operations (`os.Stat`, `os.MkdirAll`, `os.Chtimes`, `os.Create`, `os.Rename`, `os.Remove`, `os.ReadDir`), and logs per-image or cleanup errors via `log.Printf` `[imagefetch.go:FetchAndStore]`, `[imagefetch.go:fetchOne]`, `[imagefetch.go:CleanupExpired]`.

## Verification
- Run: `cd backend && go test ./internal/imagefetch`
