#!/usr/bin/env python3
"""Unit tests for scripts/mihomo_traffic_guard.py."""

from __future__ import annotations

import datetime as dt
import http.server
import json
import os
import sys
import tempfile
import threading
import unittest
from pathlib import Path
from zoneinfo import ZoneInfo

SCRIPTS_DIR = Path(__file__).resolve().parents[1]
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

import mihomo_traffic_guard as guard_mod  # noqa: E402


class FakeMihomoClient:
    def __init__(self, mode: str = "rule"):
        self.mode = mode
        self.connections: list[dict] = []
        self.mode_changes: list[str] = []
        self.closed_ids: list[str] = []

    def get_connections(self) -> list[dict]:
        return list(self.connections)

    def get_mode(self) -> str:
        return self.mode

    def set_mode(self, mode: str) -> None:
        self.mode = mode
        self.mode_changes.append(mode)

    def close_connection(self, conn_id: str) -> None:
        self.closed_ids.append(conn_id)


class FakeNotifier:
    def __init__(self, should_fail: bool = False):
        self.messages: list[str] = []
        self.should_fail = should_fail

    def send_text(self, text: str) -> bool:
        if self.should_fail:
            raise RuntimeError("simulated feishu outage")
        self.messages.append(text)
        return True


class WindowBoundsTests(unittest.TestCase):
    def test_monthly_reset_on_25th_before_and_after_boundary(self):
        cst = ZoneInfo("Asia/Shanghai")

        # Dec 10 14:36 CST -> cycle started Nov 25 00:00, resets Dec 25 00:00 CST
        t_before = dt.datetime(2026, 12, 10, 14, 36, 0, tzinfo=cst).astimezone(dt.timezone.utc)
        bounds = guard_mod.compute_window_bounds(t_before, "Asia/Shanghai", monthly_reset_day=25)
        self.assertEqual(bounds["hourly"][0], "2026-12-10T14")
        self.assertEqual(bounds["hourly"][1], dt.datetime(2026, 12, 10, 15, 0, 0, tzinfo=cst))
        self.assertEqual(bounds["daily"][0], "2026-12-10")
        self.assertEqual(bounds["daily"][1], dt.datetime(2026, 12, 11, 0, 0, 0, tzinfo=cst))
        self.assertEqual(bounds["monthly"][0], "2026-11-25T00:00")
        self.assertEqual(bounds["monthly"][1], dt.datetime(2026, 12, 25, 0, 0, 0, tzinfo=cst))

        # Dec 25 00:00:00 CST -> new cycle started Dec 25 00:00, resets Jan 25 00:00 CST
        t_on = dt.datetime(2026, 12, 25, 0, 0, 0, tzinfo=cst).astimezone(dt.timezone.utc)
        bounds_on = guard_mod.compute_window_bounds(t_on, "Asia/Shanghai", monthly_reset_day=25)
        self.assertEqual(bounds_on["monthly"][0], "2026-12-25T00:00")
        self.assertEqual(bounds_on["monthly"][1], dt.datetime(2027, 1, 25, 0, 0, 0, tzinfo=cst))

    def test_monthly_reset_day_clamps_for_short_february(self):
        cst = ZoneInfo("Asia/Shanghai")
        t_feb = dt.datetime(2026, 2, 10, 8, 0, 0, tzinfo=cst).astimezone(dt.timezone.utc)
        bounds = guard_mod.compute_window_bounds(t_feb, "Asia/Shanghai", monthly_reset_day=31)
        self.assertEqual(bounds["monthly"][0], "2026-01-31T00:00")
        self.assertEqual(bounds["monthly"][1], dt.datetime(2026, 2, 28, 0, 0, 0, tzinfo=cst))


class TrafficGuardStateMachineTests(unittest.TestCase):
    def setUp(self):
        self.tmpdir = tempfile.TemporaryDirectory()
        self.state_file = str(Path(self.tmpdir.name) / "state.json")
        self.cst = ZoneInfo("Asia/Shanghai")
        self.now = dt.datetime(2026, 12, 10, 14, 20, 0, tzinfo=self.cst).astimezone(dt.timezone.utc)

    def tearDown(self):
        self.tmpdir.cleanup()

    def _make_guard(self, hourly=500, daily=1000, monthly=20000, mihomo=None, notifier=None):
        cfg = guard_mod.GuardConfig(
            state_file=self.state_file,
            timezone="Asia/Shanghai",
            hourly_limit_bytes=hourly,
            daily_limit_bytes=daily,
            monthly_limit_bytes=monthly,
            monthly_reset_day=25,
        )
        return guard_mod.TrafficGuard(
            cfg,
            mihomo or FakeMihomoClient(),
            notifier if notifier is not None else FakeNotifier(),
            now_fn=lambda: self.now,
        )

    def test_direct_and_reject_connections_are_excluded(self):
        mihomo = FakeMihomoClient()
        notifier = FakeNotifier()
        guard = self._make_guard(hourly=500, daily=1000, monthly=2000, mihomo=mihomo, notifier=notifier)

        mihomo.connections = [
            {"id": "c-direct", "upload": 1000, "download": 9000, "chains": ["DIRECT"]},
            {"id": "c-reject", "upload": 0, "download": 5000, "chains": ["REJECT"]},
            {"id": "c-proxy", "upload": 50, "download": 150, "chains": ["香港01", "星链机场"]},
        ]
        res = guard.step()
        self.assertEqual(res["delta_bytes"], 200)
        self.assertFalse(res["degraded"])
        self.assertEqual(mihomo.mode, "rule")
        self.assertEqual(mihomo.closed_ids, [])
        self.assertEqual(notifier.messages, [])

    def test_hourly_breach_degrades_closes_proxied_and_auto_unlocks_next_hour(self):
        mihomo = FakeMihomoClient()
        notifier = FakeNotifier()
        guard = self._make_guard(hourly=500, daily=1000, monthly=20000, mihomo=mihomo, notifier=notifier)

        mihomo.connections = [
            {"id": "c-direct", "upload": 10, "download": 20, "chains": ["DIRECT"]},
            {"id": "c-proxy-1", "upload": 200, "download": 400, "chains": ["日本01", "星链机场"]},
        ]
        res1 = guard.step()
        self.assertTrue(res1["degraded"])
        self.assertEqual(res1["exceeded_windows"], ["hourly"])
        self.assertEqual(mihomo.mode, "direct")
        self.assertEqual(mihomo.closed_ids, ["c-proxy-1"])
        self.assertEqual(len(notifier.messages), 1)
        self.assertIn("2026-12-10 15:00:00", notifier.messages[0])
        self.assertIn("每小时", notifier.messages[0])

        # Same connection still briefly visible on next poll must NOT double-count or duplicate alert.
        res2 = guard.step()
        self.assertEqual(res2["delta_bytes"], 0)
        self.assertTrue(res2["degraded"])
        self.assertEqual(len(notifier.messages), 1)

        # Simulate Mihomo restart resetting mode back to 'rule' while still locked -> guard re-enforces 'direct'.
        mihomo.mode = "rule"
        mihomo.connections = []
        guard_restarted = self._make_guard(hourly=500, daily=1000, monthly=20000, mihomo=mihomo, notifier=notifier)
        res3 = guard_restarted.step()
        self.assertTrue(res3["degraded"])
        self.assertEqual(mihomo.mode, "direct")
        self.assertEqual(len(notifier.messages), 1)

        # Advance to 15:00:01 CST -> hourly rolls over -> auto-unlocks back to rule + recovery alert.
        self.now = dt.datetime(2026, 12, 10, 15, 0, 1, tzinfo=self.cst).astimezone(dt.timezone.utc)
        res4 = guard_restarted.step()
        self.assertFalse(res4["degraded"])
        self.assertEqual(res4["action"], "unlocked")
        self.assertEqual(mihomo.mode, "rule")
        self.assertEqual(len(notifier.messages), 2)
        self.assertIn("已解锁", notifier.messages[1])
        self.assertIn("2026-12-25 00:00:00", notifier.messages[1])

    def test_multi_window_breach_uses_latest_unlock_time(self):
        mihomo = FakeMihomoClient()
        notifier = FakeNotifier()
        guard = self._make_guard(hourly=500, daily=1000, monthly=2000, mihomo=mihomo, notifier=notifier)

        mihomo.connections = [
            {"id": "c-huge", "upload": 0, "download": 2500, "chains": ["新加坡01", "星链机场"]},
        ]
        res = guard.step()
        self.assertEqual(res["exceeded_windows"], ["hourly", "daily", "monthly"])
        # Unlock must be Dec 25 00:00 CST (latest of hourly/daily/monthly).
        expected_unlock = dt.datetime(2026, 12, 25, 0, 0, 0, tzinfo=self.cst).isoformat()
        self.assertEqual(res["unlock_at"], expected_unlock)
        self.assertIn("2026-12-25 00:00:00", notifier.messages[0])

        # Next day (Dec 11) hourly & daily reset, but monthly is STILL exceeded -> stays degraded!
        mihomo.connections = []
        self.now = dt.datetime(2026, 12, 11, 0, 5, 0, tzinfo=self.cst).astimezone(dt.timezone.utc)
        res_next_day = guard.step()
        self.assertTrue(res_next_day["degraded"])
        self.assertEqual(res_next_day["exceeded_windows"], ["monthly"])
        self.assertEqual(mihomo.mode, "direct")

        # On Dec 25 00:00:00 CST -> monthly resets -> unlocks!
        self.now = dt.datetime(2026, 12, 25, 0, 0, 0, tzinfo=self.cst).astimezone(dt.timezone.utc)
        res_reset = guard.step()
        self.assertFalse(res_reset["degraded"])
        self.assertEqual(mihomo.mode, "rule")
        self.assertEqual(len(notifier.messages), 2)

    def test_failed_alert_retries_after_cooldown(self):
        mihomo = FakeMihomoClient()
        notifier = FakeNotifier(should_fail=True)
        guard = self._make_guard(hourly=100, daily=1000, monthly=2000, mihomo=mihomo, notifier=notifier)
        mihomo.connections = [{"id": "c1", "upload": 0, "download": 200, "chains": ["节点A", "星链机场"]}]

        res1 = guard.step()
        self.assertTrue(res1["degraded"])
        self.assertFalse(res1["alert_sent"])

        # Within 60s cooldown: no retry spam even after Feishu recovers.
        notifier.should_fail = False
        self.now = self.now + dt.timedelta(seconds=30)
        res2 = guard.step()
        self.assertFalse(res2["alert_sent"])

        # After 60s cooldown: alert succeeds!
        self.now = self.now + dt.timedelta(seconds=35)
        res3 = guard.step()
        self.assertTrue(res3["alert_sent"])
        self.assertEqual(len(notifier.messages), 1)

    def test_state_persists_readable_telemetry_and_poll_errors(self):
        mihomo = FakeMihomoClient(mode="rule")
        guard = self._make_guard(hourly=500, daily=1000, monthly=2000, mihomo=mihomo)
        mihomo.connections = [{"id": "c1", "upload": 10, "download": 40, "chains": ["日本01", "星链机场"]}]
        guard.step()

        mode = os.stat(self.state_file).st_mode & 0o777
        self.assertEqual(mode, 0o644)
        saved = json.loads(Path(self.state_file).read_text(encoding="utf-8"))
        self.assertEqual(saved["current_mode"], "rule")
        self.assertEqual(saved["active_proxied_connections"], 1)
        self.assertTrue(saved["poll_ok"])
        self.assertEqual(saved["limits"]["monthly"], 2000)

        guard.record_poll_error("Mihomo API GET /connections request failed")
        saved_err = json.loads(Path(self.state_file).read_text(encoding="utf-8"))
        self.assertFalse(saved_err["poll_ok"])
        self.assertIn("GET /connections", saved_err["last_error"])


class FeishuNotifierHTTPTests(unittest.TestCase):
    def test_feishu_token_and_message_delivery_with_dynamic_target(self):
        captured: list[tuple[str, dict, dict]] = []

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers.get("Content-Length", "0"))
                body = json.loads(self.rfile.read(length).decode("utf-8"))
                captured.append((self.path, dict(self.headers), body))
                if self.path == "/open-apis/auth/v3/tenant_access_token/internal":
                    resp = {"code": 0, "tenant_access_token": "tok_test_123", "expire": 7200}
                elif self.path.startswith("/open-apis/im/v1/messages?receive_id_type=chat_id"):
                    resp = {"code": 0, "data": {"message_id": "om_1"}}
                else:
                    self.send_response(404)
                    self.end_headers()
                    return
                raw = json.dumps(resp).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def log_message(self, format, *args):
                pass

        server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        port = server.server_address[1]
        t = threading.Thread(target=server.serve_forever, daemon=True)
        t.start()
        try:
            notifier = guard_mod.FeishuNotifier(
                app_id="cli_test",
                app_secret="sec_test",
                fallback_receive_id="ou_fallback",
                fallback_receive_id_type="open_id",
                base_url=f"http://127.0.0.1:{port}",
                dynamic_target_loader=lambda: ("chat_id", "oc_dynamic_group"),
            )
            ok = notifier.send_text("测试报警：解锁时间 2026-12-10 15:00:00")
            self.assertTrue(ok)
            self.assertEqual(len(captured), 2)
            self.assertEqual(captured[0][0], "/open-apis/auth/v3/tenant_access_token/internal")
            self.assertEqual(captured[1][0], "/open-apis/im/v1/messages?receive_id_type=chat_id")
            self.assertEqual(captured[1][2]["receive_id"], "oc_dynamic_group")
            self.assertIn("解锁时间", json.loads(captured[1][2]["content"])["text"])
        finally:
            server.shutdown()
            server.server_close()

    def test_parse_byte_size_variants(self):
        self.assertEqual(guard_mod.parse_byte_size("500M", 1), 500 * 1024 * 1024)
        self.assertEqual(guard_mod.parse_byte_size("1G", 1), 1024 * 1024 * 1024)
        self.assertEqual(guard_mod.parse_byte_size("20GiB", 1), 20 * 1024 * 1024 * 1024)
        self.assertEqual(guard_mod.parse_byte_size("12345", 1), 12345)


if __name__ == "__main__":
    unittest.main()
