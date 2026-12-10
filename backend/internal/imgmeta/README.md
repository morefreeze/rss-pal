# imgmeta

## Overview
Probes remote image URLs using SSRF-validated, range-bounded HTTP GET requests to decode intrinsic pixel dimensions (`Width`, `Height`) from GIF, JPEG, PNG, and WebP headers without downloading full image payloads.

## Interface
- Types: `Dimensions` (`Width`, `Height`) `[probe.go:Dimensions]`, `Prober` (`Validate`, `Client`) `[probe.go:Prober]`.
- Functions & methods: `New() *Prober` `[probe.go:New]`, `(*Prober).Probe(ctx, rawURL)` `[probe.go:Prober.Probe]`, `Probe(ctx, rawURL)` `[probe.go:Probe]`.

## Invariants
- `Prober.Probe` fails if `p.Validate == nil || p.Client == nil`, validates `rawURL` via `p.Validate`, applies a 15s context timeout (`probeTimeout`), and sends `Range: bytes=0-65535` (`peekBytes = 64 KiB`), `Referer: <scheme>://<host>/`, and `User-Agent: httpx.UserAgent` `[probe.go:probeTimeout]`, `[probe.go:peekBytes]`, `[probe.go:Prober.Probe]`.
- Accepts only HTTP `200` or `206`, rejects non-empty `Content-Type` values lacking the `"image/"` prefix, reads at most 64 KiB via `io.LimitReader`, and requires decoded `Width > 0 && Height > 0` `[probe.go:Prober.Probe]`.
- Package-level `Probe` lazily initializes `defaultProber` without synchronization (`if defaultProber == nil { defaultProber = New() }`) `[probe.go:Probe]`, `[probe.go:defaultProber]`.

## Side Effects
- Executes outbound HTTP GET requests via `p.Client.Do` (defaulting to `httpx.NewClient(15 * time.Second)`) `[probe.go:New]`, `[probe.go:Prober.Probe]`.
- Lazily mutates package-level `defaultProber` on first call to `Probe` `[probe.go:Probe]`, `[probe.go:defaultProber]`.
- Registers GIF, JPEG, PNG, and WebP decoders in Go's global `image` registry via blank imports `[probe.go:import]`.

## Verification
- Run: `cd backend && go test ./internal/imgmeta`
