# Perf-A1: search indexes and PostgreSQL tuning

This is the historical report for `fc2dc72`. The subsequent [RLS definer follow-up](2026-12-08-search-trgm-rls.md) replaces the RLS fallback described here and records the new security checks and measurements.

## Delivered behavior

Changed files:

- `backend/migrations/084_search_trgm_indexes.sql`
- `backend/internal/repository/article.go`
- `backend/internal/repository/article_search_trgm_test.go`
- `docker-compose.yml`
- `docs/performance/2026-12-08-search-trgm.md`

Migration `084_search_trgm_indexes.sql` installs `pg_trgm` in `public` and builds two multi-column GIN indexes covering all six existing search fields: article title, URL, brief summary and content; feed title and URL. Separate field predicates preserve NULL behavior and prevent matches across field boundaries. No author column is searched today, so no unused author index is added.

For roles that bypass table RLS, search builds article-match and feed-match candidate sets independently, deduplicates IDs, then applies the existing projection, chronology and limit. Each candidate branch excludes hidden articles before its limit and uses the same chronology; at most twice the requested limit reaches deduplication. This avoids materializing every article when a feed name matches.

For an RLS-enforced request, search keeps the original six-field query. `row_security_active` is checked on the repository's current connection/transaction before choosing SQL. This adds one database round trip; it does not set roles, bypass RLS, change policies or mark any function leakproof. Combining both queries under SQL guards was rejected because the combined estimated cost triggered JIT and regressed RLS latency.

The migration also adds `(owner_id, id)` on feeds, a partial `(user_id, article_id)` save-overlay index, and global/feed-leading indexes matching the actual smart chronological expression. Article ownership is on feeds, and read/save states are overlays; there are no article `user_id`, `is_read` or `is_starred` columns to index. Existing `(user_id, article_id)` reading-progress indexes already cover the read join. Existing indexes are retained.

Compose appends 084 to the end of `status-migrate` and adds overridable `effective_cache_size=1GB`, `work_mem=8MB`, `maintenance_work_mem=64MB`, and `random_page_cost=1.1`. The existing PostgreSQL memory limit, shared buffers and connection limits are unchanged.

## Evidence and limits

Local isolated Docker PostgreSQL 15.20, aarch64, synthetic fixtures only: 100,000 articles, 200 feeds and two tenants, with 50,000 articles owned by the searched tenant. Article content is roughly 600 characters. Selective English and Chinese terms match ten articles. The benchmark applies real migrations through 083, runs the original query, applies 084, and runs the query selected by the actual role. No sequential scans are disabled, no indexes are forced, and the application role is `NOSUPERUSER NOBYPASSRLS`.

The four new tuning values were active during measurement. The isolated container used its default 128 MB shared buffers and 100 connections; it was not capped to 2 CPU / 3.6 GB and is not a production capacity test. Results are individual `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)` observations, not HTTP latency or a sustained-load SLO. Planning, the role-check round trip and the existing Go pinyin fallback are outside EXPLAIN execution time. Search terms without extractable trigrams, including some one/two-character terms, cannot be promised the same speedup.

| Role / pattern | Before execution ms | After execution ms | Shared hit/read blocks before → after | Executed GIN after |
| --- | ---: | ---: | --- | --- |
| privileged / selectiveneedle | 256.490 | 0.586 | 211134/0 → 273/13 | yes |
| privileged / 数据库检索 | 241.304 | 0.320 | 211134/0 → 166/0 | yes |
| privileged / feedmatchtoken | 259.022 | 0.795 | 212114/0 → 745/5 | yes, article branch; small feeds table scanned |
| privileged / ordinary | 125.250 | 0.400 | 311114/0 → 376/3 | no; chronological B-tree is cheaper |
| privileged / absentneedle | 256.013 | 0.294 | 211134/0 → 130/0 | yes |
| RLS / selectiveneedle | 217.879 | 218.051 | 50606/0 → 49848/799 | no |
| RLS / 数据库检索 | 217.204 | 214.542 | 50603/0 → 50647/0 | no |
| RLS / feedmatchtoken | 222.966 | 230.051 | 52563/0 → 52607/0 | no |
| RLS / ordinary | 81.645 | 82.920 | 250563/0 → 250607/0 | no |
| RLS / absentneedle | 227.819 | 226.602 | 50563/0 → 50607/0 | no |

All queries returned ten rows except the absent term (zero rows), with `LIMIT 10`. The selective privileged English query executed `Bitmap Index Scan` on `idx_articles_search_trgm` and improved about 438x in execution time. Including EXPLAIN's reported planning time (2.556 ms before, 3.053 ms after), the same observation is about 71x; neither figure includes the application round trip or pinyin fallback. RLS timings remained approximately unchanged after retaining the original query.

PostgreSQL 15 reports `texticlike`, `nameiclike` and `bpchariclike` as non-leakproof. RLS therefore prevents ILIKE from becoming a trigram index condition. The repository test verifies actual GIN execution under the privileged role; RLS result correctness, missing identity and mismatched caller identity are verified separately. **This work does not establish a 50–100x improvement for an RLS-enforced production API.** Achieving that requires a separate reviewed search/security design; this change intentionally preserves existing policies.

The six new indexes occupied 58,556,416 bytes on this fixture. This is not a storage estimate for full production article bodies. Index builds use `CONCURRENTLY`; apply the migration without an enclosing transaction, as Compose does. If a concurrent build is interrupted, inspect `pg_index.indisvalid` and repair that index before retrying; `IF NOT EXISTS` alone does not repair invalid indexes.

## Reproduction and verification

Validation completed on 2026-12-08:

- `go test -p 1 ./...` passed twice against isolated PG15 during development; the second run reported API 239.689 s and repository 273.302 s.
- After the final query-selection refinement, `RUN_SEARCH_PLAN_TEST=1 go test -p 1 ./internal/repository -run 'TestArticleSearch|TestSearchTrgm' -count=1 -v` passed in 16.791 s, including the semantic/RLS tests, migration replay and all before/after plans above.
- Compose syntax, explicit environment overrides, migration-chain placement and `git diff --check` passed. Only the existing Compose warnings listed below were emitted.
- Local raw evidence: `/tmp/rsspal-perf-a1-go-test.log`, `/tmp/rsspal-perf-a1-go-test-final.log`, and `/tmp/rsspal-perf-a1-plans-final.log`. Reproduction does not depend on these temporary files.

Start a disposable database; do not point this benchmark at a shared or production database. Choose an unused local port and export its URL as `TEST_DB_URL`:

```sh
docker run --rm --name rsspal-perf-a1-pg15 -d \
  -e POSTGRES_PASSWORD=postgres -e POSTGRES_DB=rsspal_test \
  -p 127.0.0.1::5432 postgres:15-alpine \
  -c effective_cache_size=1GB -c work_mem=8MB \
  -c maintenance_work_mem=64MB -c random_page_cost=1.1
docker port rsspal-perf-a1-pg15 5432
# In backend/, with TEST_DB_URL pointing at that port:
go test -p 1 ./...
RUN_SEARCH_PLAN_TEST=1 go test -p 1 ./internal/repository \
  -run '^TestArticleSearchTrgmPlan$' -count=1 -v
```

The opt-in test emits complete JSON plans before/after, including the actual indexes, row counts and buffers. Regular tests compare results against the pre-change SQL and cover all six fields, mixed case, Chinese, short Chinese terms, escaped percent, existing underscore wildcard semantics, NULLs, sort/limit, cross-branch deduplication, hidden/read overlays, pinyin, cross-tenant isolation and missing/mismatched RLS identity. The migration test reapplies 084 twice, checks all six indexes are ready/valid and compares the full RLS policy/table-flag state before and after.

Compose validation from the worktree root:

```sh
DB_PASSWORD=dummy AUTH_PASSWORD=dummy JWT_SECRET=dummy SHARE_SECRET=dummy \
  SHORT_SHARE_ORIGIN=https://example.com docker compose config -q
git diff --check
```

Environment overrides were also rendered and checked: `1536MB`, `4MB`, `32MB`, and `1.2`, respectively. Compose validation reports existing warnings about unset optional JINA/Claude keys and the obsolete `version` field.

No merge, push, deployment, production query, nginx change or API cache-middleware change is part of this delivery.
