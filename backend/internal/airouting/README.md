# AI Routing

## Overview
Maintains the fixed catalog of supported official AI providers and endpoints (`providers.go`), live model-list discovery and filtering, AES-256-GCM encrypted credential storage in PostgreSQL (`platform_ai_config`), optimistic-concurrency admin updates, and article-length-based routing between small and large models (`store.go`).

## Interface
- Catalog & discovery (`providers.go`): `Endpoint`, `Provider`, `Providers`, `Lookup(provider, endpoint string) (Provider, Endpoint, error)`, `Model`, `ModelList`, `ValidModel(provider, id string) bool`, `FetchModels(ctx, client, provider, endpoint, key) (ModelList, error)` `[providers.go:Providers]`, `[providers.go:Lookup]`, `[providers.go:ValidModel]`, `[providers.go:FetchModels]`.
- Store & routing (`store.go`): `ErrConflict`, `InvalidError`, `Selection`, `CredentialInput`, `Update`, `ProviderView`, `View`, `Target`, `Store`, `NewStore(db, secret, apiKey, baseURL, model) *Store`, `(*Store).View`, `(*Store).Key`, `(*Store).Save`, `(*Store).Resolve` `[store.go:ErrConflict]`, `[store.go:InvalidError]`, `[store.go:NewStore]`, `[store.go:Store.View]`, `[store.go:Store.Key]`, `[store.go:Store.Save]`, `[store.go:Store.Resolve]`.

## Invariants
- Only the hardcoded official providers/endpoints (`zai`, `openai`, `deepseek`, `bailian`, `anthropic`, `xai`) are permitted by `Lookup` `[providers.go:Providers]`, `[providers.go:Lookup]`.
- `ValidModel` rejects empty IDs, IDs `> 200` bytes, whitespace/control chars (`\r`, `\n`, `\t`, space), non-summarization substrings (`embedding`, `moderation`, `whisper`, `tts`, `dall-e`, `image`, `imagine`, `video`, `audio`, `realtime`, `transcri`, `ocr`, `asr`, `sora`), and enforces per-provider prefixes (`openai`: `gpt-`/`chatgpt-`/`o1`/`o3`/`o4` excluding `codex`/`-pro`/`deep-research`/`-search`; `zai`: `glm-`; `anthropic`: `claude-`; `deepseek`: `deepseek-`; `xai`: `grok-`; `bailian`: `qwen`/`qwq`/`deepseek-`/`glm-`/`kimi-`) `[providers.go:ValidModel]`.
- `FetchModels` requires a non-empty key, disables HTTP redirects (`http.ErrUseLastResponse`) to prevent credential leakage off-origin, requires HTTP 200, caps response reads at `4 MiB`, caps pagination at 50 pages, verifies Anthropic cursor progress and Bailian page progress, rejects `success: false`, deduplicates/sorts by `ID`, and errors if zero valid models remain `[providers.go:FetchModels]`.
- API keys are trimmed, bounded to `<= 4096` bytes with no `\r`/`\n`, and encrypted with AES-256-GCM (`sha256("rss-pal/platform-ai/v1/" + secret)`) using `provider` ID as AAD `[store.go:NewStore]`, `[store.go:Store.seal]`, `[store.go:Store.open]`, `[store.go:Store.Key]`, `[store.go:Store.Save]`.
- `Save` requires `1 <= u.Threshold <= 100000`, locks `platform_ai_config WHERE id=true FOR UPDATE`, returns `ErrConflict` on `rev != u.Revision`, rejects changing a provider's endpoint without supplying a new `APIKey` when a stored or inherited key already exists, verifies both `Small` and `Large` pass `Lookup`, `ValidModel`, and non-empty key resolution, and increments `revision` by 1 `[store.go:Store.Save]`.
- Inherited fallback API keys are usable only when `c.Inherited` is true and the endpoint's `BaseURL == s.fallback.BaseURL`; `Resolve` returns `s.fallback` when `rev == 0 && s.fallback.Provider == ""`, otherwise selects `Large` iff `length > c.Threshold` (else `Small`) and errors on an empty key `[store.go:Store.keyFor]`, `[store.go:Store.Resolve]`, `[store.go:Store.decode]`.

## Side Effects
- `FetchModels` performs outbound HTTPS `GET` requests (up to 50 pages) to provider `ModelsURL` with provider-specific auth headers (`x-api-key` + `anthropic-version: 2023-06-01` or `Authorization: Bearer`) `[providers.go:FetchModels]`.
- `View`, `Key`, and `Resolve` query `platform_ai_config` with a 3-second context timeout `[store.go:Store.load]`, `[store.go:Store.View]`, `[store.go:Store.Key]`, `[store.go:Store.Resolve]`.
- `Save` executes a 5-second database transaction acquiring a `FOR UPDATE` row lock on `platform_ai_config`, reading `crypto/rand` for AES-GCM nonces, updating `revision`/`config`/`updated_at`, and committing `[store.go:Store.Save]`, `[store.go:Store.seal]`.

## Verification
- Run: `cd backend && go test ./internal/airouting`
