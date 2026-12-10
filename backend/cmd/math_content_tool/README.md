# math_content_tool

## Overview
Stateless NDJSON stdin/stdout CLI helper for server-side formula and math content audits. Executes HTTP fetching and RSS/HTML content conversion (`internal/rss`, `gofeed`, `goquery`) without connecting to a database or writing files, enabling side-by-side binary comparisons against identical source HTML.

## Interface
- CLI flags and environment variables: None `[main.go:main]`.
- Protocol types: `request{Op, URL, Raw, Description string}` `[main.go:request]`, `response{Content, Raw, Error string; Items []item}` `[main.go:response]`, and `item{URL, Raw, Description string}` `[main.go:item]`.
- Entrypoint and dispatcher: `main` reads one JSON `request` per line from `os.Stdin` and encodes one JSON `response` per line to `os.Stdout` `[main.go:main]`; `run` dispatches supported `Op` values `[main.go:run]`:
  - `"fetch"`: HTTP GET `req.URL` with `User-Agent: Mozilla/5.0 (compatible; RSSPal formula repair)`, returning `{raw}` or `{error}` `[main.go:run]`.
  - `"feed_items"`: parses `req.Raw` via `gofeed.NewParser().ParseString`, returning `{items}` with `Raw` falling back to `entry.Description` when `entry.Content` is blank `[main.go:run]`.
  - `"subscription"`: runs `rss.BuildItemContent(req.Description, req.Raw, req.URL)`, returning `{content}` `[main.go:run]`.
  - `"fragment"`: runs `rss.NormalizeFeedContent(req.Raw, req.URL)`, returning `{content}` `[main.go:run]`.
  - `"page"`: parses `req.Raw` with `goquery.NewDocumentFromReader`, resolves relative URLs via `rss.ResolveURLs`, re-renders HTML, and extracts readable content via `rss.NewContentFetcher().FetchContentFromReader`, returning `{content}` `[main.go:run]`.
  - Any unknown `Op` returns `{error: "unknown operation"}` `[main.go:run]`.

## Invariants
- Input line scanner buffer is capped at 16 MiB (`scanner.Buffer(make([]byte, 4096), 16<<20)`) `[main.go:main]`.
- `"fetch"` enforces a 20-second HTTP timeout (`httpx.NewClient(20 * time.Second)`), requires HTTP status `200`, and limits response bodies to 8 MiB (`io.LimitReader(res.Body, (8<<20)+1)`, returning `"source exceeds 8 MiB"` when exceeded) `[main.go:run]`.
- Malformed JSON input lines do not crash the process; they emit `{error: ...}` on stdout and continue `[main.go:main]`.
- `"page"` always runs `rss.ResolveURLs(doc, req.URL)` before invoking `FetchContentFromReader` `[main.go:run]`.
- Never opens a database connection or writes to the filesystem `[main.go:main]`, `[main.go:run]`.

## Side Effects
- Reads NDJSON lines from `os.Stdin` and writes NDJSON lines to `os.Stdout` `[main.go:main]`.
- Executes outbound HTTP GET requests to `req.URL` when `req.Op == "fetch"` `[main.go:run]`.
- Writes encoder or scanner errors to `os.Stderr` and exits with status `1` `[main.go:main]`.

## Verification
- Run: `cd backend && go test ./cmd/math_content_tool`
