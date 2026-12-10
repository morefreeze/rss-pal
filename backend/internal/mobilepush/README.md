# MobilePush

## Overview
Manages Web Push (VAPID) key generation and storage (`store.go`), device subscription enrollment and Beijing-time delivery schedules (`preferences.go`), strict push endpoint and P-256 subscription validation (`push.go`), and a background unread-article digest worker loop (`digest.go`).

## Interface
- Worker (`digest.go`): `Run(ctx context.Context, db *sql.DB)` `[digest.go:Run]`: Blocking 1-minute ticker loop claiming and delivering due unread-article push digests until `ctx` cancellation.
- Preferences (`preferences.go`): `Preferences`, `DefaultPreferences()`, `ErrInvalidPreferences`, `(Preferences).Validate()` `[preferences.go:Preferences]`, `[preferences.go:DefaultPreferences]`, `[preferences.go:ErrInvalidPreferences]`, `[preferences.go:Preferences.Validate]`.
- Push validation (`push.go`): `ValidateEndpoint(raw string) error`, `ValidSubscription(s webpush.Subscription) bool` `[push.go:ValidateEndpoint]`, `[push.go:ValidSubscription]`.
- Store (`store.go`): `Keys`, `ErrEndpointOwned`, `LoadKeys(ctx, db) (Keys, error)`, `Enrolled(ctx, db, userID, endpoint) (bool, error)`, `ReadPreferences(ctx, db, userID, endpoint) (Preferences, bool, error)`, `Enroll(ctx, db, userID, sub, p) error`, `UpdatePreferences(ctx, db, userID, endpoint, p) error`, `Remove(ctx, db, userID, endpoint) error` `[store.go:Keys]`, `[store.go:ErrEndpointOwned]`, `[store.go:LoadKeys]`, `[store.go:Enrolled]`, `[store.go:ReadPreferences]`, `[store.go:Enroll]`, `[store.go:UpdatePreferences]`, `[store.go:Remove]`.

## Invariants
- Schedule frequencies are restricted to `"daily_1"` (`[9]`), `"daily_2"` (`[9, 20]`), and `"every_3h"` (`[0, 3, 6, 9, 12, 15, 18, 21]`) in fixed `Asia/Shanghai` (UTC+8); `QuietStartHour` and `QuietEndHour` must be in `[0, 23]` (inactive when disabled or equal, supporting overnight wraparound); at least one scheduled hour must be outside quiet hours `[preferences.go:Preferences.hours]`, `[preferences.go:Preferences.quiet]`, `[preferences.go:Preferences.Validate]`, `[digest.go:beijingTime]`.
- `ValidateEndpoint` requires a valid `https` URL `<= 2048` bytes with no userinfo, no explicit port, non-root path, no fragment, and host in `{fcm.googleapis.com, updates.push.services.mozilla.com, push.apple.com, *.push.apple.com}`; `ValidSubscription` additionally requires a 22-char RawURLEncoding `Auth` (16 bytes) and an 87-char RawURLEncoding `P256dh` valid `ecdh.P256()` public key `[push.go:ValidateEndpoint]`, `[push.go:ValidSubscription]`.
- Push sender HTTP clients (10s timeout) disable redirects (`http.ErrUseLastResponse`), route `https://fcm.googleapis.com/` through proxy-capable `httpx.NewClient` and others through `httpx.NewDirectClient`, return `410 Gone` without network I/O for invalid subscriptions, and redact transport errors to `"push provider request failed"` `[push.go:newSender]`, `[push.go:sender.send]`.
- `processNext` claims one row via `SELECT ... FROM mobile_push_subscriptions WHERE due_at <= $1 ORDER BY due_at LIMIT 1 FOR UPDATE SKIP LOCKED`, advances `due_at` and commits *before* sending to avoid duplicate pushes, skips sending if `!eligibleWindow` or `now.Sub(window) >= 10m`, skips sending when `recent == 0` (advancing `checked_snapshot` in-tx), and guards post-send `checked_snapshot` updates (on 2xx) and subscription deletes (on `< 500` except `429`/`408`) by matching `(endpoint, due_at, auth, p256dh)` `[digest.go:processNext]`.
- `Enroll` enforces single-owner endpoint isolation via `INSERT ... ON CONFLICT (endpoint) DO NOTHING` plus `UPDATE ... WHERE endpoint = $1 AND user_id = $2`, returning `ErrEndpointOwned` when 0 rows are affected; `UpdatePreferences` returns `sql.ErrNoRows` if unmatched; `LoadKeys` resolves races via `INSERT ... ON CONFLICT (singleton) DO NOTHING` then re-select `[store.go:Enroll]`, `[store.go:UpdatePreferences]`, `[store.go:LoadKeys]`.

## Side Effects
- `Run` runs a 1-minute `time.Ticker` with 2-minute per-cycle timeouts, lazily generates/loads VAPID keys, runs PostgreSQL transactions reading/updating/deleting `mobile_push_subscriptions` and invoking `repository.UnreadDigest`, sends outbound HTTPS Web Push notifications (`Subscriber: "https://rss.morefreeze.top"`, TTL 300s, Topic `"rss-pal-unread"`), and logs failures via `log.Printf` `[digest.go:Run]`, `[digest.go:processNext]`, `[push.go:sender.send]`.
- Store functions generate VAPID EC keys (`webpush.GenerateVAPIDKeys`) and execute SQL reads/inserts/updates/deletes against `mobile_push_keys` and `mobile_push_subscriptions` `[store.go:LoadKeys]`, `[store.go:Enrolled]`, `[store.go:ReadPreferences]`, `[store.go:Enroll]`, `[store.go:UpdatePreferences]`, `[store.go:Remove]`.

## Verification
- Run: `cd backend && go test ./internal/mobilepush`
