#!/usr/bin/env python3
"""Mihomo API traffic quota guard daemon.

Tracks proxied-only traffic (excluding DIRECT/REJECT connections) via Mihomo's
local external-controller REST API across hourly, daily, and monthly windows.
When any window reaches its limit, degrades Mihomo to ``direct`` mode, closes
active proxied connections immediately, and sends a Feishu alert including the
exact unlock timestamp. Automatically restores ``rule`` mode and sends a
recovery notification once all exceeded windows have rolled over.
"""

from __future__ import annotations

import argparse
import calendar
import datetime as dt
import json
import logging
import os
import re
import signal
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable
from zoneinfo import ZoneInfo

LOG = logging.getLogger("mihomo_traffic_guard")

MIB = 1024 * 1024
GIB = 1024 * 1024 * 1024

DEFAULT_HOURLY_LIMIT_BYTES = 500 * MIB
DEFAULT_DAILY_LIMIT_BYTES = 1 * GIB
DEFAULT_MONTHLY_LIMIT_BYTES = 20 * GIB

NON_PROXIED_CHAINS = frozenset({"DIRECT", "REJECT", "REJECT-DROP", "PASS"})
VALID_FEISHU_RECEIVE_ID_TYPES = frozenset({"open_id", "user_id", "union_id", "email", "chat_id"})
WINDOW_LABELS = {
    "hourly": "每小时",
    "daily": "每日",
    "monthly": "每月",
}


class NoRedirectHandler(urllib.request.HTTPRedirectHandler):
    """Reject HTTP redirects so credentials/tokens are never forwarded."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise urllib.error.HTTPError(req.full_url, code, "redirect rejected", headers, fp)


def _build_direct_opener() -> urllib.request.OpenerDirector:
    """Return an opener that bypasses all HTTP(S)_PROXY env vars and redirects."""
    return urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirectHandler())


def parse_env_file(path: str | Path) -> dict[str, str]:
    """Parse simple KEY=VALUE lines from an env file without mutating os.environ."""
    result: dict[str, str] = {}
    p = Path(path)
    if not p.is_file():
        return result
    try:
        raw = p.read_text(encoding="utf-8")
    except OSError:
        return result
    for line in raw.splitlines():
        s = line.strip()
        if not s or s.startswith("#") or "=" not in s:
            continue
        if s.startswith("export "):
            s = s[len("export "):].strip()
            if "=" not in s:
                continue
        key, val = s.split("=", 1)
        key = key.strip()
        val = val.strip()
        if not key:
            continue
        if len(val) >= 2 and val[0] == val[-1] and val[0] in ("'", '"'):
            val = val[1:-1]
        result[key] = val
    return result


def parse_byte_size(raw: str | int, default: int) -> int:
    """Parse byte size like '500M', '1G', '20GiB', or integer bytes."""
    if isinstance(raw, int):
        return raw if raw > 0 else default
    s = str(raw or "").strip()
    if not s:
        return default
    if s.isdigit():
        val = int(s)
        return val if val > 0 else default
    m = re.fullmatch(r"(\d+(?:\.\d+)?)\s*([kKmMgGtT])(?:i?[bB])?", s)
    if not m:
        raise ValueError(f"invalid byte size: {raw!r}")
    num = float(m.group(1))
    unit = m.group(2).upper()
    factor = {"K": 1024, "M": MIB, "G": GIB, "T": 1024 * GIB}[unit]
    val = int(round(num * factor))
    if val <= 0:
        raise ValueError(f"byte size must be positive: {raw!r}")
    return val


def format_bytes(num_bytes: int) -> str:
    """Format byte counts in readable binary units."""
    val = float(max(0, int(num_bytes)))
    if val >= GIB:
        return f"{val / GIB:.2f} GiB"
    if val >= MIB:
        return f"{val / MIB:.1f} MiB"
    if val >= 1024:
        return f"{val / 1024:.1f} KiB"
    return f"{int(val)} B"


def format_duration_zh(seconds: float) -> str:
    """Format remaining duration until unlock in compact Chinese."""
    total = max(0, int(round(seconds)))
    days, rem = divmod(total, 86400)
    hours, rem = divmod(rem, 3600)
    minutes, secs = divmod(rem, 60)
    parts: list[str] = []
    if days:
        parts.append(f"{days}天")
    if hours:
        parts.append(f"{hours}小时")
    if minutes:
        parts.append(f"{minutes}分钟")
    if not parts:
        parts.append(f"{secs}秒")
    return "".join(parts)


def is_proxied_connection(conn: dict[str, Any]) -> bool:
    """Return True iff the Mihomo connection traversed an outbound proxy node."""
    chains = conn.get("chains")
    if not isinstance(chains, list) or not chains:
        return False
    normalized = [str(c).strip() for c in chains if str(c).strip()]
    if not normalized:
        return False
    return not any(c.upper() in NON_PROXIED_CHAINS for c in normalized)


def connection_multiplier(conn: dict[str, Any], multipliers: dict[str, float]) -> float:
    """Resolve optional billing multiplier from node/chain names."""
    if not multipliers:
        return 1.0
    chains = conn.get("chains")
    if not isinstance(chains, list):
        return 1.0
    for name in chains:
        s = str(name)
        if s in multipliers:
            val = float(multipliers[s])
            return val if val > 0 else 1.0
    return 1.0


def _month_anchor(year: int, month: int, reset_day: int, reset_hour: int, reset_minute: int, tz: ZoneInfo) -> dt.datetime:
    last_day = calendar.monthrange(year, month)[1]
    day = min(max(1, reset_day), last_day)
    return dt.datetime(year, month, day, reset_hour, reset_minute, 0, tzinfo=tz)


def compute_window_bounds(
    now_utc: dt.datetime,
    tz_name: str,
    monthly_reset_day: int = 25,
    monthly_reset_hour: int = 0,
    monthly_reset_minute: int = 0,
) -> dict[str, tuple[str, dt.datetime]]:
    """Compute (window_key, next_reset_time_in_tz) for hourly, daily, and monthly."""
    tz = ZoneInfo(tz_name)
    local = now_utc.astimezone(tz)

    hour_start = local.replace(minute=0, second=0, microsecond=0)
    hour_reset = hour_start + dt.timedelta(hours=1)
    hour_key = hour_start.strftime("%Y-%m-%dT%H")

    day_start = local.replace(hour=0, minute=0, second=0, microsecond=0)
    day_reset = day_start + dt.timedelta(days=1)
    day_key = day_start.strftime("%Y-%m-%d")

    this_anchor = _month_anchor(local.year, local.month, monthly_reset_day, monthly_reset_hour, monthly_reset_minute, tz)
    if local >= this_anchor:
        month_start = this_anchor
        next_year = local.year + (1 if local.month == 12 else 0)
        next_month = 1 if local.month == 12 else local.month + 1
        month_reset = _month_anchor(next_year, next_month, monthly_reset_day, monthly_reset_hour, monthly_reset_minute, tz)
    else:
        prev_year = local.year - (1 if local.month == 1 else 0)
        prev_month = 12 if local.month == 1 else local.month - 1
        month_start = _month_anchor(prev_year, prev_month, monthly_reset_day, monthly_reset_hour, monthly_reset_minute, tz)
        month_reset = this_anchor
    month_key = month_start.strftime("%Y-%m-%dT%H:%M")

    return {
        "hourly": (hour_key, hour_reset),
        "daily": (day_key, day_reset),
        "monthly": (month_key, month_reset),
    }


def valid_feishu_base_url(raw: str) -> bool:
    """Allow HTTPS remote endpoints or loopback HTTP (for tests)."""
    try:
        parsed = urllib.parse.urlparse(raw)
    except ValueError:
        return False
    if not parsed.hostname or parsed.username or parsed.password or parsed.query or parsed.fragment:
        return False
    if parsed.path not in ("", "/"):
        return False
    if parsed.scheme == "https":
        return True
    return parsed.scheme == "http" and parsed.hostname in ("127.0.0.1", "localhost", "::1")


@dataclass
class GuardConfig:
    mihomo_api_url: str = "http://127.0.0.1:9090"
    mihomo_secret: str = ""
    state_file: str = "/var/lib/mihomo-guard/state.json"
    poll_interval_seconds: float = 2.0
    timezone: str = "Asia/Shanghai"
    hourly_limit_bytes: int = DEFAULT_HOURLY_LIMIT_BYTES
    daily_limit_bytes: int = DEFAULT_DAILY_LIMIT_BYTES
    monthly_limit_bytes: int = DEFAULT_MONTHLY_LIMIT_BYTES
    monthly_reset_day: int = 25
    monthly_reset_hour: int = 0
    monthly_reset_minute: int = 0
    normal_mode: str = "rule"
    degraded_mode: str = "direct"
    node_multipliers: dict[str, float] = field(default_factory=dict)
    feishu_app_id: str = ""
    feishu_app_secret: str = ""
    feishu_receive_id: str = ""
    feishu_receive_id_type: str = "open_id"
    feishu_base_url: str = "https://open.feishu.cn"
    feishu_override_receive_id: str = ""
    feishu_override_receive_id_type: str = ""
    feishu_target_db_cmd: str = ""
    http_timeout_seconds: float = 5.0

    @property
    def limits(self) -> dict[str, int]:
        return {
            "hourly": self.hourly_limit_bytes,
            "daily": self.daily_limit_bytes,
            "monthly": self.monthly_limit_bytes,
        }

    @classmethod
    def from_env(cls, environ: dict[str, str] | None = None) -> "GuardConfig":
        env = dict(os.environ if environ is None else environ)
        env_file = env.get("RSS_PAL_ENV_FILE", "/opt/rss-pal/.env").strip()
        file_env = parse_env_file(env_file) if env_file else {}

        def get(key: str, default: str = "") -> str:
            val = env.get(key)
            if val is not None and val.strip() != "":
                return val.strip()
            fval = file_env.get(key)
            if fval is not None and fval.strip() != "":
                return fval.strip()
            return default

        secret = env.get("MIHOMO_SECRET", "").strip()
        secret_file = env.get("MIHOMO_SECRET_FILE", "/etc/mihomo/controller.secret").strip()
        if not secret and secret_file and Path(secret_file).is_file():
            try:
                secret = Path(secret_file).read_text(encoding="utf-8").strip()
            except OSError:
                secret = ""

        multipliers_raw = env.get("NODE_MULTIPLIERS_JSON", "").strip()
        multipliers: dict[str, float] = {}
        if multipliers_raw:
            parsed = json.loads(multipliers_raw)
            if isinstance(parsed, dict):
                multipliers = {str(k): float(v) for k, v in parsed.items() if float(v) > 0}

        default_db_cmd = (
            'docker exec rss-pal-postgres-1 psql -U postgres -d rsspal -At -F "\t" '
            '-c "SELECT receive_id_type, receive_id FROM ops_alert_feishu_target WHERE id = true LIMIT 1;"'
        )
        db_cmd = env.get("FEISHU_TARGET_DB_CMD")
        if db_cmd is None:
            db_cmd = default_db_cmd

        return cls(
            mihomo_api_url=env.get("MIHOMO_API_URL", "http://127.0.0.1:9090").strip().rstrip("/"),
            mihomo_secret=secret,
            state_file=env.get("STATE_FILE", "/var/lib/mihomo-guard/state.json").strip(),
            poll_interval_seconds=max(0.5, float(env.get("POLL_INTERVAL_SECONDS", "2"))),
            timezone=env.get("TIMEZONE", "Asia/Shanghai").strip(),
            hourly_limit_bytes=parse_byte_size(env.get("HOURLY_LIMIT", ""), DEFAULT_HOURLY_LIMIT_BYTES),
            daily_limit_bytes=parse_byte_size(env.get("DAILY_LIMIT", ""), DEFAULT_DAILY_LIMIT_BYTES),
            monthly_limit_bytes=parse_byte_size(env.get("MONTHLY_LIMIT", ""), DEFAULT_MONTHLY_LIMIT_BYTES),
            monthly_reset_day=int(env.get("MONTHLY_RESET_DAY", "25")),
            monthly_reset_hour=int(env.get("MONTHLY_RESET_HOUR", "0")),
            monthly_reset_minute=int(env.get("MONTHLY_RESET_MINUTE", "0")),
            normal_mode=env.get("NORMAL_MODE", "rule").strip().lower() or "rule",
            degraded_mode=env.get("DEGRADED_MODE", "direct").strip().lower() or "direct",
            node_multipliers=multipliers,
            feishu_app_id=get("OPS_ALERT_FEISHU_APP_ID"),
            feishu_app_secret=get("OPS_ALERT_FEISHU_APP_SECRET"),
            feishu_receive_id=get("OPS_ALERT_FEISHU_RECEIVE_ID"),
            feishu_receive_id_type=get("OPS_ALERT_FEISHU_RECEIVE_ID_TYPE", "open_id"),
            feishu_base_url=get("OPS_ALERT_FEISHU_BASE_URL", "https://open.feishu.cn").rstrip("/"),
            feishu_override_receive_id=env.get("GUARD_FEISHU_RECEIVE_ID", "").strip(),
            feishu_override_receive_id_type=env.get("GUARD_FEISHU_RECEIVE_ID_TYPE", "").strip(),
            feishu_target_db_cmd=db_cmd.strip(),
            http_timeout_seconds=max(1.0, float(env.get("HTTP_TIMEOUT_SECONDS", "5"))),
        )


class MihomoClient:
    """Minimal loopback HTTP client for Mihomo external-controller."""

    def __init__(self, base_url: str, secret: str = "", timeout: float = 5.0):
        self.base_url = base_url.rstrip("/")
        self.secret = secret
        self.timeout = timeout
        self._opener = _build_direct_opener()

    def _request(self, method: str, path: str, payload: dict[str, Any] | None = None) -> tuple[int, bytes]:
        url = f"{self.base_url}{path}"
        headers: dict[str, str] = {}
        data: bytes | None = None
        if self.secret:
            headers["Authorization"] = f"Bearer {self.secret}"
        if payload is not None:
            data = json.dumps(payload).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(url, data=data, headers=headers, method=method)
        try:
            with self._opener.open(req, timeout=self.timeout) as resp:
                return resp.status, resp.read(4 * MIB)
        except urllib.error.HTTPError as exc:
            raise RuntimeError(f"Mihomo API {method} {path} returned HTTP {exc.code}") from None
        except urllib.error.URLError:
            raise RuntimeError(f"Mihomo API {method} {path} request failed") from None

    def get_connections(self) -> list[dict[str, Any]]:
        _, raw = self._request("GET", "/connections")
        body = json.loads(raw.decode("utf-8"))
        conns = body.get("connections")
        return conns if isinstance(conns, list) else []

    def get_mode(self) -> str:
        _, raw = self._request("GET", "/configs")
        body = json.loads(raw.decode("utf-8"))
        return str(body.get("mode") or "").strip().lower()

    def set_mode(self, mode: str) -> None:
        self._request("PATCH", "/configs", {"mode": mode})

    def close_connection(self, conn_id: str) -> None:
        encoded = urllib.parse.quote(conn_id, safe="")
        self._request("DELETE", f"/connections/{encoded}")


class FeishuNotifier:
    """Send Feishu app text alerts reusing RSS Pal's Feishu App credentials & target."""

    def __init__(
        self,
        app_id: str,
        app_secret: str,
        fallback_receive_id: str,
        fallback_receive_id_type: str = "open_id",
        base_url: str = "https://open.feishu.cn",
        override_receive_id: str = "",
        override_receive_id_type: str = "",
        dynamic_target_loader: Callable[[], tuple[str, str] | None] | None = None,
        timeout: float = 10.0,
    ):
        self.app_id = app_id.strip()
        self.app_secret = app_secret.strip()
        self.fallback_receive_id = fallback_receive_id.strip()
        self.fallback_receive_id_type = fallback_receive_id_type.strip() or "open_id"
        self.base_url = base_url.strip().rstrip("/") or "https://open.feishu.cn"
        self.override_receive_id = override_receive_id.strip()
        self.override_receive_id_type = override_receive_id_type.strip()
        self.dynamic_target_loader = dynamic_target_loader
        self.timeout = timeout
        self._opener = _build_direct_opener()
        self._token = ""
        self._token_refresh_at = 0.0

    def configured(self) -> bool:
        return bool(self.app_id and self.app_secret and valid_feishu_base_url(self.base_url))

    def resolve_target(self) -> tuple[str, str] | None:
        if self.override_receive_id:
            rtype = self.override_receive_id_type or self.fallback_receive_id_type
            if rtype in VALID_FEISHU_RECEIVE_ID_TYPES:
                return rtype, self.override_receive_id
        if self.dynamic_target_loader is not None:
            try:
                loaded = self.dynamic_target_loader()
                if loaded and loaded[0] in VALID_FEISHU_RECEIVE_ID_TYPES and loaded[1]:
                    return loaded[0], loaded[1]
            except Exception:
                LOG.warning("dynamic Feishu target lookup failed; falling back to static recipient")
        if self.fallback_receive_id and self.fallback_receive_id_type in VALID_FEISHU_RECEIVE_ID_TYPES:
            return self.fallback_receive_id_type, self.fallback_receive_id
        return None

    def _post_json(self, path: str, payload: dict[str, Any], token: str = "", stage: str = "request") -> dict[str, Any]:
        url = f"{self.base_url}{path}"
        headers = {"Content-Type": "application/json"}
        if token:
            headers["Authorization"] = f"Bearer {token}"
        req = urllib.request.Request(
            url,
            data=json.dumps(payload).encode("utf-8"),
            headers=headers,
            method="POST",
        )
        try:
            with self._opener.open(req, timeout=self.timeout) as resp:
                if resp.status != 200:
                    raise RuntimeError(f"Feishu {stage} HTTP {resp.status}")
                raw = resp.read(64 * 1024)
        except urllib.error.HTTPError as exc:
            raise RuntimeError(f"Feishu {stage} HTTP {exc.code}") from None
        except urllib.error.URLError:
            raise RuntimeError(f"Feishu {stage} request failed") from None

        try:
            body = json.loads(raw.decode("utf-8"))
        except Exception:
            raise RuntimeError(f"invalid Feishu {stage} response") from None
        if not isinstance(body, dict) or body.get("code") != 0:
            code = body.get("code") if isinstance(body, dict) else "unknown"
            raise RuntimeError(f"Feishu {stage} rejected (code {code})")
        return body

    def _get_tenant_token(self) -> str:
        now = time.time()
        if self._token and now < self._token_refresh_at:
            return self._token
        body = self._post_json(
            "/open-apis/auth/v3/tenant_access_token/internal",
            {"app_id": self.app_id, "app_secret": self.app_secret},
            stage="token",
        )
        token = str(body.get("tenant_access_token") or "")
        expire = int(body.get("expire") or 0)
        if not token or expire <= 0:
            raise RuntimeError("invalid Feishu tenant token response")
        lifetime = min(expire, 86400)
        self._token = token
        self._token_refresh_at = now + max(30, lifetime - min(60, lifetime // 10))
        return token

    def send_text(self, text: str) -> bool:
        if not self.configured():
            LOG.warning("Feishu notifier not configured; skipping alert")
            return False
        target = self.resolve_target()
        if not target:
            LOG.warning("Feishu recipient not configured; skipping alert")
            return False
        receive_id_type, receive_id = target
        token = self._get_tenant_token()
        query = urllib.parse.urlencode({"receive_id_type": receive_id_type})
        try:
            self._post_json(
                f"/open-apis/im/v1/messages?{query}",
                {
                    "receive_id": receive_id,
                    "msg_type": "text",
                    "content": json.dumps({"text": text}, ensure_ascii=False),
                },
                token=token,
                stage="message",
            )
        except Exception:
            # Clear cached token in case it was invalidated upstream before expiry.
            self._token = ""
            self._token_refresh_at = 0.0
            raise
        return True


def make_db_target_loader(cmd: str) -> Callable[[], tuple[str, str] | None] | None:
    if not cmd:
        return None

    def _load() -> tuple[str, str] | None:
        proc = subprocess.run(
            cmd,
            shell=True,
            capture_output=True,
            text=True,
            timeout=5,
            check=False,
        )
        if proc.returncode != 0:
            return None
        for line in proc.stdout.splitlines():
            parts = line.strip().split("\t")
            if len(parts) == 2 and parts[0] in VALID_FEISHU_RECEIVE_ID_TYPES and parts[1].strip():
                return parts[0].strip(), parts[1].strip()
        return None

    return _load


def default_state(bounds: dict[str, tuple[str, dt.datetime]]) -> dict[str, Any]:
    return {
        "version": 1,
        "windows": {
            name: {
                "key": key,
                "bytes": 0,
                "reset_at": reset_dt.isoformat(),
            }
            for name, (key, reset_dt) in bounds.items()
        },
        "seen_connections": {},
        "degraded": False,
        "exceeded_windows": [],
        "unlock_at": None,
        "last_alert_unlock_at": None,
        "last_alert_windows": [],
        "last_alert_attempt_at": None,
        "limits": {
            "hourly": DEFAULT_HOURLY_LIMIT_BYTES,
            "daily": DEFAULT_DAILY_LIMIT_BYTES,
            "monthly": DEFAULT_MONTHLY_LIMIT_BYTES,
        },
        "timezone": "Asia/Shanghai",
        "monthly_reset_day": 25,
        "monthly_reset_hour": 0,
        "monthly_reset_minute": 0,
        "normal_mode": "rule",
        "degraded_mode": "direct",
        "current_mode": "",
        "active_proxied_connections": 0,
        "poll_ok": True,
        "last_error": "",
        "updated_at": None,
    }


def load_state(path: str | Path, bounds: dict[str, tuple[str, dt.datetime]]) -> dict[str, Any]:
    p = Path(path)
    if not p.is_file():
        return default_state(bounds)
    try:
        data = json.loads(p.read_text(encoding="utf-8"))
        if not isinstance(data, dict) or not isinstance(data.get("windows"), dict):
            return default_state(bounds)
        base = default_state(bounds)
        for w in ("hourly", "daily", "monthly"):
            if isinstance(data["windows"].get(w), dict):
                base["windows"][w] = {
                    "key": str(data["windows"][w].get("key") or bounds[w][0]),
                    "bytes": max(0, int(data["windows"][w].get("bytes") or 0)),
                    "reset_at": str(data["windows"][w].get("reset_at") or bounds[w][1].isoformat()),
                }
        if isinstance(data.get("seen_connections"), dict):
            base["seen_connections"] = {
                str(k): max(0, int(v)) for k, v in data["seen_connections"].items()
            }
        base["degraded"] = bool(data.get("degraded", False))
        base["exceeded_windows"] = [str(w) for w in (data.get("exceeded_windows") or []) if w in WINDOW_LABELS]
        base["unlock_at"] = data.get("unlock_at")
        base["last_alert_unlock_at"] = data.get("last_alert_unlock_at")
        base["last_alert_windows"] = [str(w) for w in (data.get("last_alert_windows") or []) if w in WINDOW_LABELS]
        base["last_alert_attempt_at"] = data.get("last_alert_attempt_at")
        if isinstance(data.get("limits"), dict):
            base["limits"] = {
                w: max(1, int(data["limits"].get(w) or base["limits"][w]))
                for w in ("hourly", "daily", "monthly")
            }
        base["timezone"] = str(data.get("timezone") or base["timezone"])
        base["monthly_reset_day"] = int(data.get("monthly_reset_day") or base["monthly_reset_day"])
        base["monthly_reset_hour"] = int(data.get("monthly_reset_hour") if data.get("monthly_reset_hour") is not None else base["monthly_reset_hour"])
        base["monthly_reset_minute"] = int(data.get("monthly_reset_minute") if data.get("monthly_reset_minute") is not None else base["monthly_reset_minute"])
        base["normal_mode"] = str(data.get("normal_mode") or base["normal_mode"])
        base["degraded_mode"] = str(data.get("degraded_mode") or base["degraded_mode"])
        base["current_mode"] = str(data.get("current_mode") or "")
        base["active_proxied_connections"] = max(0, int(data.get("active_proxied_connections") or 0))
        base["poll_ok"] = bool(data.get("poll_ok", True))
        base["last_error"] = str(data.get("last_error") or "")
        base["updated_at"] = data.get("updated_at")
        return base
    except Exception:
        LOG.warning("corrupted guard state file; starting fresh state")
        return default_state(bounds)


def save_state_atomic(path: str | Path, state: dict[str, Any]) -> None:
    p = Path(path)
    p.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp_name = tempfile.mkstemp(prefix=".state.", suffix=".tmp", dir=str(p.parent))
    try:
        # state.json contains only sanitized byte counters and timestamps (no secrets),
        # so 0644 allows read-only container bind-mount inspection by the Lark bot.
        os.fchmod(fd, 0o644)
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            json.dump(state, fh, ensure_ascii=False, indent=2, sort_keys=True)
            fh.write("\n")
            fh.flush()
            os.fsync(fh.fileno())
        os.replace(tmp_name, p)
    except Exception:
        try:
            os.unlink(tmp_name)
        except OSError:
            pass
        raise


class TrafficGuard:
    """Core state machine for quota enforcement and notifications."""

    def __init__(
        self,
        config: GuardConfig,
        mihomo: MihomoClient,
        notifier: FeishuNotifier | None = None,
        now_fn: Callable[[], dt.datetime] | None = None,
    ):
        self.config = config
        self.mihomo = mihomo
        self.notifier = notifier
        self.now_fn = now_fn or (lambda: dt.datetime.now(dt.timezone.utc))
        initial_bounds = self._bounds(self.now_fn())
        self.state = load_state(self.config.state_file, initial_bounds)

    def _bounds(self, now_utc: dt.datetime) -> dict[str, tuple[str, dt.datetime]]:
        return compute_window_bounds(
            now_utc,
            self.config.timezone,
            self.config.monthly_reset_day,
            self.config.monthly_reset_hour,
            self.config.monthly_reset_minute,
        )

    def _roll_windows(self, bounds: dict[str, tuple[str, dt.datetime]]) -> None:
        for name, (key, reset_dt) in bounds.items():
            entry = self.state["windows"][name]
            if entry["key"] != key:
                entry["key"] = key
                entry["bytes"] = 0
            entry["reset_at"] = reset_dt.isoformat()

    def _format_usage_lines(self) -> list[str]:
        limits = self.config.limits
        lines = []
        for name in ("hourly", "daily", "monthly"):
            used = self.state["windows"][name]["bytes"]
            lim = limits[name]
            pct = (used / lim * 100.0) if lim > 0 else 0.0
            extra = f"（每月{self.config.monthly_reset_day}日重置）" if name == "monthly" else ""
            lines.append(f"- {WINDOW_LABELS[name]}{extra}：{format_bytes(used)} / {format_bytes(lim)}（{pct:.1f}%）")
        return lines

    def _build_degrade_alert(
        self,
        now_utc: dt.datetime,
        exceeded: list[str],
        unlock_dt: dt.datetime,
        closed_count: int,
    ) -> str:
        tz = ZoneInfo(self.config.timezone)
        local_now = now_utc.astimezone(tz)
        local_unlock = unlock_dt.astimezone(tz)
        remaining = format_duration_zh((local_unlock - local_now).total_seconds())
        triggered = "、".join(
            f"{WINDOW_LABELS[w]}（上限 {format_bytes(self.config.limits[w])}）" for w in exceeded
        )
        lines = [
            "⚠️ Mihomo 代理流量超额，已自动降级为 DIRECT",
            f"触发时间：{local_now.strftime('%Y-%m-%d %H:%M:%S')} ({self.config.timezone})",
            f"触发周期：{triggered}",
            f"解锁时间：{local_unlock.strftime('%Y-%m-%d %H:%M:%S')} ({self.config.timezone})（约 {remaining} 后自动恢复）",
            f"当前动作：已切换为 {self.config.degraded_mode} 模式，并断开 {closed_count} 条活跃代理连接",
            "三周期代理用量：",
            *self._format_usage_lines(),
        ]
        return "\n".join(lines)

    def _build_recovery_alert(self, now_utc: dt.datetime, bounds: dict[str, tuple[str, dt.datetime]]) -> str:
        tz = ZoneInfo(self.config.timezone)
        local_now = now_utc.astimezone(tz)
        next_month_reset = bounds["monthly"][1].astimezone(tz)
        lines = [
            f"✅ Mihomo 代理流量配额已解锁，已恢复 {self.config.normal_mode.upper()} 模式",
            f"恢复时间：{local_now.strftime('%Y-%m-%d %H:%M:%S')} ({self.config.timezone})",
            f"下次月配额重置：{next_month_reset.strftime('%Y-%m-%d %H:%M:%S')} ({self.config.timezone})",
            "当前三周期代理用量：",
            *self._format_usage_lines(),
        ]
        return "\n".join(lines)

    def _send_alert(self, text: str) -> bool:
        if self.notifier is None:
            return False
        try:
            return self.notifier.send_text(text)
        except Exception as exc:
            LOG.error("failed to send Feishu alert: %s", exc)
            return False

    def step(self) -> dict[str, Any]:
        """Run one poll/account/enforce iteration and atomically persist state."""
        now_utc = self.now_fn()
        bounds = self._bounds(now_utc)
        self._roll_windows(bounds)

        conns = self.mihomo.get_connections()
        prev_seen: dict[str, int] = self.state.get("seen_connections", {})
        next_seen: dict[str, int] = {}
        active_proxied_ids: list[str] = []
        delta_total = 0

        for conn in conns:
            cid = str(conn.get("id") or "")
            if not cid:
                continue
            if not is_proxied_connection(conn):
                continue
            active_proxied_ids.append(cid)
            raw_total = max(0, int(conn.get("upload") or 0)) + max(0, int(conn.get("download") or 0))
            prev_total = prev_seen.get(cid, 0)
            delta = max(0, raw_total - prev_total)
            next_seen[cid] = raw_total
            if delta > 0:
                mult = connection_multiplier(conn, self.config.node_multipliers)
                billable = int(round(delta * mult))
                delta_total += billable
                for w in ("hourly", "daily", "monthly"):
                    self.state["windows"][w]["bytes"] += billable

        self.state["seen_connections"] = next_seen
        limits = self.config.limits
        exceeded = [w for w in ("hourly", "daily", "monthly") if self.state["windows"][w]["bytes"] >= limits[w]]

        action = "noop"
        closed_count = 0
        alert_sent = False
        current_mode = self.mihomo.get_mode()

        if exceeded:
            unlock_dt = max(bounds[w][1] for w in exceeded)
            unlock_iso = unlock_dt.isoformat()
            was_degraded = bool(self.state["degraded"])
            prev_alert_unlock = self.state.get("last_alert_unlock_at")
            prev_alert_windows = list(self.state.get("last_alert_windows") or [])

            # Always enforce degraded mode if not already set (e.g. Mihomo restarted).
            if current_mode != self.config.degraded_mode:
                self.mihomo.set_mode(self.config.degraded_mode)
                current_mode = self.config.degraded_mode
                action = "degraded"

            for cid in active_proxied_ids:
                try:
                    self.mihomo.close_connection(cid)
                    closed_count += 1
                except Exception as exc:
                    LOG.warning("failed to close proxied connection %s: %s", cid, exc)

            self.state["degraded"] = True
            self.state["exceeded_windows"] = exceeded
            self.state["unlock_at"] = unlock_iso

            need_alert = (
                (not was_degraded)
                or (prev_alert_unlock != unlock_iso)
                or bool(set(exceeded) - set(prev_alert_windows))
            )
            can_attempt_alert = True
            if need_alert and self.state.get("last_alert_attempt_at"):
                try:
                    last_attempt = dt.datetime.fromisoformat(str(self.state["last_alert_attempt_at"]))
                    if (now_utc - last_attempt).total_seconds() < 60:
                        can_attempt_alert = False
                except ValueError:
                    pass
            if need_alert and can_attempt_alert:
                self.state["last_alert_attempt_at"] = now_utc.isoformat()
                msg = self._build_degrade_alert(now_utc, exceeded, unlock_dt, closed_count)
                if self._send_alert(msg):
                    alert_sent = True
                    self.state["last_alert_unlock_at"] = unlock_iso
                    self.state["last_alert_windows"] = exceeded
            if action == "noop":
                action = "enforced_degraded"
        elif self.state["degraded"]:
            # All exceeded windows have rolled over -> restore normal mode.
            if current_mode != self.config.normal_mode:
                self.mihomo.set_mode(self.config.normal_mode)
                current_mode = self.config.normal_mode
            self.state["degraded"] = False
            self.state["exceeded_windows"] = []
            self.state["unlock_at"] = None
            self.state["last_alert_unlock_at"] = None
            self.state["last_alert_windows"] = []
            self.state["last_alert_attempt_at"] = None
            action = "unlocked"
            msg = self._build_recovery_alert(now_utc, bounds)
            alert_sent = self._send_alert(msg)

        self.state["limits"] = dict(limits)
        self.state["timezone"] = self.config.timezone
        self.state["monthly_reset_day"] = self.config.monthly_reset_day
        self.state["monthly_reset_hour"] = self.config.monthly_reset_hour
        self.state["monthly_reset_minute"] = self.config.monthly_reset_minute
        self.state["normal_mode"] = self.config.normal_mode
        self.state["degraded_mode"] = self.config.degraded_mode
        self.state["current_mode"] = current_mode
        self.state["active_proxied_connections"] = max(0, len(active_proxied_ids) - closed_count)
        self.state["poll_ok"] = True
        self.state["last_error"] = ""
        self.state["updated_at"] = now_utc.isoformat()
        save_state_atomic(self.config.state_file, self.state)

        return {
            "action": action,
            "delta_bytes": delta_total,
            "degraded": self.state["degraded"],
            "exceeded_windows": list(self.state["exceeded_windows"]),
            "unlock_at": self.state["unlock_at"],
            "closed_connections": closed_count,
            "alert_sent": alert_sent,
            "windows": self.state["windows"],
        }

    def record_poll_error(self, err_msg: str) -> None:
        """Persist sanitized poll failure status so external status readers see it."""
        now_utc = self.now_fn()
        self.state["limits"] = dict(self.config.limits)
        self.state["timezone"] = self.config.timezone
        self.state["monthly_reset_day"] = self.config.monthly_reset_day
        self.state["monthly_reset_hour"] = self.config.monthly_reset_hour
        self.state["monthly_reset_minute"] = self.config.monthly_reset_minute
        self.state["normal_mode"] = self.config.normal_mode
        self.state["degraded_mode"] = self.config.degraded_mode
        self.state["poll_ok"] = False
        self.state["last_error"] = str(err_msg or "poll failed")[:200]
        self.state["updated_at"] = now_utc.isoformat()
        try:
            save_state_atomic(self.config.state_file, self.state)
        except Exception as exc:
            LOG.error("failed to persist poll error state: %s", exc)


def build_guard_from_env() -> TrafficGuard:
    cfg = GuardConfig.from_env()
    mihomo = MihomoClient(cfg.mihomo_api_url, cfg.mihomo_secret, timeout=cfg.http_timeout_seconds)
    notifier = FeishuNotifier(
        app_id=cfg.feishu_app_id,
        app_secret=cfg.feishu_app_secret,
        fallback_receive_id=cfg.feishu_receive_id,
        fallback_receive_id_type=cfg.feishu_receive_id_type,
        base_url=cfg.feishu_base_url,
        override_receive_id=cfg.feishu_override_receive_id,
        override_receive_id_type=cfg.feishu_override_receive_id_type,
        dynamic_target_loader=make_db_target_loader(cfg.feishu_target_db_cmd),
        timeout=max(5.0, cfg.http_timeout_seconds),
    )
    return TrafficGuard(cfg, mihomo, notifier)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Mihomo API traffic quota guard daemon")
    parser.add_argument("--once", action="store_true", help="Run a single check cycle and exit")
    parser.add_argument("--status", action="store_true", help="Print current quota state JSON (sanitized)")
    parser.add_argument("--test-feishu", action="store_true", help="Send a test Feishu notification and exit")
    args = parser.parse_args(argv)

    logging.basicConfig(
        level=os.environ.get("LOG_LEVEL", "INFO").upper(),
        format="%(asctime)s %(levelname)s %(name)s %(message)s",
    )

    guard = build_guard_from_env()

    if args.status:
        now_utc = dt.datetime.now(dt.timezone.utc)
        bounds = guard._bounds(now_utc)
        guard._roll_windows(bounds)
        out = {
            "degraded": guard.state["degraded"],
            "exceeded_windows": guard.state["exceeded_windows"],
            "unlock_at": guard.state["unlock_at"],
            "timezone": guard.config.timezone,
            "monthly_reset_day": guard.config.monthly_reset_day,
            "limits": {k: format_bytes(v) for k, v in guard.config.limits.items()},
            "windows": {
                k: {
                    **guard.state["windows"][k],
                    "human": format_bytes(guard.state["windows"][k]["bytes"]),
                }
                for k in ("hourly", "daily", "monthly")
            },
            "feishu_configured": bool(guard.notifier and guard.notifier.configured()),
        }
        print(json.dumps(out, ensure_ascii=False, indent=2))
        return 0

    if args.test_feishu:
        now_utc = dt.datetime.now(dt.timezone.utc)
        bounds = guard._bounds(now_utc)
        tz = ZoneInfo(guard.config.timezone)
        text = (
            "ℹ️ Mihomo 流量配额守护已启动（连通性测试）\n"
            f"时间：{now_utc.astimezone(tz).strftime('%Y-%m-%d %H:%M:%S')} ({guard.config.timezone})\n"
            f"配额：每小时 {format_bytes(guard.config.hourly_limit_bytes)} / "
            f"每日 {format_bytes(guard.config.daily_limit_bytes)} / "
            f"每月 {format_bytes(guard.config.monthly_limit_bytes)}（每月{guard.config.monthly_reset_day}日重置）\n"
            f"超额策略：自动降级为 {guard.config.degraded_mode.upper()}，到期自动恢复并推送通知"
        )
        ok = bool(guard.notifier and guard.notifier.send_text(text))
        if not ok:
            LOG.error("Feishu test message failed or notifier not configured")
            return 1
        print("Feishu test message sent")
        return 0

    if args.once:
        res = guard.step()
        print(json.dumps(res, ensure_ascii=False, indent=2))
        return 0

    stop = False

    def _handle_signal(signum, _frame):
        nonlocal stop
        LOG.info("received signal %s, shutting down", signum)
        stop = True

    signal.signal(signal.SIGTERM, _handle_signal)
    signal.signal(signal.SIGINT, _handle_signal)

    LOG.info(
        "starting mihomo traffic guard: limits hourly=%s daily=%s monthly=%s (reset day=%d %02d:%02d %s)",
        format_bytes(guard.config.hourly_limit_bytes),
        format_bytes(guard.config.daily_limit_bytes),
        format_bytes(guard.config.monthly_limit_bytes),
        guard.config.monthly_reset_day,
        guard.config.monthly_reset_hour,
        guard.config.monthly_reset_minute,
        guard.config.timezone,
    )

    while not stop:
        try:
            res = guard.step()
            if res["action"] in ("degraded", "unlocked"):
                LOG.warning(
                    "state transition: action=%s degraded=%s exceeded=%s unlock_at=%s closed=%d alert_sent=%s",
                    res["action"],
                    res["degraded"],
                    res["exceeded_windows"],
                    res["unlock_at"],
                    res["closed_connections"],
                    res["alert_sent"],
                )
        except Exception as exc:
            LOG.error("guard poll cycle failed: %s", exc)
            guard.record_poll_error(str(exc))
        # Interruptible sleep
        deadline = time.monotonic() + guard.config.poll_interval_seconds
        while not stop and time.monotonic() < deadline:
            time.sleep(min(0.25, max(0.0, deadline - time.monotonic())))

    return 0


if __name__ == "__main__":
    sys.exit(main())
