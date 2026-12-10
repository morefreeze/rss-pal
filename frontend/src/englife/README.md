# Englife Extension Bridge (`frontend/src/englife`)

## Overview
Implements the same-origin `window.postMessage` RPC bridge used by the web app to detect (`PING`) and authorize (`AUTHORIZE`) the `rss-pal-englife-extension` browser extension.

## Interface
- `[bridge.ts:englifeBridge]` — `(type: 'PING' | 'AUTHORIZE', data?: { token: string; serverOrigin: string }) => Promise<{ ok: boolean }>`.

## Invariants
- Accepts responses only when `event.source === window`, `event.origin === location.origin`, `event.data?.source === 'rss-pal-englife-extension'`, and `event.data?.requestId` matches the request's `crypto.randomUUID()` correlation ID `[bridge.ts:englifeBridge]`.
- Enforces a `5000` ms response timeout, rejecting with `Error('EXTENSION_UNAVAILABLE')` and always removing the `message` listener on either timeout or matched response `[bridge.ts:englifeBridge]`.
- Coerces the resolved response strictly to `{ ok: event.data.ok === true }` `[bridge.ts:englifeBridge]`.

## Side Effects
- Registers and removes a `window` `'message'` event listener and a `5000` ms `window.setTimeout` timer `[bridge.ts:englifeBridge]`.
- Calls `crypto.randomUUID()` and sends a same-origin `window.postMessage({ source: 'rss-pal-englife-page', type, requestId, ...data }, location.origin)` `[bridge.ts:englifeBridge]`.

## Verification
- Run: `cd frontend && npm run check`
