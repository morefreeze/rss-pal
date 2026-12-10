# Status Monitor

## Overview
Standalone Python 3.12 stdlib uptime monitor and status dashboard for RSS Pal. Concurrently probes five configured HTTP/JSON endpoints plus an internal self-health component on a fixed interval, stores sanitized check history in SQLite, aggregates 72-hour CST natural-hour availability buckets, and serves both a JSON API (`/api/status`) and an embedded single-page HTML status UI.

## Interface
- Aggregation API (`aggregation.py`):
  - `[aggregation.py:CST]`: `+08:00` timezone constant.
  - `[aggregation.py:hour_floor]`: `(value: datetime) -> datetime` floors an aware datetime to its CST natural hour.
  - `[aggregation.py:build_hour_buckets]`: `(rows, now, hours=72) -> list[dict]` builds oldest-first CST natural-hour buckets (`start`, `end`, `status`, `uptime_pct`, `successful_checks`, `total_checks`, `avg_latency_ms`, `last_error`, `last_error_at`).
  - `[aggregation.py:component_summary]`: `(conn, component, now, hours=72, freshness_seconds=120) -> dict` returns `{key, name, current_status, uptime_pct, last_check, hours}`.
  - `[aggregation.py:status_payload]`: `(conn, component_defs, now, interval_seconds) -> dict` returns `{generated_at, refresh_interval_seconds, overall_status, components}`.
- Probe & component configuration (`components.py`):
  - `[components.py:MAX_RESPONSE_BYTES]`: `65536` (64 KiB read cap).
  - `[components.py:Component]`: frozen dataclass `(key, name, url, kind)` with aliases `id` and `probe_kind`.
  - `[components.py:ProbeResult]`: frozen dataclass `(status, code, latency_ms, error)`.
  - `[components.py:load_components]`: `(env) -> tuple[Component, ...]` reads required env vars `FRONTEND_URL`, `API_HEALTH_URL`, `WORKER_HEALTH_URL`, `RSSHUB_HEALTH_URL`, `PUBLIC_HEALTH_URL`.
  - `[components.py:probe]`: `(component, timeout=10) -> ProbeResult` performs a no-redirect HTTP `GET` check.
- Server & scheduler (`server.py`):
  - `[server.py:init_db]`: initializes SQLite `checks` table (`id`, `ts`, `source`, `status`, `code`, `latency_ms`, `error`) and indexes (`idx_checks_ts`, `idx_checks_source`, `idx_checks_source_ts`).
  - `[server.py:MonitorService]`: thread-safe probe runner and snapshot reader exposing `now()`, `sample_once(now)`, `payload(now)`, `close()`, `last_cycle_completed_at`, `inflight_count`, `closed`.
  - `[server.py:sampling_loop]`, `[server.py:make_handler]`, `[server.py:HTML_PAGE]`, `[server.py:StatusDataUnavailable]`, `[server.py:main]`.
- HTTP routes (`[server.py:make_handler.Handler.do_GET]`):
  - `GET /api/status` -> `200` JSON `status_payload` (or `500` `{"error":"status_data_unavailable"}` on SQLite/data errors) with `Access-Control-Allow-Origin: *`.
  - `GET <other>` -> `200` embedded `HTML_PAGE`.
- Environment variables (`[server.py:main]`, `[components.py:load_components]`): required `FRONTEND_URL`, `API_HEALTH_URL`, `WORKER_HEALTH_URL`, `RSSHUB_HEALTH_URL`, `PUBLIC_HEALTH_URL`; optional `DB_PATH` (default `/data/status.db`), `CHECK_INTERVAL` (default `60`), `MONITOR_PORT` (default `8090`, exposed in `[Dockerfile:EXPOSE]`).

## Invariants
- Fixed 6-component contract: `MonitorService.__init__` requires input component keys in exact order `["frontend", "api", "worker", "rsshub", "public"]` and inserts `[server.py:SELF_COMPONENT]` (`"status-monitor"`) at index 4; the embedded UI rejects `/api/status` payloads without exactly 6 components and 72 buckets each (`[server.py:MonitorService.__init__]`, `[server.py:HTML_PAGE]`).
- CST timezone and half-open window: naive datetimes raise `ValueError`; `hours >= 1` produces contiguous natural CST hours over `[hour_floor(now) - (hours - 1)h, hour_floor(now) + 1h)` (`[aggregation.py:hour_floor]`, `[aggregation.py:_window]`, `[server.py:_aware_cst]`).
- Status state machine: a bucket is `None` (no checks), `"up"` (all checks `"up"`), or `"down"` (any non-`"up"`) (`[aggregation.py:_bucket]`); a component is `"up"` iff its latest check in window is `"up"` and within `interval_seconds * 2` seconds (`[aggregation.py:component_summary]`, `[aggregation.py:status_payload]`); `overall_status` is `"up"` iff all components are `"up"` (`[aggregation.py:status_payload]`); `status-monitor` is `"up"` on first cycle or when previous cycle completed within 120s (`[server.py:MonitorService.sample_once]`).
- Probe safety and sanitization: redirects are disabled (`[components.py:_NoRedirectHandler.redirect_request]`); a single monotonic deadline governs connection + 8 KiB chunked reads (`[components.py:probe]`, `[components.py:_read_body]`); `json_ok` requires HTTP `200`, `<= 64 KiB` body, and JSON object with `status == "ok"`, whereas `http` accepts `200 <= code < 400` and tolerates >64 KiB bodies; raw exceptions and URLs are stripped and errors are restricted to `[server.py:SAFE_ERRORS]` (`connection_failed`, `connection_timeout`, `http_error`, `invalid_response`) (`[components.py:probe]`, `[server.py:_safe_result]`).
- Concurrency, snapshots, and retention: `sample_once` serializes cycles under `_cycle_lock`, uses a 5-worker `ThreadPoolExecutor`, skips re-submitting still-inflight components (recording `connection_timeout`), commits all 6 checks plus 7-day pruning (`[server.py:RETENTION_DAYS]`) atomically with `PRAGMA busy_timeout = 5000`, and `payload()` reads all 6 components in a single `BEGIN` transaction (`[server.py:MonitorService.sample_once]`, `[server.py:MonitorService.payload]`, `[server.py:_connect]`).

## Side Effects
- Creates DB parent directories and initializes/writes/prunes SQLite `checks` rows on every probe cycle (`[server.py:init_db]`, `[server.py:MonitorService.sample_once]`).
- Issues outbound HTTP/HTTPS `GET` requests to the 5 configured endpoints (`[components.py:probe]`).
- Spawns a 5-worker `ThreadPoolExecutor` and a daemon sampling thread, and binds a single-threaded `HTTPServer` on `0.0.0.0:<MONITOR_PORT>` (`[server.py:MonitorService.__init__]`, `[server.py:main]`).
- Embedded client polls `GET /api/status` every `60000` ms with a 10s `AbortController` timeout and updates DOM via `textContent` (`[server.py:HTML_PAGE]`).

## Verification
- Run: `cd status-monitor && python3 -m unittest discover -p 'test_*.py' -v`
