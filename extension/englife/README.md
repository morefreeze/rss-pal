# Extension Englife Pairing

## Overview
Implements the browser-extension pairing flow that connects an allowlisted RSS Pal web origin (`bridge-content.js`), an extension consent page (`consent.html`, `consent.css`, `consent.js`), and background session/cookie handling (`connection.js`) so users can explicitly confirm exporting `englife.space` cookies to their RSS Pal server.

## Interface
- Page-to-content-script `window.postMessage` protocol (`[bridge-content.js:window.addEventListener]`):
  - Accepts `{ source: 'rss-pal-englife-page', type: 'PING' | 'AUTHORIZE', requestId, token?, serverOrigin? }`.
  - Replies with `{ source: 'rss-pal-englife-extension', requestId, ok, code?: 'AUTHORIZATION_FAILED' }`.
- Extension runtime message channel (`channel: 'englife'`):
  - Content script forwards `{ channel: 'englife', type: 'PING' | 'AUTHORIZE', token, serverOrigin }` (`[bridge-content.js:window.addEventListener]`).
  - Consent page script sends `{ channel: 'englife', type: 'CONTEXT' | 'CONFIRM' | 'CANCEL', id }` via top-level `CONTEXT` fetch and button click listeners (`[consent.js:id]`, `[consent.js:confirmButton]`, `[consent.js:cancelButton]`).
- Background controller factory (`[connection.js:createConnection]`): exported on `globalThis.__rssPalEnglife` and `module.exports`; `createConnection({ chromeApi, fetchFn, now, randomID })` returns `{ handle, cleanup }` (`[connection.js:handle]`, `[connection.js:cleanup]`).
- Backend completion endpoint: `POST <item.origin>/api/integrations/englife/complete` with JSON `{ token, cookies }`, `credentials: 'omit'`, `redirect: 'error'`, and 45s abort timeout (`[connection.js:handle]`).
- Consent page markup, styles, and DOM hooks: `[consent.html]` defines `#destination`, `#confirm` (initially `disabled`), `#cancel`, and `#status` (`role="status"`), links `https://englife.space/en/` (`target="_blank" rel="noreferrer"`), and loads stylesheet `[consent.css]` and script `[consent.js]`; `[consent.js:id]` reads URL query `?id=<pairId>` and wires `#confirm`, `#cancel`, `#status`, and `#destination` (`[consent.js:confirmButton]`, `[consent.js:cancelButton]`, `[consent.js:status]`).

## Invariants
- Origin allowlist restricts pairing to `https://rss.morefreeze.top`, `http://localhost:5173`, and `http://127.0.0.1:5173` (`[bridge-content.js:origins]`, `[connection.js:ORIGINS]`).
- Top-frame and sender validation: `bridge-content.js` exits if `window.top !== window` or origin is not allowlisted (`[bridge-content.js:origins]`), and drops events unless `event.source === window`, `event.origin === location.origin`, and `serverOrigin === location.origin` for `AUTHORIZE` (`[bridge-content.js:window.addEventListener]`); `connection.js` requires `sender.id === chrome.runtime.id`, `sender.frameId === 0`, and matching allowlisted `sender.tab.url` / `sender.url` origins (`[connection.js:pageOrigin]`).
- Pairing session constraints: `AUTHORIZE` requires a non-empty string `token` of `<= 4096` chars; session keys `englife-pair-<id>` expire after `600000` ms (10 min); background creates an `about:blank` tab, records `tabId` in `chrome.storage.session`, then navigates to `englife/consent.html?id=<id>`, cleaning up the session key if tab creation/update fails (`[connection.js:handle]`).
- Single-use consent verification: `CONTEXT`/`CONFIRM`/`CANCEL` require `sender.frameId === 0`, exact `sender.url` and `sender.tab.url` match to `englife/consent.html?id=<id>`, and `item.tabId === sender.tab.id`; an in-memory `pending` `Set` rejects concurrent operations on the same key, and `CONFIRM`, `CANCEL`, or expired `CONTEXT` delete the session key (`[connection.js:handle]`).
- Permission and cookie scoping: `CONFIRM` requires `chrome.permissions.contains({ permissions: ['cookies'] })`, filters `chrome.cookies.getAll({ domain: 'englife.space' })` strictly to `englife.space` or `.englife.space`, strips each cookie to `{ name, value, domain, path, secure, expirationDate? }`, and fails if empty (`[connection.js:handle]`).
- Fail-closed error surface: all failures return `{ ok: false, code: 'AUTHORIZATION_FAILED' }` (`[connection.js:failure]`, `[bridge-content.js:window.addEventListener]`); `#confirm` starts `disabled` in `[consent.html]` and `[consent.js:confirmButton]` is enabled only after top-level `CONTEXT` succeeds (`[consent.js:id]`), sending `CANCEL` if `cookies` permission is denied (`[consent.js:confirmButton]`).

## Side Effects
- Registers a `window` `message` listener, forwards runtime messages, and posts origin-scoped replies (`[bridge-content.js:window.addEventListener]`).
- Reads, writes, and deletes `englife-pair-*` entries in `chrome.storage.session` (`[connection.js:handle]`, `[connection.js:cleanup]`).
- Creates and updates browser tabs (`chrome.tabs.create`, `chrome.tabs.update`), checks/requests optional `cookies` permission (`chrome.permissions.contains`, `chrome.permissions.request`), reads `englife.space` cookies (`chrome.cookies.getAll`), and sends `POST` requests to the allowlisted server (`[connection.js:handle]`, `[consent.js:confirmButton]`).
- Assigns `globalThis.__rssPalEnglife` at script load (`[connection.js:createConnection]`) and mutates consent page DOM text/button disabled states (`[consent.js:id]`, `[consent.js:confirmButton]`, `[consent.js:cancelButton]`, `[consent.js:status]`).

## Verification
- Run: `cd extension && npm run check`
