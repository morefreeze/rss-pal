# taskbudget

## Overview
Implements PostgreSQL-backed per-user and global daily quota plus concurrency lease accounting across task buckets, using transaction-scoped advisory locks, public overflow capacity borrowing, admin daily overrides, environment-configured bucket policies, and polling wait acquisition.

## Interface
- Sentinel errors & error types: `ErrExceeded` `[budget.go:ErrExceeded]`, `ErrUnavailable` `[budget.go:ErrUnavailable]`, `ErrNoLongerEligible` `[wait.go:ErrNoLongerEligible]`, `LimitError` (`Reason`, `Bucket`, `Used`, `Limit`, `RetryAt`) with `Unwrap()`/`Error()` `[errors.go:LimitError]`, `IsDenied(err)` `[budget.go:IsDenied]`, `EnvError(name)` `[budget.go:EnvError]`.
- Policy & store types: `Policy` `[budget.go:Policy]`, `Policies` `[policy.go:Policies]`, `LoadPolicies()` `[policy.go:LoadPolicies]`, `Store` `[budget.go:Store]`, `New(db *sql.DB) *Store` `[budget.go:New]`.
- Acquisition, observers & context helpers: `(*Store).Acquire(parent, owner, bucket, cost, p)` `[budget.go:Store.Acquire]`, `(*Store).AcquireWaiting(ctx, owner, bucket, cost, p, eligible)` `[wait.go:Store.AcquireWaiting]`, `(*Store).SetObserver(f)` `[budget.go:Store.SetObserver]`, `(*Store).SetAdmissionObserver(f)` `[budget.go:Store.SetAdmissionObserver]`, `WithOwner(ctx, id)` `[budget.go:WithOwner]`, `Owner(ctx)` `[budget.go:Owner]`.

## Invariants
- `acquire` returns `ErrUnavailable` if `s == nil || s.db == nil || owner < 0 || bucket == "" || cost < 1 || p.Daily < 1 || p.GlobalDaily < 1 || p.Concurrent < 1 || p.GlobalConcurrent < 1 || p.Lease <= 0` `[budget.go:Store.acquire]`.
- Every admission check runs in a 5s-bounded DB transaction holding `pg_advisory_xact_lock(hashtextextended("rss-task-budget:"+bucket, 0))` before purging expired leases or mutating counters, using DB UTC date `(clock_timestamp() AT TIME ZONE 'UTC')::date` with `RetryAt` set to next UTC midnight `[budget.go:Store.acquire]`.
- Limits are checked in order: `global_concurrency`, `user_concurrency` (bypassed when `p.PublicOverflow`), `global_daily`, `user_daily` (bypassed when `p.PublicOverflow`); `p.AdminDaily` applies only when `owner > 0 && p.AdminDaily > 0` and DB confirms `users.is_admin = true` `[budget.go:Store.acquire]`.
- Daily cost is committed before work begins and never refunded on release; the `sync.Once`-guarded release closure deletes only the lease row; `owner == 0` maps to `"system"`, overflowed requests charge owner `0` (`"public"`), and normal user requests charge both `0` and `owner` (`"personal"`) `[budget.go:Store.acquire]`.
- `LimitError.Unwrap()` returns `ErrExceeded`, `IsDenied` matches `ErrExceeded` or `ErrUnavailable`, and `LoadPolicies` validates boolean `TASK_PUBLIC_OVERFLOW` and integer env overrides in `[1, 1000000]` across all 10 buckets (each with 15m lease) `[errors.go:LimitError.Unwrap]`, `[budget.go:IsDenied]`, `[policy.go:LoadPolicies]`.
- `AcquireWaiting` polls every 1s only on `*LimitError` with reason `"global_concurrency"` or `"user_concurrency"`, suppresses denial observer callbacks while waiting, and returns `ErrNoLongerEligible` if the optional 5s-bounded `eligible` callback returns `false` `[wait.go:Store.AcquireWaiting]`, `[budget.go:Store.acquire]`.

## Side Effects
- Acquires PostgreSQL advisory transaction locks and queries/mutates `task_budget_leases`, `task_budget_daily`, and `users`; release closures delete from `task_budget_leases` under a detached 5s `context.Background()` `[budget.go:Store.acquire]`.
- Reads 16 random bytes from `crypto/rand.Read` per lease `[budget.go:Store.acquire]`.
- Invokes registered `admissionObserver` and `observer` callbacks on admission/denial `[budget.go:Store.observeAdmission]`, `[budget.go:Store.denied]`.
- Reads `TASK_PUBLIC_OVERFLOW` and `TASK_<BUCKET>_*` environment variables via `os.Getenv` `[policy.go:LoadPolicies]`.
- Runs 1-second `time.NewTimer` sleeps in `AcquireWaiting` `[wait.go:Store.AcquireWaiting]`.

## Verification
- Run: `cd backend && go test ./internal/taskbudget`
