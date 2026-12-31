import json
import os
import tempfile
import threading
import unittest
import urllib.request
from http.server import ThreadingHTTPServer

from server import create_handler


class FakeDBClient:
    def __init__(self, fail: bool = False) -> None:
        self.fail = fail
        self.force_calls = 0

    def is_configured(self) -> bool:
        return True

    def peek_metrics(self):
        # /review must never block on ssh: it reads this cached snapshot only.
        payload = self.get_metrics(force_refresh=False)
        payload["status"] = "ok"
        return payload

    def get_metrics(self, force_refresh: bool = False):
        if force_refresh:
            self.force_calls += 1
        if self.fail:
            return {
                "status": "error",
                "source": "unavailable",
                "stale": True,
                "error": "ssh timeout",
                "last_attempt_cst": "2026-12-08 15:00:00",
                "data": None,
            }
        return {
            "status": "ok",
            "source": "live" if force_refresh else "live_cache",
            "stale": False,
            "error": None,
            "last_attempt_cst": "2026-12-08 15:00:00",
            "data": {
                "db_now": "2026-12-08 15:00:00",
                "fetched_at_cst": "2026-12-08 15:00:00",
                "query_ms": 420,
                "users": {"total_users": 14, "new_24h": 1, "new_72h": 2, "new_7d": 2},
                "recent_users": [{"id": 22, "label": "reader_abc…", "created_at_cst": "2026-12-08 14:55"}],
                "daily_users_14d": [],
                "daily_traffic_14d": [],
                "traffic_sources": [],
                "funnel_7d": [
                    {"step": "public_view", "entry": "landing", "uv": 40, "events": 50},
                    {"step": "cta_click", "entry": "landing", "uv": 5, "events": 6},
                    {"step": "register_success", "entry": "landing", "uv": 2, "events": 2},
                ],
                "funnel_30d": [],
            },
        }


class ServerTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmpdir = tempfile.TemporaryDirectory()
        with open(os.path.join(self.tmpdir.name, "growth-ops-log.md"), "w", encoding="utf-8") as f:
            f.write("> 目标：0 → 100（从 2026-12-05 基线 `total_users = 12` 起算，目标 `112`）。\n")
        self.db_client = FakeDBClient()
        handler = create_handler(self.db_client, self.tmpdir.name)
        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), handler)
        self.port = self.httpd.server_address[1]
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)
        self.thread.start()

    def tearDown(self) -> None:
        self.httpd.shutdown()
        self.httpd.server_close()
        self.tmpdir.cleanup()

    def test_review_page_injects_kpi_and_twelve_day_series(self) -> None:
        with urllib.request.urlopen(f"http://127.0.0.1:{self.port}/review") as resp:
            self.assertEqual(resp.status, 200)
            html = resp.read().decode("utf-8")
        self.assertIn('id="review-insight"', html)
        self.assertNotIn("审批看板", html)
        marker = "window.__REVIEW_BOOTSTRAP__ = "
        payload = html.split(marker, 1)[1].split(";</script>", 1)[0]
        bootstrap = json.loads(payload)
        insight = bootstrap["insight"]
        self.assertEqual(len(insight["dates"]), 12)
        self.assertEqual(insight["window"]["past_days"], 7)
        self.assertEqual(insight["window"]["future_days"], 5)
        self.assertEqual(insight["window"]["today_index"], 6)
        self.assertEqual(len(insight["series"]["published"]), 12)
        self.assertEqual(insight["kpi"]["total_users"], 14)
        self.assertEqual(insight["kpi"]["net_new"], 2)
        self.assertEqual(insight["kpi"]["baseline_users"], 12)
        self.assertEqual(insight["kpi"]["target_users"], 112)
        self.assertEqual(insight["kpi"]["progress_pct"], 2.0)
        # cached metrics, never a live ssh call on page open
        self.assertEqual(self.db_client.force_calls, 0)

    def test_health_and_dashboard_endpoints(self) -> None:
        with urllib.request.urlopen(f"http://127.0.0.1:{self.port}/api/health") as resp:
            self.assertEqual(resp.status, 200)
            health = json.loads(resp.read().decode("utf-8"))
            self.assertEqual(health["status"], "ok")

        with urllib.request.urlopen(f"http://127.0.0.1:{self.port}/api/dashboard") as resp:
            self.assertEqual(resp.status, 200)
            data = json.loads(resp.read().decode("utf-8"))
            self.assertEqual(data["goal"]["total_users"], 14)
            self.assertEqual(data["goal"]["net_new"], 2)
            self.assertEqual(data["db"]["funnel_7d"]["rates"]["visitor_to_cta_pct"], 12.5)
            self.assertEqual(data["db"]["funnel_7d"]["rates"]["cta_to_register_pct"], 40.0)

        req = urllib.request.Request(f"http://127.0.0.1:{self.port}/api/refresh", method="POST")
        with urllib.request.urlopen(req) as resp:
            self.assertEqual(resp.status, 200)
            refreshed = json.loads(resp.read().decode("utf-8"))
            self.assertEqual(refreshed["db"]["source"], "live")
            self.assertEqual(self.db_client.force_calls, 1)

    def test_index_html_served(self) -> None:
        with urllib.request.urlopen(f"http://127.0.0.1:{self.port}/") as resp:
            self.assertEqual(resp.status, 200)
            html = resp.read().decode("utf-8")
            self.assertIn("RSS Pal Growth Console", html)


if __name__ == "__main__":
    unittest.main()
