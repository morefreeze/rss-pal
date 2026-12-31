# Batch subscription and feed reliability implementation plan

**Goal:** Bound initial bulk imports and handle or accurately diagnose five real feed failures.

**Architecture:** Keep RSS parsing/negotiation independent of subscription ingestion. A single bulk request allocates at most 300 slots to newly created feeds, and the database enforces those slots across ingestion paths.

**Stack:** Go, PostgreSQL, React/TypeScript.

- [ ] RSS: reproduce invalid Atom next URLs and publisher challenges with local transport fixtures; add selective XML cleanup and explicit challenge diagnostics, preserving safe routing and validator semantics. Verify with `go test ./internal/rss`.
- [ ] Policy: test the seven-day boundary, update timestamp fallback, and even split including a batch larger than 300. Wire initial filtering and post-import floor into worker and manual refresh and enforce persisted shares on writes. Cover Explore cache copies in the same initial budget.
- [ ] API and UI: add an owner-scoped bulk creation endpoint preserving duplicate/invalid-item reporting, route OPML, starter packs and onboarding multi-select to it, and expose the limit in OPML results.
- [ ] Release: verify `go test ./...`, `npm run check`, `npm run build`, production migration wiring and exact deployed commit via Deploy Tencent, then run nonmutating health and feed checks.
