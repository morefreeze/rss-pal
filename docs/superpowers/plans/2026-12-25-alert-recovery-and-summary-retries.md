# Alert Recovery and Summary Retries Implementation Plan

> **For agentic workers:** Execute the owner-approved Item 118 plan in the existing Orca worktree; no helper dispatches. Use red/green tests before each production change.

**Goal:** Do not report recovery without evidence, and allow automatic summary retries to run despite stalled content fetches.

**Architecture:** The notifier consumes explicit rule evaluations; the dashboard still lists currently firing rules. Summary backfill has a separate, cancellable worker loop, and the one-shot HTTP proxy closes its connection without draining stalled responses.

**Tech Stack:** Go 1.25, PostgreSQL 15, Docker Compose, GitHub Actions.

1. Add regression coverage in `backend/internal/opsmonitor` for low-volume failures, query outages, delivery retries, and measured recovery text. Keep triggers unchanged; absent evaluation means unknown. Retain delivered state but send nothing while unknown. Send measured `0/N` as zero and explicitly label `0/0` as a cleared window, not proof of service recovery. Use a checked quota policy lookup once per snapshot; do not infer recoveries from fallback quotas.
2. In `backend/internal/httpx`, use a local stalled-response proxy to verify that closing a body ends the connection even with unread bytes; close the raw connection before closing the body and preserve context cancellation during reads.
3. In `backend/cmd/worker`, test that a blocked refetch cycle cannot stop summary backfill and that cancellation joins both loops. Keep shared summary slots, task budgets, lease checks and retry limits unchanged.
4. Run `go vet ./...`, the standard backend test suite, and `TEST_DB_URL=… go test -p 1 -count=1 ./...` on PostgreSQL 15. Push the verified commit to master without touching the unrelated dirty checkout. Wait for `Deploy Tencent` on that exact SHA; verify production revision, healthy containers/API, current summary retries and alert telemetry.
