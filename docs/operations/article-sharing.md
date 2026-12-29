# Article sharing contract

Detail sink for the root `CLAUDE.md` / `AGENTS.md`. Design rationale:
[`docs/superpowers/specs/2026-09-08-single-article-external-sharing-design.md`](../superpowers/specs/2026-09-08-single-article-external-sharing-design.md).

## Routes

- Owner-scoped management routes are `POST /api/articles/:id/shares`, `GET /api/articles/:id/shares`, and idempotent `DELETE /api/articles/:id/shares/:share_id`. Multiple links per article are supported and management responses report `active`, `expired`, or `revoked`.
- Public routes are `GET /api/share/:token` for the immutable allowlisted snapshot and `GET /api/share/:token/assets/:asset` for token-protected local PDF assets. All invalid, unknown, tampered, expired, revoked, and database-failure cases use the same public 404. Both responses are `no-store`; page and asset limits are independently 60/minute/IP and 240/minute/IP.

## Tokens

`SHARE_SECRET` signs versioned tokens, must be at least 32 bytes, and is deliberately independent from `JWT_SECRET`. Legacy compatibility accepts only exactly eight ASCII alphanumeric characters, hashes them with SHA-256 for lookup, and migration 039 grants migrated links a 30-day grace period.

## Snapshot boundary

Snapshots never expose ownership, feed URL, reader state, editor notes, processing errors, or manual tags. Remote media bytes are not archived; only their safe snapshot metadata is retained. Local PDF image references are rewritten to the token-protected asset route.

## Registration and authentication

Active share links are reusable registration invitations. Authentication links preserve `share=s:<short_code>` or `share=t:<token>` through login/register; registration accepts exactly one of `code` and `share_ref`, verifies proof and admission budgets, verifies token signatures, and checks active share status under a transaction lock. New accounts are ordinary users with no inherited owner privileges.

Public-reader authentication links use normalized `intent=use` or `intent=subscribe&source=...`; no caller-controlled `next` is honored. After login/registration, a safe subscription source is prefilled and previewed exactly once but never auto-subscribed.

`SHORT_SHARE_ORIGIN` must be exactly `https://r.morefreeze.top`; Nginx and the SPA confine that host to 12-character Base62 short-share reads
(see [`README.md#Global Invariants`](../../README.md)).
