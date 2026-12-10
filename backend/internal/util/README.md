# util

## Overview
Provides pure URL canonicalization helpers used for article deduplication (`NormalizeURL`) and clip capture (`NormalizeURLKeepFragment`), stripping known tracking query parameters, lowercasing hosts, and canonicalizing Twitter/X hosts and status permalinks.

## Interface
- `NormalizeURL(raw string) string` `[urlnorm.go:NormalizeURL]`: canonicalizes URL and clears fragments.
- `NormalizeURLKeepFragment(raw string) string` `[urlnorm.go:NormalizeURLKeepFragment]`: canonicalizes URL while preserving `Fragment`/`RawFragment`.

## Invariants
- Returns `raw` unchanged if `url.Parse` fails or if `u.Scheme == ""` or `u.Host == ""` `[urlnorm.go:NormalizeURL]`, `[urlnorm.go:NormalizeURLKeepFragment]`.
- Strips query parameters with prefix `"utm_"` or exact match in `trackingParamsExact` (`gclid`, `fbclid`, `msclkid`, `yclid`, `igshid`, `mc_cid`, `mc_eid`, `_hsenc`, `_hsmi`, `ref`, `ref_src`) and re-encodes remaining query keys `[urlnorm.go:trackingParamsExact]`, `[urlnorm.go:NormalizeURL]`, `[urlnorm.go:NormalizeURLKeepFragment]`.
- Lowercases `u.Host`, preserves scheme, path case, and trailing slash, maps `twitter.com`/`www.twitter.com`/`mobile.twitter.com`/`www.x.com` to `x.com`, and clears all query parameters on `x.com` single-tweet paths matching `^/[A-Za-z0-9_]{1,15}/status/[0-9]+/?$` `[urlnorm.go:twitterStatusPathRe]`, `[urlnorm.go:NormalizeURL]`, `[urlnorm.go:NormalizeURLKeepFragment]`.
- `NormalizeURL` always clears `u.Fragment` and `u.RawFragment`, whereas `NormalizeURLKeepFragment` preserves them `[urlnorm.go:NormalizeURL]`, `[urlnorm.go:NormalizeURLKeepFragment]`.

## Side Effects
- None (uses read-only package globals `trackingParamsExact` and `twitterStatusPathRe`) `[urlnorm.go:trackingParamsExact]`, `[urlnorm.go:twitterStatusPathRe]`.

## Verification
- Run: `cd backend && go test ./internal/util`
