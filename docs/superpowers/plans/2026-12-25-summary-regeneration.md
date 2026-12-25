# Summary regeneration implementation plan

> **For agentic workers:** Execute inline in the Item 107 worktree; the owner approved Option C.

**Goal:** Make manually regenerating a saved site-model summary smooth and cancellable without changing first generation, browser-local AI, or public/focus readers.

**Architecture:** Preserve fetch/NDJSON, stage transcripts until the database CAS commits both summary fields and history, and expose the committed history ID. An isolated live preview paces text, keeps completed blocks stable, and restores the prior version when it aborts. Both nginx hops explicitly unbuffer the same route.

**Tech Stack:** React, vitest, Playwright, Gin, PostgreSQL, nginx.

- [x] Reproduce transcript clearing on a deliberately truncated provider stream (`TestSummaryMediaStreamErrorPreservesContentAndSavedSummary`); stage transcript data in the handler and commit it with the summary/history; verify with real PostgreSQL.
- [x] Test reveal scheduling, timing, hidden/reduced motion, and Markdown stability (`SummaryReveal`, `StreamingSummaryMarkdown`); integrate only the saved site-model path and extend controlled Playwright streams in `frontend/e2e/summary-history.spec.ts`.
- [x] Test mounted and tracked nginx summary locations, retain identity/upstream headers, and verify real unbuffered flush on both hops using a controlled upstream.
- [ ] Run complete frontend test/build/browser and backend suites, review the diff, push a fast-forward of fresh `master`, and verify the matching Tencent run and deployed revision/health/bundle/proxy.

Tencent mounts a private container configuration; the normal deployment helper updates its nested summary location with a backup, then validates the mounted config after recreating the frontend. The host nginx uses a separate private TLS config; generate its minimal candidate with `python3 scripts/ensure_image_proxy_nginx.py --edge-summary-stdin` and compare it to the original before the host operator installs it. Validate with `nginx -t` and reload gracefully; retain the original for rollback. `python3 scripts/tests/summary_nginx_stream_test.py` checks both nginx hops without model calls or credentials.
