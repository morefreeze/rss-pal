# Local AI (BYOK) Client (`frontend/src/lib`)

## Overview
Manages browser-only "local AI" (Bring Your Own Key) provider configuration, strict HTTPS/host validation, CORS-verified provider presets, and direct browser-to-LLM inference over OpenAI-compatible and Anthropic APIs isolated from the backend session.

## Interface
- Configuration & inference: `[localAI.ts:LocalAIConfig]`, `[localAI.ts:localAIAccount]`, `[localAI.ts:readLocalAIConfig]`, `[localAI.ts:validateLocalAIConfig]`, `[localAI.ts:resolveLocalAIConfig]`, `[localAI.ts:saveLocalAIConfig]`, `[localAI.ts:clearLocalAIConfig]`, `[localAI.ts:clearLocalAISession]`, `[localAI.ts:callLocalAI]`.
- Provider presets: `[localAIPresets.ts:LocalAIPreset]`, `[localAIPresets.ts:LOCAL_AI_CORS_CHECKED_ON]` (`'2026-10-26'`), `[localAIPresets.ts:LOCAL_AI_PRESETS]` (14 presets: 10 CORS-verified, 4 CORS-blocked), `[localAIPresets.ts:findLocalAIPreset]`.

## Invariants
- Account scoping: `[localAI.ts:localAIAccount]` requires `localStorage['user'].id` to be a positive safe integer (else throws) and scopes storage keys as `rss-pal:local-ai:v1:${id}`.
- Storage precedence & safe write ordering: `[localAI.ts:readLocalAIConfig]` checks `sessionStorage` before `localStorage` and requires a non-empty `api_key`; `[localAI.ts:saveLocalAIConfig]` writes to the target storage before clearing the opposite storage so write failures preserve the existing key.
- URL & credential validation: `[localAI.ts:validateLocalAIConfig]` enforces an `https:` URL with no credentials, query, or hash, rejects `window.location.origin`, `localhost`, `*.localhost`, `*.local`, IPv4 literals, and bracketed IPv6 hosts, requires non-empty `api_key` and `model`, and strips trailing `/`; `[localAI.ts:resolveLocalAIConfig]` forbids reusing a saved `api_key` if normalized `base_url` changed.
- Direct inference & security invariants: `[localAI.ts:callLocalAI]` re-validates config, selects Anthropic protocol iff `findLocalAIPreset(cfg.base_url)?.protocol === 'anthropic'`, uses `30s` (`test=true`) or `180s` (`test=false`) timeouts, sends `stream: false`, `credentials: 'omit'`, `redirect: 'error'`, and `referrerPolicy: 'no-referrer'`, enforces complete stop/finish reasons when `!test`, rejects any output echoing `cfg.api_key`, and always cleans up timers/abort listeners in `finally`.
- Preset matching: `[localAIPresets.ts:findLocalAIPreset]` trims and strips trailing slashes before exact matching.

## Side Effects
- Reads `localStorage['user']` `[localAI.ts:localAIAccount]` and reads/writes/removes `sessionStorage`/`localStorage` key `rss-pal:local-ai:v1:${id}` `[localAI.ts:readLocalAIConfig]`, `[localAI.ts:saveLocalAIConfig]`, `[localAI.ts:clearLocalAIConfig]`, `[localAI.ts:clearLocalAISession]`.
- Dispatches `window.dispatchEvent(new Event('local-ai-config-changed'))` on config save or clear `[localAI.ts:saveLocalAIConfig]`, `[localAI.ts:clearLocalAIConfig]`.
- Executes direct external `POST` `fetch` to `${cfg.base_url}/messages` (Anthropic) or `${cfg.base_url}/chat/completions` (OpenAI-compatible), binds `setTimeout` / `AbortSignal` listeners, and optionally computes SHA-256 via `crypto.subtle.digest` `[localAI.ts:callLocalAI]`.

## Verification
- Run: `cd frontend && npm run check`
