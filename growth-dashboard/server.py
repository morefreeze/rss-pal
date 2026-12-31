"""HTTP server for RSS Pal Growth Dashboard (port 9987)."""

from __future__ import annotations

import json
import mimetypes
import os
import posixpath
from datetime import datetime, timedelta, timezone
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any
from urllib.parse import parse_qs, urlparse

from db_client import ProdDBClient
from ops_parser import load_ops_state
from review_insight import build_growth_insight
from publish_queue import (
    ASSETS_DIRNAME,
    create_queue_item,
    delete_queue_item,
    get_queue_item,
    load_queue,
    review_queue_item,
    update_queue_item,
)

CST = timezone(timedelta(hours=8))
STATIC_DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), "static")

FUNNEL_STEPS = [
    ("public_view", "landing", "落地页访问"),
    ("cta_click", "landing", "点击转化 CTA"),
    ("register_success", "landing", "完成注册"),
    ("first_subscribe", "landing", "首次订阅"),
    ("first_read", "landing", "首次阅读"),
    ("d1_return", "direct", "次日回访"),
]


def _build_funnel_summary(rows: list[dict[str, Any]]) -> dict[str, Any]:
    index = {(r.get("step"), r.get("entry")): r for r in rows}
    stages: list[dict[str, Any]] = []
    landing_uv = int(index.get(("public_view", "landing"), {}).get("uv", 0))
    cta_uv = int(index.get(("cta_click", "landing"), {}).get("uv", 0))
    reg_uv = int(index.get(("register_success", "landing"), {}).get("uv", 0))
    share_row = index.get(("public_view", "share"), {"uv": 0, "events": 0})
    direct_read_row = index.get(("first_read", "direct"), {"uv": 0, "events": 0})

    prev_uv: int | None = None
    for step, entry, label in FUNNEL_STEPS:
        row = index.get((step, entry), {})
        uv = int(row.get("uv", 0))
        events = int(row.get("events", 0))
        from_top_pct = round((uv / landing_uv) * 100, 1) if landing_uv > 0 else 0.0
        step_conv_pct = round((uv / prev_uv) * 100, 1) if (prev_uv and prev_uv > 0) else None
        stages.append(
            {
                "step": step,
                "entry": entry,
                "label": label,
                "uv": uv,
                "events": events,
                "from_top_pct": from_top_pct,
                "step_conv_pct": step_conv_pct,
            }
        )
        prev_uv = uv

    return {
        "stages": stages,
        "share_view": {"uv": int(share_row.get("uv", 0)), "events": int(share_row.get("events", 0))},
        "direct_first_read": {"uv": int(direct_read_row.get("uv", 0)), "events": int(direct_read_row.get("events", 0))},
        "rates": {
            "visitor_to_cta_pct": round((cta_uv / landing_uv) * 100, 1) if landing_uv > 0 else 0.0,
            "cta_to_register_pct": round((reg_uv / cta_uv) * 100, 1) if cta_uv > 0 else 0.0,
            "visitor_to_register_pct": round((reg_uv / landing_uv) * 100, 1) if landing_uv > 0 else 0.0,
        },
    }


def assemble_dashboard_payload(
    db_client: ProdDBClient,
    orca_dir: str,
    force_refresh: bool = False,
) -> dict[str, Any]:
    now_cst = datetime.now(CST)
    ops = load_ops_state(orca_dir, now_cst=now_cst)
    publish_queue = load_queue(orca_dir, now_cst=now_cst)
    db_result = db_client.get_metrics(force_refresh=force_refresh)

    db_data = db_result.get("data")
    used_fallback = False
    if db_data is None and ops.get("fallback_db"):
        db_data = ops["fallback_db"]
        used_fallback = True

    goal = ops["goal"]
    total_users = int((db_data or {}).get("users", {}).get("total_users", goal["baseline_users"]))
    net_new = max(0, total_users - goal["baseline_users"])
    progress_pct = round(min(100.0, (net_new / goal["goal_net_new"]) * 100), 1)

    funnel_7d = _build_funnel_summary((db_data or {}).get("funnel_7d", []))
    funnel_30d = _build_funnel_summary((db_data or {}).get("funnel_30d", []))

    goal_block = {
        **goal,
        "total_users": total_users,
        "net_new": net_new,
        "remaining": max(0, goal["target_users"] - total_users),
        "progress_pct": progress_pct,
    }
    db_source = "snapshot" if used_fallback else db_result["source"]
    insight = build_growth_insight(
        now_cst,
        publish_queue,
        goal_block,
        db_data,
        db_source=db_source,
        stale=bool(used_fallback or db_result["stale"]),
        fetched_at_cst=(db_data or {}).get("fetched_at_cst"),
    )

    return {
        "server_time_cst": now_cst.strftime("%Y-%m-%d %H:%M:%S"),
        "server_time_iso": now_cst.isoformat(),
        "goal": goal_block,
        "db": {
            "status": "fallback" if used_fallback else db_result["status"],
            "source": "snapshot_fallback" if used_fallback else db_result["source"],
            "stale": True if used_fallback else db_result["stale"],
            "error": db_result["error"],
            "last_attempt_cst": db_result["last_attempt_cst"],
            "db_now": (db_data or {}).get("db_now"),
            "fetched_at_cst": (db_data or {}).get("fetched_at_cst"),
            "query_ms": (db_data or {}).get("query_ms"),
            "users": (db_data or {}).get("users", {}),
            "recent_users": (db_data or {}).get("recent_users", []),
            "daily_users_14d": (db_data or {}).get("daily_users_14d", []),
            "traffic_sources": (db_data or {}).get("traffic_sources", []),
            "daily_traffic_14d": (db_data or {}).get("daily_traffic_14d", []),
            "funnel_7d": funnel_7d,
            "funnel_30d": funnel_30d,
        },
        "insight": insight,
        "ops": {
            "captured_at": ops["captured_at"],
            "log_updated_label": ops["log_updated_label"],
            "log_mtime_cst": ops["log_mtime_cst"],
            "snapshot_mtime_cst": ops["snapshot_mtime_cst"],
            "channels": ops["channels"],
            "compliance": ops["compliance"],
            "pending_replies_total": ops["pending_replies_total"],
            "cooldowns": ops["cooldowns"],
            "history": ops["history"],
            "actions": ops["actions"],
        },
        "publish_queue": publish_queue,
    }


def create_handler(db_client: ProdDBClient, orca_dir: str, static_dir: str = STATIC_DIR):
    class DashboardHandler(BaseHTTPRequestHandler):
        def log_message(self, format: str, *args: Any) -> None:
            # Keep container stdout concise and structured
            ts = datetime.now(CST).strftime("%H:%M:%S")
            print(f"[{ts}] {self.address_string()} {format % args}", flush=True)

        def _cors_origin(self) -> str | None:
            origin = (self.headers.get("Origin") or "").strip()
            # Note: links opened with target="_blank" from share.orca.dev's sandboxed iframe
            # inherit an opaque sandbox origin ("null") even when navigating to 127.0.0.1:9987.
            if origin in (
                "null",
                "https://share.orca.dev",
                "https://content.orcausercontent.dev",
                "http://127.0.0.1:9987",
                "http://localhost:9987",
            ):
                return origin
            return None

        def _send_cors_headers(self) -> None:
            origin = self._cors_origin()
            if origin:
                self.send_header("Access-Control-Allow-Origin", origin)
                self.send_header("Vary", "Origin")
                self.send_header("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
                self.send_header("Access-Control-Allow-Headers", "Content-Type, X-Review-Revision")
                self.send_header("Access-Control-Allow-Private-Network", "true")

        def _send_json(self, payload: dict[str, Any], status: int = HTTPStatus.OK) -> None:
            body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
            self.send_response(status)
            self._send_cors_headers()
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def _review_insight(self) -> dict[str, Any]:
            """KPI + 12-day release series for the review bootstrap, zero network I/O.

            The approval page renders from the dashboard's last successful
            production fetch (`peek_metrics`) and falls back to the frozen
            snapshot exactly like `assemble_dashboard_payload` does, so
            `/review/<id>` stays instant and its edit/approve flow is untouched.
            A cold cache only means the client asks `/api/dashboard` to refresh
            in the background after the page is already visible.
            """
            now = datetime.now(CST)
            queue = load_queue(orca_dir, now_cst=now)
            ops = load_ops_state(orca_dir, now_cst=now)
            peek = getattr(db_client, "peek_metrics", None)
            metrics = peek() if callable(peek) else None
            data = (metrics or {}).get("data")
            source = (metrics or {}).get("source") or "live_cache"
            stale = bool((metrics or {}).get("stale"))
            if not isinstance(data, dict) and isinstance(ops.get("fallback_db"), dict):
                data, source, stale = ops["fallback_db"], "snapshot", True
            if not isinstance(data, dict):
                data, source, stale = None, "unavailable", True
            return build_growth_insight(
                now,
                queue,
                ops["goal"],
                data,
                db_source=source,
                stale=stale,
                fetched_at_cst=(data or {}).get("fetched_at_cst"),
            )

        def _serve_review_page(self, item_id: str) -> None:
            full_path = os.path.abspath(os.path.join(static_dir, "review.html"))
            if not os.path.isfile(full_path):
                self.send_error(HTTPStatus.NOT_FOUND)
                return
            with open(full_path, "r", encoding="utf-8") as f:
                html_doc = f.read()
            bootstrap: dict[str, Any] = {"item_id": item_id, "item": None, "error": None}
            if item_id:
                try:
                    bootstrap["item"] = get_queue_item(orca_dir, item_id)
                except KeyError as exc:
                    bootstrap["error"] = str(exc)
            bootstrap["insight"] = self._review_insight()
            safe_json = json.dumps(bootstrap, ensure_ascii=False).replace("</", "<\\/")
            inject = f"<script>window.__REVIEW_BOOTSTRAP__ = {safe_json};</script>\n    <script src=\"/review.js\"></script>"
            html_doc = html_doc.replace('<script src="/review.js"></script>', inject, 1)
            data = html_doc.encode("utf-8")
            self.send_response(HTTPStatus.OK)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("Cache-Control", "no-store")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_OPTIONS(self) -> None:
            self.send_response(HTTPStatus.NO_CONTENT)
            self._send_cors_headers()
            self.send_header("Content-Length", "0")
            self.end_headers()

        def do_HEAD(self) -> None:
            parsed = urlparse(self.path)
            if parsed.path in ("/", "/api/health", "/api/queue") or parsed.path.startswith("/review/"):
                self.send_response(HTTPStatus.OK)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            self.send_response(HTTPStatus.NOT_FOUND)
            self.send_header("Content-Length", "0")
            self.end_headers()

        def _serve_static(self, rel_path: str) -> None:
            clean = posixpath.normpath(rel_path).lstrip("/")
            if clean in ("", "."):
                clean = "index.html"
            if clean.startswith(".."):
                self.send_error(HTTPStatus.FORBIDDEN)
                return
            full_path = os.path.abspath(os.path.join(static_dir, clean))
            root_abs = os.path.abspath(static_dir)
            if not full_path.startswith(root_abs + os.sep) and full_path != root_abs:
                self.send_error(HTTPStatus.FORBIDDEN)
                return
            if not os.path.isfile(full_path):
                self.send_error(HTTPStatus.NOT_FOUND)
                return
            ctype, _ = mimetypes.guess_type(full_path)
            with open(full_path, "rb") as f:
                data = f.read()
            self.send_response(HTTPStatus.OK)
            self.send_header("Content-Type", f"{ctype or 'application/octet-stream'}; charset=utf-8" if (ctype or "").startswith("text/") or ctype == "application/javascript" else (ctype or "application/octet-stream"))
            self.send_header("Cache-Control", "no-cache")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def _read_json_body(self) -> dict[str, Any]:
            raw_len = self.headers.get("Content-Length")
            try:
                length = int(raw_len) if raw_len else 0
            except ValueError:
                raise ValueError("无效的 Content-Length")
            if length < 0 or length > 2 * 1024 * 1024:
                raise ValueError("请求体大小超出限制")
            if length == 0:
                return {}
            raw = self.rfile.read(length)
            try:
                parsed_body = json.loads(raw.decode("utf-8"))
            except (UnicodeDecodeError, json.JSONDecodeError) as exc:
                raise ValueError(f"JSON 解析失败: {exc}")
            if not isinstance(parsed_body, dict):
                raise ValueError("请求体必须为 JSON 对象")
            return parsed_body

        def _serve_queue_asset(self, rel_path: str) -> None:
            clean = posixpath.normpath(rel_path).lstrip("/")
            if not clean or clean in (".", "..") or clean.startswith("../") or "/../" in f"/{clean}/":
                self.send_error(HTTPStatus.FORBIDDEN)
                return
            assets_root = os.path.abspath(os.path.join(orca_dir, ASSETS_DIRNAME))
            full_path = os.path.abspath(os.path.join(assets_root, clean))
            if not full_path.startswith(assets_root + os.sep):
                self.send_error(HTTPStatus.FORBIDDEN)
                return
            ext = os.path.splitext(full_path)[1].lower()
            if ext not in (".png", ".jpg", ".jpeg", ".webp", ".gif"):
                self.send_error(HTTPStatus.FORBIDDEN)
                return
            if not os.path.isfile(full_path):
                self.send_error(HTTPStatus.NOT_FOUND)
                return
            ctype, _ = mimetypes.guess_type(full_path)
            with open(full_path, "rb") as f:
                data = f.read()
            self.send_response(HTTPStatus.OK)
            self.send_header("Content-Type", ctype or "application/octet-stream")
            self.send_header("Cache-Control", "no-cache")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def do_GET(self) -> None:
            parsed = urlparse(self.path)
            if parsed.path == "/favicon.ico":
                self.send_response(HTTPStatus.NO_CONTENT)
                self.send_header("Content-Length", "0")
                self.end_headers()
                return
            if parsed.path == "/api/health":
                self._send_json(
                    {
                        "status": "ok",
                        "service": "rss-pal-growth-dashboard",
                        "time_cst": datetime.now(CST).strftime("%Y-%m-%d %H:%M:%S"),
                        "db_configured": db_client.is_configured(),
                        "orca_dir_exists": os.path.isdir(orca_dir),
                    }
                )
                return
            if parsed.path == "/api/dashboard":
                qs = parse_qs(parsed.query)
                force = qs.get("refresh", ["0"])[0] in ("1", "true", "yes")
                payload = assemble_dashboard_payload(db_client, orca_dir, force_refresh=force)
                self._send_json(payload)
                return
            if parsed.path == "/api/queue":
                self._send_json(load_queue(orca_dir))
                return
            if parsed.path.startswith("/api/queue/"):
                item_id = parsed.path[len("/api/queue/"):].strip("/")
                if item_id and "/" not in item_id:
                    try:
                        item = get_queue_item(orca_dir, item_id)
                        self._send_json(
                            {
                                "ok": True,
                                "item": item,
                                "server_time_cst": datetime.now(CST).strftime("%Y-%m-%d %H:%M:%S"),
                            }
                        )
                    except KeyError as exc:
                        self._send_json({"ok": False, "error": str(exc)}, status=HTTPStatus.NOT_FOUND)
                    return
            if parsed.path.startswith("/api/queue-assets/"):
                self._serve_queue_asset(parsed.path[len("/api/queue-assets/"):])
                return
            if parsed.path == "/review" or parsed.path.startswith("/review/"):
                item_id = parsed.path[len("/review/"):].strip("/") if parsed.path.startswith("/review/") else ""
                self._serve_review_page(item_id)
                return
            self._serve_static(parsed.path)

        def do_POST(self) -> None:
            parsed = urlparse(self.path)
            if parsed.path == "/api/refresh":
                payload = assemble_dashboard_payload(db_client, orca_dir, force_refresh=True)
                self._send_json(payload)
                return
            if parsed.path == "/api/queue":
                try:
                    body = self._read_json_body()
                    item = create_queue_item(orca_dir, body)
                    self._send_json({"ok": True, "item": item, "queue": load_queue(orca_dir)}, status=HTTPStatus.CREATED)
                except ValueError as exc:
                    self._send_json({"ok": False, "error": str(exc)}, status=HTTPStatus.BAD_REQUEST)
                except OSError as exc:
                    self._send_json({"ok": False, "error": f"写入队列失败: {exc}"}, status=HTTPStatus.INTERNAL_SERVER_ERROR)
                return
            if parsed.path.startswith("/api/queue/") and parsed.path.endswith("/review"):
                item_id = parsed.path[len("/api/queue/"):-len("/review")].strip("/")
                try:
                    body = self._read_json_body()
                    item = review_queue_item(
                        orca_dir,
                        item_id,
                        decision=str(body.get("decision") or ""),
                        note=str(body.get("note") or ""),
                        expected_revision=body.get("expected_revision"),
                    )
                    self._send_json({"ok": True, "item": item, "queue": load_queue(orca_dir)})
                except KeyError as exc:
                    self._send_json({"ok": False, "error": str(exc)}, status=HTTPStatus.NOT_FOUND)
                except ValueError as exc:
                    self._send_json({"ok": False, "error": str(exc)}, status=HTTPStatus.BAD_REQUEST)
                except OSError as exc:
                    self._send_json({"ok": False, "error": f"写入队列失败: {exc}"}, status=HTTPStatus.INTERNAL_SERVER_ERROR)
                return
            self.send_error(HTTPStatus.NOT_FOUND)

        def do_PATCH(self) -> None:
            parsed = urlparse(self.path)
            if parsed.path.startswith("/api/queue/"):
                item_id = parsed.path[len("/api/queue/"):].strip("/")
                if not item_id or "/" in item_id:
                    self.send_error(HTTPStatus.NOT_FOUND)
                    return
                try:
                    body = self._read_json_body()
                    item = update_queue_item(orca_dir, item_id, body)
                    self._send_json({"ok": True, "item": item, "queue": load_queue(orca_dir)})
                except KeyError as exc:
                    self._send_json({"ok": False, "error": str(exc)}, status=HTTPStatus.NOT_FOUND)
                except ValueError as exc:
                    self._send_json({"ok": False, "error": str(exc)}, status=HTTPStatus.BAD_REQUEST)
                except OSError as exc:
                    self._send_json({"ok": False, "error": f"写入队列失败: {exc}"}, status=HTTPStatus.INTERNAL_SERVER_ERROR)
                return
            self.send_error(HTTPStatus.NOT_FOUND)

        def do_DELETE(self) -> None:
            parsed = urlparse(self.path)
            if parsed.path.startswith("/api/queue/"):
                item_id = parsed.path[len("/api/queue/"):].strip("/")
                if not item_id or "/" in item_id:
                    self.send_error(HTTPStatus.NOT_FOUND)
                    return
                try:
                    removed = delete_queue_item(orca_dir, item_id, expected_revision=self.headers.get("X-Review-Revision"))
                    self._send_json({"ok": True, "deleted": removed, "queue": load_queue(orca_dir)})
                except KeyError as exc:
                    self._send_json({"ok": False, "error": str(exc)}, status=HTTPStatus.NOT_FOUND)
                except ValueError as exc:
                    self._send_json({"ok": False, "error": str(exc)}, status=HTTPStatus.BAD_REQUEST)
                except OSError as exc:
                    self._send_json({"ok": False, "error": f"写入队列失败: {exc}"}, status=HTTPStatus.INTERNAL_SERVER_ERROR)
                return
            self.send_error(HTTPStatus.NOT_FOUND)

    return DashboardHandler


def main() -> None:
    port = int(os.environ.get("DASHBOARD_PORT", "9987"))
    host = os.environ.get("DASHBOARD_HOST", "0.0.0.0")
    orca_dir = os.environ.get("ORCA_WORKFLOW_DIR", "/data/orca")
    db_client = ProdDBClient()
    handler_cls = create_handler(db_client, orca_dir)
    server = ThreadingHTTPServer((host, port), handler_cls)
    print(f"RSS Pal Growth Dashboard listening on http://{host}:{port} (orca_dir={orca_dir})", flush=True)
    if os.getenv("FEISHU_REVIEW_ENABLED") == "1":
        from review_notify import start
        start(orca_dir)
    server.serve_forever()


if __name__ == "__main__":
    main()
