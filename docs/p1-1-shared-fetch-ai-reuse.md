# P1-1 public fetch and default AI reuse

Scheduled RSS subscriptions to an administrator-published public catalog URL
share one parsed fetch for two minutes within a worker process. Identity folds
scheme/host case, default ports and fragments, preserving path case. Credential
URLs and all query-bearing URLs are excluded conservatively. There is no
per-subscription header/cookie field in the current model; adding one requires
updating the eligibility gate before allowing reuse.

The shared GET omits subscriber validators so a new subscriber cannot receive
another subscriber's 304. Each caller receives a separate parsed snapshot and
uses its own feed ID, GUID deduplication, bounded ingestion, fetch status and
retry state. Retained fetch data is bounded to 32 MiB, expires in two minutes,
and never retains failures. Ordinary `Fetch`, including manual refresh and
preview, remains unchanged. HTML and provider-managed subscriptions are excluded.

Only background default text summaries and classifications enter the shared AI
pool. Eligibility comes from stored article/feed ownership and user settings:
no selected template (including system style templates), no personal AI config,
no clip/child article, and both safe article URL and published public source.
Language/style overrides are represented by selected prompt templates in the
current schema. Background summaries now honor a selected template and bind its
provenance; those requests always call the provider independently. Vision and
interactive/manual AI paths stay independent and do not publish to the pool.

Keys bind normalized source/article URLs, exact title/content, operation,
selected provider/model, reasoning policy, summary policy/prompt versions, and
classification vocabulary. Routing is pinned before generation. Shared records
expire after seven days, with bounded expired-record cleanup on writes. Fixed
process-local lock stripes coalesce concurrent default generation; separate
worker processes can still generate the same cold key concurrently. Stored
results survive worker restarts. No historical tenant output is backfilled.

Each destination retains its existing article lease/CAS and classification
completion flow. Rehydration restores the title CAS input without changing the
original generation provenance. Eligibility is rechecked after waiting and
before publication. Personal reader state, tags assigned by users, notes, and
owner IDs are never copied. Pool access requires the existing worker RLS bypass;
ordinary authenticated app transactions cannot read or insert pool records.

## Integration

Coordinator must mount **`048_shared_fetch_ai_reuse.sql`** into `status-migrate`
and include it in the existing-volume migration command before rolling out the
worker. `docker-compose.yml` is intentionally unchanged. SQL is idempotent and
does not modify existing tenant RLS policies. Reuse misses/storage failures fall
back to ordinary AI generation; a missing shared table does not fail generation.

Known scope limits: unlisted sources and query-bearing public feeds do not
share; deep article HTTP fetching is still per subscription; coalescing is local
to a worker process. These are conservative exclusions, not claims that URL
syntax alone proves a feed public. Deployment and production traffic validation
belong to the coordinator; this worker delivers a local commit only.

## Verification

Tests use a dedicated local PostgreSQL 15 container and isolated schemas, plus
synthetic HTTP/provider servers (no real provider tokens or live source traffic).

- 100 owners, normalized RSS URL, one upstream GET, 100 destination articles
  and independently updated feed validators.
- Concurrent default summaries use one two-stage generation; classification
  reuses one provider call; both tenants successfully complete their own writes.
- Custom English/style prompts execute independently on every request and do
  not read or overwrite the default pool; personal model configuration opts out.
- Changed content/vocabulary invalidates reuse; model/reasoning identity is
  tested separately; private/token URLs, unpublished catalog sources, clips,
  HTML and nondefault system templates fail closed.
- Fetch snapshot mutation isolation, expiry, cancellation, error retry and
  manual-fetch bypass; AI pool expiry, idempotent migration and actual app-role
  RLS read/write rejection.

Acceptance commands (run from `backend`, with `TEST_DB_URL` set to the dedicated
local test database):

```sh
go test -p 1 ./...
go test -race -p 1 ./cmd/worker ./internal/rss ./internal/repository ./internal/ai -run 'TestShared|TestBackgroundAI|TestDefaultReuse' -count=1
git diff --check
```

Result on 2026-12-07: all three commands passed. The final frozen-code full run
passed all 36 packages with tests, including the PostgreSQL repository suite;
the targeted race run passed all four packages and the eight new top-level
tests with their subcases. Self-review checked tenant gates, provider identity,
title/content CAS, cancellation, expiry, migration ordering and manual-path
compatibility. The temporary database container was removed after verification.

Changed files:

- `backend/cmd/worker/main.go`
- `backend/cmd/worker/classify.go`
- `backend/cmd/worker/shared_ai.go`
- `backend/cmd/worker/shared_ai_test.go`
- `backend/internal/ai/reuse_identity.go`
- `backend/internal/ai/reuse_identity_test.go`
- `backend/internal/repository/shared_reuse.go`
- `backend/internal/repository/shared_reuse_test.go`
- `backend/internal/rss/fetcher.go`
- `backend/internal/rss/shared_fetch.go`
- `backend/internal/rss/shared_fetch_test.go`
- `backend/migrations/048_shared_fetch_ai_reuse.sql`
- `docs/p1-1-shared-fetch-ai-reuse.md`
