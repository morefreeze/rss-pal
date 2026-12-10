# AI Usage

## Overview
Wraps streaming (SSE) and non-streaming AI HTTP response bodies to capture provider-reported token usage (`usage.go`), calculates USD cost estimates for priced models, persists usage rows to PostgreSQL (`ai_token_usage`), and queries aggregated usage and cost snapshots (`store.go`).

## Interface
- Usage capture & pricing (`usage.go`): `Record`, `Price`, `PriceFor(r Record) (Price, bool)`, `(Price).Cost(r Record) float64`, `Capture(body io.ReadCloser, stream bool, r Record, done func(Record)) io.ReadCloser` `[usage.go:Record]`, `[usage.go:Price]`, `[usage.go:PriceFor]`, `[usage.go:Price.Cost]`, `[usage.go:Capture]`.
- Persistence & reporting (`store.go`): `Recorder(db *sql.DB) func(Record)`, `ModelCost`, `Rate`, `Summary`, `Snapshot(ctx context.Context, db *sql.DB, start, end time.Time) (Summary, error)` `[store.go:Recorder]`, `[store.go:ModelCost]`, `[store.go:Rate]`, `[store.go:Summary]`, `[store.go:Snapshot]`.

## Invariants
- `PriceFor` currently prices `api.z.ai` models `glm-5.3-flash` (`0.15/0.03/0.50` USD per 1M input/cached/output tokens) and `glm-5.3` (`1.4/0.26/4.4` USD per 1M); `Price.Cost` bills `(Input - Cached)` at `Input` rate and `Cached` at `Cached` rate `[usage.go:PriceFor]`, `[usage.go:Price.Cost]`.
- `Capture` caps transient buffered response payload at `8 MiB` (`maxPayload`), discarding pending bytes and setting `overflow = true` if exceeded, and uses `sync.Once` in `Close` so underlying `Close()` and `done(record)` execute at most once `[usage.go:Capture]`, `[usage.go:capture.Read]`, `[usage.go:capture.Close]`.
- Usage parsing marks `record.Known = true` only when JSON contains non-nil `usage.prompt_tokens` and `usage.completion_tokens` with `Input >= 0`, `Output >= 0`, `Cached >= 0`, and `Cached <= Input`; non-empty response `model` overrides `record.Model` `[usage.go:capture.parseLine]`, `[usage.go:capture.parse]`.
- `Recorder` persists under an independent `context.Background()` with a 2-second timeout so caller disconnects do not abort writes, writes SQL `NULL` for unknown token counts, unpriced rates, or missing `cost_usd`, and logs without propagating DB errors `[store.go:Recorder]`.
- `Snapshot` always sets `Currency = "USD"`, reports UTC-day spend up to `end` inclusive in `Today`, and aggregates `Models` grouped and ordered by `(provider, model)` over `at >= start AND at <= end` `[store.go:Snapshot]`.

## Side Effects
- `Capture`'s wrapped `Close()` closes the underlying HTTP response body and synchronously invokes `done(record)` `[usage.go:capture.Close]`.
- `Recorder` inserts rows into `ai_token_usage` (2s timeout) and logs persistence errors via `log.Printf` `[store.go:Recorder]`.
- `Snapshot` executes 3 SQL `SELECT` queries against `ai_token_collection` and `ai_token_usage` `[store.go:Snapshot]`.

## Verification
- Run: `cd backend && go test ./internal/aiusage`
