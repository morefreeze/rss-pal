"""Read-only PostgreSQL telemetry client over SSH for RSS Pal Growth Dashboard."""

from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
import tempfile
import threading
import time
from dataclasses import dataclass
from datetime import datetime, timezone, timedelta
from typing import Any

CST = timezone(timedelta(hours=8))

JSON_START_MARKER = "__RSSPAL_GROWTH_JSON_START__"
JSON_END_MARKER = "__RSSPAL_GROWTH_JSON_END__"

# Admin browser visitor_ids excluded from PV / funnel telemetry queries
# (site_page_views & funnel_events are anonymous and carry no user_id column).
DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS: tuple[str, ...] = (
    "14b645c4-9097-4690-b547-639dc8e9218a",
    "546301eb-81ad-4c3f-8e9a-827facd0de30",
)

_UUID_RE = re.compile(r"^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$")

# Machine-pulse detection thresholds (read-only heuristics). Automation / headless acceptance
# runs open brand-new "direct" single-page sessions in dense batches and never convert.
# They are excluded from every funnel aggregate so only human traffic remains.
PULSE_LOOKBACK_DAYS = 30                 # only brand-new arrivals are pulse candidates
PULSE_MAX_PAGE_VIEWS = 4                 # a pulse session is a single page (maybe one reload)
PULSE_MAX_FOOTPRINT_SECONDS = 300        # ... loaded and abandoned within five minutes
PULSE_BURST_WINDOW_SECONDS = 300         # +/- window used to count neighbouring new arrivals
PULSE_BURST_MIN_VISITORS = 6             # ... a dense burst is >= 6 new direct visitors
PULSE_PAIR_WINDOW_SECONDS = 30           # ... or two identical sessions opened within 30 seconds


def parse_excluded_visitor_ids(raw: str | None) -> tuple[str, ...]:
    if raw is None:
        return DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS
    cleaned = [tok.strip().lower() for tok in raw.split(",") if tok.strip()]
    return tuple(tok for tok in cleaned if _UUID_RE.match(tok))


def build_read_only_funnel_sql(excluded_visitor_ids: tuple[str, ...] = DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS) -> str:
    valid_ids = [vid.lower() for vid in excluded_visitor_ids if _UUID_RE.match(vid)]
    if valid_ids:
        id_list = ", ".join(f"'{vid}'::uuid" for vid in valid_ids)
        # Admin fingerprints must never count as pulse candidates either.
        admin_candidate_filter = f"\n    AND visitor_id NOT IN ({id_list})"
        admin_branch = (
            "\nUNION\nSELECT visitor_id FROM (VALUES "
            + ", ".join(f"('{vid}'::uuid)" for vid in valid_ids)
            + ") AS admins(visitor_id)"
        )
    else:
        admin_candidate_filter = ""
        admin_branch = ""

    fe_filter = "AND visitor_id NOT IN (SELECT visitor_id FROM excluded_traffic_visitors)"
    spv_filter = fe_filter
    spv_join_filter = "AND spv.visitor_id NOT IN (SELECT visitor_id FROM excluded_traffic_visitors)"
    fe_sub_filter = "AND fe.visitor_id NOT IN (SELECT visitor_id FROM excluded_traffic_visitors)"

    return f"""
SET default_transaction_read_only = on;
WITH
visitor_events AS (
  SELECT visitor_id, at, 'page_view'::text AS kind, source AS source, NULL::text AS step FROM site_page_views
  UNION ALL
  SELECT visitor_id, at, 'funnel'::text AS kind, entry AS source, step AS step FROM funnel_events
),
visitor_profile AS (
  SELECT
    visitor_id,
    min(at) AS first_seen,
    count(*) FILTER (WHERE kind = 'page_view')::int AS page_views,
    COALESCE(bool_and(source = 'direct') FILTER (WHERE kind = 'page_view'), false) AS direct_only,
    COALESCE(bool_or(step = 'public_view') FILTER (WHERE kind = 'funnel'), false) AS saw_public_page,
    COALESCE(bool_or(step NOT IN ('public_view', 'first_read')) FILTER (WHERE kind = 'funnel'), false) AS saw_engaged_step,
    COALESCE(extract(epoch FROM (max(at) - min(at))), 0) AS footprint_seconds
  FROM visitor_events
  GROUP BY visitor_id
),
pulse_candidates AS (
  SELECT visitor_id, first_seen, saw_public_page
  FROM visitor_profile
  WHERE first_seen >= NOW() - INTERVAL '{PULSE_LOOKBACK_DAYS} days'
    AND page_views BETWEEN 1 AND {PULSE_MAX_PAGE_VIEWS}
    AND direct_only
    AND NOT saw_engaged_step
    AND footprint_seconds <= {PULSE_MAX_FOOTPRINT_SECONDS}{admin_candidate_filter}
),
burst_pulse AS (
  SELECT c.visitor_id FROM pulse_candidates c
  WHERE (SELECT count(*) FROM pulse_candidates o
         WHERE o.first_seen BETWEEN c.first_seen - INTERVAL '{PULSE_BURST_WINDOW_SECONDS} seconds'
                                AND c.first_seen + INTERVAL '{PULSE_BURST_WINDOW_SECONDS} seconds') >= {PULSE_BURST_MIN_VISITORS}
),
paired_pulse AS (
  SELECT c.visitor_id FROM pulse_candidates c
  WHERE NOT c.saw_public_page
    AND EXISTS (SELECT 1 FROM pulse_candidates o
                WHERE o.visitor_id <> c.visitor_id
                  AND abs(extract(epoch FROM (o.first_seen - c.first_seen))) <= {PULSE_PAIR_WINDOW_SECONDS})
),
pulse_visitors AS (
  SELECT visitor_id FROM burst_pulse
  UNION
  SELECT visitor_id FROM paired_pulse
),
excluded_traffic_visitors AS (
  SELECT visitor_id FROM pulse_visitors{admin_branch}
),
user_stats AS (
  SELECT
    count(*)::int AS total_users,
    count(*) FILTER (WHERE created_at >= (NOW() AT TIME ZONE 'UTC') - INTERVAL '24 hours')::int AS new_24h,
    count(*) FILTER (WHERE created_at >= (NOW() AT TIME ZONE 'UTC') - INTERVAL '72 hours')::int AS new_72h,
    count(*) FILTER (WHERE created_at >= (NOW() AT TIME ZONE 'UTC') - INTERVAL '7 days')::int AS new_7d
  FROM users
),
recent_users AS (
  SELECT json_agg(row_to_json(t)) AS items FROM (
    SELECT
      id,
      COALESCE(NULLIF(nickname, ''), left(username, 12) || '…') AS label,
      to_char((created_at AT TIME ZONE 'UTC') AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI') AS created_at_cst,
      to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"') AS created_at_utc
    FROM users
    ORDER BY created_at DESC
    LIMIT 10
  ) t
),
days AS (
  SELECT generate_series(
    (NOW() AT TIME ZONE 'Asia/Shanghai')::date - INTERVAL '13 days',
    (NOW() AT TIME ZONE 'Asia/Shanghai')::date,
    INTERVAL '1 day'
  )::date AS day
),
daily_users AS (
  SELECT json_agg(row_to_json(t) ORDER BY t.day) AS items FROM (
    SELECT
      to_char(d.day, 'YYYY-MM-DD') AS day,
      count(u.id)::int AS new_users,
      (SELECT count(*)::int FROM users u2 WHERE ((u2.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'Asia/Shanghai')::date <= d.day) AS cumulative_users
    FROM days d
    LEFT JOIN users u ON ((u.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'Asia/Shanghai')::date = d.day
    GROUP BY d.day
  ) t
),
funnel_7d AS (
  SELECT json_agg(row_to_json(t)) AS items FROM (
    SELECT step, entry, count(DISTINCT visitor_id)::int AS uv, count(*)::int AS events
    FROM funnel_events
    WHERE at >= NOW() - INTERVAL '7 days' {fe_filter}
    GROUP BY step, entry
    ORDER BY step, entry
  ) t
),
funnel_30d AS (
  SELECT json_agg(row_to_json(t)) AS items FROM (
    SELECT step, entry, count(DISTINCT visitor_id)::int AS uv, count(*)::int AS events
    FROM funnel_events
    WHERE at >= NOW() - INTERVAL '30 days' {fe_filter}
    GROUP BY step, entry
    ORDER BY step, entry
  ) t
),
traffic_sources AS (
  SELECT json_agg(row_to_json(t)) AS items FROM (
    SELECT
      source,
      count(DISTINCT visitor_id) FILTER (WHERE at >= NOW() - INTERVAL '24 hours')::int AS uv_24h,
      count(*) FILTER (WHERE at >= NOW() - INTERVAL '24 hours')::int AS pv_24h,
      count(DISTINCT visitor_id) FILTER (WHERE at >= NOW() - INTERVAL '72 hours')::int AS uv_72h,
      count(*) FILTER (WHERE at >= NOW() - INTERVAL '72 hours')::int AS pv_72h,
      count(DISTINCT visitor_id) FILTER (WHERE at >= NOW() - INTERVAL '7 days')::int AS uv_7d,
      count(*) FILTER (WHERE at >= NOW() - INTERVAL '7 days')::int AS pv_7d,
      count(DISTINCT visitor_id)::int AS uv_30d,
      count(*)::int AS pv_30d
    FROM site_page_views
    WHERE at >= NOW() - INTERVAL '30 days' {spv_filter}
    GROUP BY source
    ORDER BY pv_72h DESC, pv_30d DESC
  ) t
),
daily_traffic AS (
  SELECT json_agg(row_to_json(t) ORDER BY t.day) AS items FROM (
    SELECT
      to_char(d.day, 'YYYY-MM-DD') AS day,
      count(DISTINCT spv.visitor_id)::int AS total_uv,
      count(spv.event_id)::int AS total_pv,
      count(DISTINCT spv.visitor_id) FILTER (WHERE spv.source IN ('campaign', 'external'))::int AS acquisition_uv,
      (SELECT count(DISTINCT fe.visitor_id)::int FROM funnel_events fe WHERE fe.step = 'public_view' AND fe.entry = 'landing' AND (fe.at AT TIME ZONE 'Asia/Shanghai')::date = d.day {fe_sub_filter}) AS landing_uv,
      (SELECT count(DISTINCT fe.visitor_id)::int FROM funnel_events fe WHERE fe.step = 'cta_click' AND (fe.at AT TIME ZONE 'Asia/Shanghai')::date = d.day {fe_sub_filter}) AS cta_uv
    FROM days d
    LEFT JOIN site_page_views spv ON (spv.at AT TIME ZONE 'Asia/Shanghai')::date = d.day {spv_join_filter}
    GROUP BY d.day
  ) t
)
SELECT '__RSSPAL_GROWTH_JSON_START__' || json_build_object(
  'db_now', to_char(NOW() AT TIME ZONE 'Asia/Shanghai', 'YYYY-MM-DD HH24:MI:SS'),
  'db_now_utc', to_char(NOW() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
  'users', (SELECT row_to_json(user_stats) FROM user_stats),
  'recent_users', COALESCE((SELECT items FROM recent_users), '[]'::json),
  'daily_users_14d', COALESCE((SELECT items FROM daily_users), '[]'::json),
  'funnel_7d', COALESCE((SELECT items FROM funnel_7d), '[]'::json),
  'funnel_30d', COALESCE((SELECT items FROM funnel_30d), '[]'::json),
  'traffic_sources', COALESCE((SELECT items FROM traffic_sources), '[]'::json),
  'daily_traffic_14d', COALESCE((SELECT items FROM daily_traffic), '[]'::json)
)::text || '__RSSPAL_GROWTH_JSON_END__';
""".strip()


READ_ONLY_FUNNEL_SQL = build_read_only_funnel_sql(DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS)


@dataclass
class SSHConfig:
    host: str
    user: str = "ubuntu"
    port: int = 22
    key_path: str = "/run/secrets/ssh_key"
    known_hosts_path: str = "/run/secrets/known_hosts"
    remote_dir: str = "/opt/rss-pal"
    pg_user: str = "postgres"
    pg_db: str = "rsspal"
    connect_timeout: int = 8
    command_timeout: int = 20
    excluded_visitor_ids: tuple[str, ...] = DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS

    @classmethod
    def from_env(cls) -> "SSHConfig":
        return cls(
            host=os.environ.get("PROD_SSH_HOST", "").strip(),
            user=os.environ.get("PROD_SSH_USER", "ubuntu").strip() or "ubuntu",
            port=int(os.environ.get("PROD_SSH_PORT", "22")),
            key_path=os.environ.get("PROD_SSH_KEY_PATH", "/run/secrets/ssh_key").strip(),
            known_hosts_path=os.environ.get("PROD_SSH_KNOWN_HOSTS_PATH", "/run/secrets/known_hosts").strip(),
            remote_dir=os.environ.get("PROD_REMOTE_DIR", "/opt/rss-pal").strip() or "/opt/rss-pal",
            pg_user=os.environ.get("PROD_PG_USER", "postgres").strip() or "postgres",
            pg_db=os.environ.get("PROD_PG_DB", "rsspal").strip() or "rsspal",
            connect_timeout=int(os.environ.get("PROD_SSH_CONNECT_TIMEOUT", "8")),
            command_timeout=int(os.environ.get("PROD_SSH_COMMAND_TIMEOUT", "20")),
            excluded_visitor_ids=parse_excluded_visitor_ids(os.environ.get("EXCLUDED_ADMIN_VISITOR_IDS")),
        )


def extract_json_payload(stdout: str) -> dict[str, Any]:
    """Extract the JSON payload wrapped between sentinel markers, ignoring SSH MOTD banners."""
    start = stdout.find(JSON_START_MARKER)
    if start == -1:
        raise ValueError("Missing JSON start marker in psql output")
    start += len(JSON_START_MARKER)
    end = stdout.find(JSON_END_MARKER, start)
    if end == -1:
        raise ValueError("Missing JSON end marker in psql output")
    raw = stdout[start:end].strip()
    return json.loads(raw)


def _prepare_private_key(source_path: str) -> str:
    """Copy a bind-mounted SSH key into a private 0600 temp file for OpenSSH on macOS Docker."""
    if not source_path or not os.path.isfile(source_path):
        raise FileNotFoundError(f"SSH key not found: {source_path}")
    fd, tmp_path = tempfile.mkstemp(prefix="rsspal_ssh_", dir="/tmp")
    try:
        os.chmod(tmp_path, 0o600)
        with os.fdopen(fd, "wb") as dst, open(source_path, "rb") as src:
            shutil.copyfileobj(src, dst)
        os.chmod(tmp_path, 0o600)
        return tmp_path
    except Exception:
        try:
            os.unlink(tmp_path)
        except OSError:
            pass
        raise


def build_ssh_command(cfg: SSHConfig, key_file: str) -> list[str]:
    remote_cmd = (
        f"cd {cfg.remote_dir} && "
        f"docker compose exec -T postgres psql -U {cfg.pg_user} -d {cfg.pg_db} -At -q -v ON_ERROR_STOP=1"
    )
    cmd = [
        "ssh",
        "-i",
        key_file,
        "-p",
        str(cfg.port),
        "-o",
        "BatchMode=yes",
        "-o",
        f"ConnectTimeout={cfg.connect_timeout}",
        "-o",
        "IdentitiesOnly=yes",
    ]
    if cfg.known_hosts_path and os.path.isfile(cfg.known_hosts_path):
        cmd.extend(["-o", f"UserKnownHostsFile={cfg.known_hosts_path}", "-o", "StrictHostKeyChecking=yes"])
    else:
        cmd.extend(["-o", "StrictHostKeyChecking=accept-new"])
    cmd.append(f"{cfg.user}@{cfg.host}")
    cmd.append(remote_cmd)
    return cmd


class ProdDBClient:
    """Thread-safe TTL-cached read-only client for production Postgres metrics."""

    def __init__(
        self,
        config: SSHConfig | None = None,
        cache_ttl_seconds: int | None = None,
        runner: Any = None,
    ) -> None:
        self.config = config or SSHConfig.from_env()
        self.cache_ttl_seconds = (
            cache_ttl_seconds
            if cache_ttl_seconds is not None
            else int(os.environ.get("DB_CACHE_TTL_SECONDS", "120"))
        )
        self._runner = runner or subprocess.run
        self._lock = threading.Lock()
        self._cache_data: dict[str, Any] | None = None
        self._cache_ts: float = 0.0
        self._last_error: str | None = None
        self._last_attempt_cst: str | None = None

    def is_configured(self) -> bool:
        return bool(self.config.host)

    def fetch_live(self) -> dict[str, Any]:
        if not self.config.host:
            raise RuntimeError("PROD_SSH_HOST is not configured")
        tmp_key = _prepare_private_key(self.config.key_path)
        try:
            cmd = build_ssh_command(self.config, tmp_key)
            started = time.monotonic()
            proc = self._runner(
                cmd,
                input=build_read_only_funnel_sql(self.config.excluded_visitor_ids),
                text=True,
                capture_output=True,
                timeout=self.config.command_timeout,
            )
            elapsed_ms = int((time.monotonic() - started) * 1000)
            if proc.returncode != 0:
                stderr_preview = (proc.stderr or "").strip().splitlines()[-3:]
                raise RuntimeError(
                    f"SSH psql failed (code {proc.returncode}): {' | '.join(stderr_preview)}"
                )
            payload = extract_json_payload(proc.stdout)
            now_cst = datetime.now(CST)
            payload["fetched_at_cst"] = now_cst.strftime("%Y-%m-%d %H:%M:%S")
            payload["fetched_at_utc"] = datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
            payload["query_ms"] = elapsed_ms
            return payload
        finally:
            try:
                os.unlink(tmp_key)
            except OSError:
                pass

    def peek_metrics(self) -> dict[str, Any] | None:
        """Return the in-memory snapshot without any network I/O.

        The approval page must open instantly even when the cache is cold, so
        it renders whatever the last successful fetch produced and lets the
        dashboard fetch refresh in the background. ``None`` means nothing has
        been fetched yet in this process.
        """
        with self._lock:
            if self._cache_data is None:
                return None
            age = time.monotonic() - self._cache_ts
            fresh = age < self.cache_ttl_seconds
            return {
                "status": "ok",
                "source": "live_cache" if fresh else "live_stale_cache",
                "stale": not fresh,
                "error": self._last_error,
                "last_attempt_cst": self._last_attempt_cst,
                "data": self._cache_data,
            }

    def get_metrics(self, force_refresh: bool = False) -> dict[str, Any]:
        now = time.monotonic()
        with self._lock:
            if (
                not force_refresh
                and self._cache_data is not None
                and (now - self._cache_ts) < self.cache_ttl_seconds
            ):
                return {
                    "status": "ok",
                    "source": "live_cache",
                    "stale": False,
                    "error": None,
                    "last_attempt_cst": self._last_attempt_cst,
                    "data": self._cache_data,
                }

            self._last_attempt_cst = datetime.now(CST).strftime("%Y-%m-%d %H:%M:%S")
            try:
                fresh = self.fetch_live()
                self._cache_data = fresh
                self._cache_ts = time.monotonic()
                self._last_error = None
                return {
                    "status": "ok",
                    "source": "live",
                    "stale": False,
                    "error": None,
                    "last_attempt_cst": self._last_attempt_cst,
                    "data": fresh,
                }
            except Exception as exc:
                self._last_error = str(exc)
                if self._cache_data is not None:
                    return {
                        "status": "degraded",
                        "source": "live_stale_cache",
                        "stale": True,
                        "error": self._last_error,
                        "last_attempt_cst": self._last_attempt_cst,
                        "data": self._cache_data,
                    }
                return {
                    "status": "error",
                    "source": "unavailable",
                    "stale": True,
                    "error": self._last_error,
                    "last_attempt_cst": self._last_attempt_cst,
                    "data": None,
                }
