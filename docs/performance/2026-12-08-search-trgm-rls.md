# Perf-A1 follow-up: tenant-scoped search under RLS

## Implementation

The coordinator confirmed that the authoritative identity key is **`app.user_id`**, as used by `RLSTxMiddleware` and `app_current_user_id()`. No second identity key was introduced.

Migration 084 now creates `search_current_user_article_ids(text, integer)` with `SECURITY DEFINER`, `SET search_path = public, pg_catalog`, and `SET row_security = off`. Its installer must be a superuser or BYPASSRLS role and becomes the function owner. Creation, owner assignment, revoking PUBLIC execute and granting `rsspal_app` execute occur in one atomic DO statement. Existing table grants, RLS policies and table RLS flags are unchanged.

The function accepts only a pattern and limit. It reads `app.user_id` internally, returns no rows for missing, invalid, out-of-range or non-positive IDs, and unconditionally filters `feeds.owner_id = v_uid`. The bypass flag never expands the function's scope. Hidden articles are excluded before each candidate branch's limit. It returns only integer article IDs, with the existing chronological order and deduplication semantics.

All base tables are schema-qualified using the trusted installer's schema: `public` in production, or the isolated fixture schema in tests. Runtime `search_path` cannot redirect those references. Built-in functions and operators are also explicitly qualified inside the privileged query. Search values are passed via `EXECUTE ... USING`, never interpolated into SQL. Replanning for each pattern avoids losing selective GIN access to a cached generic plan.

The outer repository query still runs as `rsspal_app`, reads articles by the returned IDs under the existing RLS policies, and independently applies the explicit caller ID and hidden/read overlays. Privileged roles retain the prior indexed query; RLS sessions explicitly using the existing bypass flag retain the prior six-field explicit-user query. The existing per-search role-state round trip remains.

## PostgreSQL 15 evidence

Local disposable PostgreSQL 15.20 on aarch64, 100,000 synthetic articles, 200 feeds and two tenants, 50,000 articles owned by the searched tenant. Shared buffers were 256 MB; the four new tuning parameters were active. This container was not resource-capped to emulate the production host. No production data or service was accessed.

Before/after `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)` used a real `rsspal_app` login with RLS enabled and bypass unset. Both used `LIMIT 10`; all returned ten rows except the absent term, which returned zero. No planner access methods were disabled or forced.

| RLS search pattern | Before execution ms | After execution ms | Shared hit/read blocks before → after |
| --- | ---: | ---: | --- |
| selectiveneedle | 202.826 | 2.414 | 50606/0 → 473/0 |
| 数据库检索 | 208.191 | 1.475 | 50603/0 → 305/0 |
| feedmatchtoken | 212.224 | 2.105 | 52563/0 → 889/0 |
| ordinary | 81.411 | 1.551 | 250563/0 → 512/0 |
| absentneedle | 221.699 | 1.387 | 50563/0 → 219/0 |

The selective English query improved about **84x in execution time**, or **59x including reported outer planning time** (before 2.564 ms; after 1.040 ms). These figures include the function's internal work but exclude the role-check round trip, Go pinyin fallback and HTTP overhead. Short patterns with no extractable trigrams and arbitrary production data distributions are not guaranteed this improvement.

The complete repository method (including role detection and returned-row decoding) took **3.007 ms** at limit 10. At the default limit 20, the same ten SQL matches triggered the existing pinyin fallback and total method time was **92.474 ms**, still returning ten results. The SQL optimization therefore does not establish single-digit latency for underfilled searches or the full HTTP endpoint; the existing pinyin fallback remains a separate optimization target.

An outer Function Scan alone cannot prove GIN use. A second, instrumented run enabled `auto_explain.log_nested_statements` with ANALYZE and BUFFERS on a fixture-admin connection, then switched to `SET LOCAL ROLE rsspal_app`, cleared bypass and asserted `current_user='rsspal_app'` and `row_security_active('articles')=true` before executing the same outer SQL. The captured function-body plans showed:

| Nested pattern | Actual body execution ms | Actual GIN access |
| --- | ---: | --- |
| selectiveneedle | 0.209 | `Bitmap Index Scan idx_articles_search_trgm`, title matches 10 rows, loops=1, 40 shared hits |
| 数据库检索 | 0.145 | `Bitmap Index Scan idx_articles_search_trgm`, title matches 10 rows, loops=1, 10 shared hits |

The other three article-field GIN scans also executed once and returned zero matching rows. Instrumentation does not change any database/role defaults; its session settings and temporary role switch are rolled back. The ordinary measurements in the first table use the real app login without nested instrumentation.

## Verification and reproduction

Validation on 2026-12-08: `go test -p 1 ./...` passed against isolated PG15 (API 217.857 s; repository 193.527 s). After the final routing/security-test refinements, all search, definer-boundary, migration and nested-plan tests passed together in 15.637 s. Compose configuration validation and `git diff --check` passed; Compose emitted only existing optional-key and obsolete-version warnings.

`TestArticleSearchDefinerBoundary` checks both tenants directly through the definer function, hidden and unowned articles, missing/invalid/non-positive/overflow identities, incorrect outer caller ID, bypass behavior, and temporary-table substitution attempts. It inspects the owner, fixed search path, row-security setting, signature and function ACL. The existing semantic test compares both privileged and RLS results against the original query for all six fields, Chinese, case folding, wildcard handling, NULLs, ordering, deduplication, read overlays and pinyin. Migration replay verifies ready/valid indexes and unchanged RLS policies/table flags.

Use a disposable PG15 database, export its connection string as `TEST_DB_URL`, and run from `backend/`:

```sh
go test -p 1 ./...
RUN_SEARCH_PLAN_TEST=1 RUN_SEARCH_NESTED_PLAN_TEST=1 \
  go test -p 1 ./internal/repository \
  -run 'TestArticleSearch|TestSearchTrgm' -count=1 -v
```

The optional nested-plan test requires the standard `auto_explain` module and an administrative fixture connection for loading/configuring instrumentation. It asserts **actual** GIN execution (`Actual Loops > 0`), not merely an index name appearing in an unexecuted plan branch. It prints the real-login outer plans and instrumented nested plans for inspection.

Local evidence logs: `/tmp/rsspal-perf-a1-definer-plans-final.log` and `/tmp/rsspal-perf-a1-definer-tests.log`. No merge, push or deployment is included in this follow-up.
