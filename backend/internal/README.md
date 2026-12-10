# backend/internal

## Overview

Private Go packages implementing the core RSS Pal backend domain, data access, HTTP API handlers, feed and content extraction, AI summarization/routing/usage/evaluation, Explore discovery and ranking, media/PDF/transcript processing, security/auth policies, task budgeting, backups, and operational monitoring.

## Subdirectories & Boundaries

- `ai`: [./ai/README.md](./ai/README.md) - Summarizer client, OpenAI/Anthropic wire adapters, per-article routing, multi-key failover/circuit breaking, admission/usage hooks, and classification/digest/interest AI pipelines.
- `airouting`: [./airouting/README.md](./airouting/README.md) - Official AI provider/endpoint catalog, live model discovery, AES-256-GCM encrypted credential storage in `platform_ai_config`, and length-threshold routing.
- `aiusage`: [./aiusage/README.md](./aiusage/README.md) - Streaming/non-streaming HTTP response wrappers for token usage capture, USD cost estimation, `ai_token_usage` persistence, and usage snapshot aggregation.
- `api`: [./api/README.md](./api/README.md) - Gin HTTP handlers and middleware for JWT/OTP/OAuth/CAPTCHA auth, RLS/public-token transactions, read microcaching, task budgets, feeds/articles/clips/PDF/extension capture, Explore, briefings, shares, proxies, YouTube relay, and admin operations.
- `autotag`: [./autotag/README.md](./autotag/README.md) - Pure-Go tag normalization and n-gram cosine similarity matcher for reusing existing user tags or creating new ones.
- `backup`: [./backup/README.md](./backup/README.md) - Scheduled/debounced/manual PostgreSQL `pg_dump` backups with atomic publishing and remote-sync hooks, plus legacy JSON/tarball snapshots, transactional restore, and tiered retention pruning.
- `config`: [./config/README.md](./config/README.md) - Environment variable loading, validation, failover/origin checks, and default PostgreSQL pool and feed-health thresholds.
- `englife`: [./englife/README.md](./englife/README.md) - Private `englife.space` web protocol integration for Chinese YouTube video-to-document generation with an AES-256-GCM cookie vault, advisory-locked store, admin pairing, and bounded job stepping.
- `explore`: [./explore/README.md](./explore/README.md) - Explore candidate discovery, provider adapters, SSRF-safe source fetching and validation, Asia/Shanghai slot scheduling, bounded user interest profiling and ranking, transactional subscription promotion, and legacy HTML content repair.
- `explorecontent`: [./explorecontent/README.md](./explorecontent/README.md) - Public-page article content fetching, validation, PostgreSQL caching (`explore_article_content`), DB-backed leases, and exponential backoff overlays.
- `extension`: [./extension/README.md](./extension/README.md) - Browser-extension ingest normalization subpackages (`normalizer`).
- `feedcatalog`: [./feedcatalog/README.md](./feedcatalog/README.md) - Public RSS feed catalog URL normalization, validation, persistence, and live RSS verification with optimistic revision guards.
- `httpx`: [./httpx/README.md](./httpx/README.md) - SSRF-guarded URL validation and outbound HTTP/HTTPS clients with IP pinning, proxy and Cloudflare DoH synthetic-DNS resolution, and buffered multi-IP candidate racing/hedging.
- `imagefetch`: [./imagefetch/README.md](./imagefetch/README.md) - Local PDF image resolution and SSRF-validated remote image downloading, JPEG resizing/caching, and TTL cleanup for vision pipelines.
- `imgmeta`: [./imgmeta/README.md](./imgmeta/README.md) - SSRF-validated, 64 KiB Range-bounded HTTP probing to decode intrinsic GIF/JPEG/PNG/WebP pixel dimensions.
- `mobilepush`: [./mobilepush/README.md](./mobilepush/README.md) - Web Push VAPID key storage, device subscription enrollment and Beijing-time delivery schedules, endpoint/P-256 validation, and 1-minute unread-digest delivery worker.
- `model`: [./model/README.md](./model/README.md) - Core backend domain entities, API DTOs, closed feed category validation, and pure helpers for article source resolution and summary template binding.
- `nickname`: [./nickname/README.md](./nickname/README.md) - Unicode format bounds and reserved-authority/profanity/NSFW blocklists for custom display names and QQ OAuth nicknames.
- `opsmonitor`: [./opsmonitor/README.md](./opsmonitor/README.md) - Operational telemetry recording with 30-day retention, monitoring snapshot aggregation, 1-minute stability monitoring, Feishu/SMTP alert dispatching, interactive Feishu WebSocket bot, and Mihomo traffic-guard status cards.
- `pdfextract`: [./pdfextract/README.md](./pdfextract/README.md) - Per-page PDF text and deduplicated embedded raster image extraction via `poppler-utils` and Tesseract OCR, Markdown assembly, and on-disk image storage management.
- `registrationpolicy`: [./registrationpolicy/README.md](./registrationpolicy/README.md) - Fail-closed registration invitation policy governing which share-link owner IDs may invite new users.
- `repository`: [./repository/README.md](./repository/README.md) - PostgreSQL data-access layer supporting API RLS transactions, worker RLS-bypass pools, and admin pools across all domain and Explore tables, plus `ctxkey` and `testdb`.
- `rss`: [./rss/README.md](./rss/README.md) - RSS/Atom/HTML feed fetching, previewing, clip-to-feed discovery, singleflight TTL caching, platform URL resolution, full-article HTML-to-Markdown extraction with Z.ai/Jina/HN fallbacks, Twitter/Weibo/video/link-set extractors, publication parsing, and reading metrics.
- `service`: [./service/README.md](./service/README.md) - Domain service helpers and adapters for article auto-tagging, feed health value scoring and R1–R5 pruning rules, link-set candidate preranking, and AI summarization/topic extraction.
- `sharetoken`: [./sharetoken/README.md](./sharetoken/README.md) - Unbiased 12-character Base62 short code generation and HMAC-SHA256 signing, canonical verification, and legacy SHA-256 digesting for share tokens.
- `sourcedirectory`: [./sourcedirectory/README.md](./sourcedirectory/README.md) - Public RSSHub/Folo route directory backed by an embedded `snapshot.json`, bounded background refreshes, strict upstream normalization, and sync CLI.
- `summaryeval`: [./summaryeval/README.md](./summaryeval/README.md) - Opt-in, database-free LLM summary evaluation harness with strict JSON fixture validation, budgeted/sanitized HTTP transport, evidence-quoted semantic grading, and secret-redacted artifact persistence.
- `taskbudget`: [./taskbudget/README.md](./taskbudget/README.md) - PostgreSQL-backed per-user and global daily quota plus concurrency lease accounting across task buckets using advisory locks, public overflow borrowing, admin overrides, and polling wait acquisition.
- `transcript`: [./transcript/README.md](./transcript/README.md) - Pluggable audio/video transcript retrieval across YouTube CC, Bilibili CC, generic HTML/subtitle scrapers, `yt-dlp` CLI fallback, and deadline-budgeted Englife fallback.
- `util`: [./util/README.md](./util/README.md) - Pure URL canonicalization helpers (`NormalizeURL`, `NormalizeURLKeepFragment`) stripping tracking parameters and normalizing Twitter/X status links.
- `version`: [./version/README.md](./version/README.md) - Compile-time backend build version constant (`Version`).
- `youtuberelay`: [./youtuberelay/README.md](./youtuberelay/README.md) - `yt-dlp`-backed YouTube format resolution, bitrate-capped MP4/M4A selection, static DASH MPD synthesis, and ticketed in-memory relay sessions with one-time 403/410 URL refresh.
