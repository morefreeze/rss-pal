# Read traffic caches

The API uses one process-local `ReadCache`, installed after JWT authentication
and before task/RLS middleware. Its allowlist is `/api/feeds`,
`/api/articles/unread-count`, `/api/articles/:id`, `/api/stats`, and
`/api/stats/progress`. Hits skip the handler and RLS database transaction.
Keys contain the authenticated user ID, admin flag, escaped path, and normalized
query (duplicate query values retain their order).

The cache has a 10-second TTL, 1024-entry LRU, a 32 MiB body/key budget, an 8 KiB
key limit, and a 1 MiB response limit. Distinct concurrent fills are bounded to
1024; identical misses share a single in-flight load. Error, cookie-setting,
streaming, and oversized responses are not retained. Each response gets its own
authentication/renewal headers; those headers are never replayed from cache.
Cached JSON uses `Cache-Control: private, no-cache` and a weak full-response ETag
shared by gzip/identity encodings. Bodyless responses suppress gzip footer bytes.
Matching `If-None-Match` (including weak/list/wildcard forms) produces a bodyless
304, including when the body first needs to be reloaded after TTL expiry.

Ordinary authenticated non-GET/HEAD/OPTIONS requests invalidate only their user's
entries before and after execution. The final invalidation runs after RLS commit
or rollback; generation fencing rejects older in-flight fills and reads during
writes are not cached. Public-token bookmarklet, PDF, shortcut, and extension
capture transactions share this same fence. Administrator backup restore and
restore-upload are global writes: they clear all users' entries before and after
execution, bypass caching while running, and advance a global generation in both
fill checks and singleflight keys. Pre-restore leaders cannot repopulate the
cache, and post-restore readers do not wait on their obsolete flights. Cancelled
leader requests never populate the cache. This is **not distributed
invalidation**: changes from background workers or another API process are
visible within the TTL. A multi-replica deployment needs shared invalidation
before claiming read-after-write consistency across replicas.

Both shipped nginx configs use an 8 MiB key zone and a 256 MiB disk cache with
10-minute inactivity eviction. Public 200 responses have a 60-second TTL, 404s
10 seconds, cache locking, background refresh, and stale-on-error/updating.
Any Authorization or Cookie header (even the literal value `0`), upgrade, or
non-GET/HEAD request bypasses both cache lookup and storage. Native nginx
Set-Cookie, private/no-store, and Vary protections remain enabled.

The URI allowlist covers official Packs HTML and public share JSON only, with
scheme/host/full-request-URI keys. Packs are static metadata, so only their
locations override the upstream browser revalidation directive. Share JSON
currently sends `no-store`, which remains authoritative: sharing revocation
must remain immediate. Share HTML and assets are not cached. Explore is an
authenticated preview feature, and `/api/packs` does not currently exist;
neither is added to the public cache. No production speedup is claimed from
these local fixture tests.

Validation:

```sh
# Use an isolated PostgreSQL database; testdb creates/drops per-test schemas.
TEST_DB_URL='<isolated test DSN>' go test -v -race ./internal/api/... -count=1 # backend/
go test ./cmd/server/... -count=1 # backend/
python3 scripts/tests/nginx_rate_limits_test.py
python3 scripts/tests/nginx_public_cache_test.py
npm test -- test/LandingSEO.test.ts # frontend/
git diff --check
```

The nginx tests start disposable Docker listeners and validate both deployed
configuration files against synthetic upstreams, including credential bypass,
write bypass, cache locking, no-store, host isolation, and stale-on-error.
