import json
import os
import subprocess
import tempfile
import unittest

from db_client import (
    DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS,
    JSON_END_MARKER,
    JSON_START_MARKER,
    PULSE_BURST_MIN_VISITORS,
    PULSE_BURST_WINDOW_SECONDS,
    PULSE_MAX_FOOTPRINT_SECONDS,
    PULSE_MAX_PAGE_VIEWS,
    PULSE_PAIR_WINDOW_SECONDS,
    ProdDBClient,
    SSHConfig,
    build_read_only_funnel_sql,
    extract_json_payload,
    parse_excluded_visitor_ids,
)


class DBClientTest(unittest.TestCase):
    def test_excluded_admin_visitor_ids_filtered_in_sql(self) -> None:
        sql = build_read_only_funnel_sql(DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS)
        for vid in DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS:
            self.assertIn(f"'{vid}'::uuid", sql)
        self.assertIn("spv.visitor_id NOT IN (SELECT visitor_id FROM excluded_traffic_visitors)", sql)
        self.assertIn("fe.visitor_id NOT IN (SELECT visitor_id FROM excluded_traffic_visitors)", sql)
        self.assertIn("AND visitor_id NOT IN (SELECT visitor_id FROM excluded_traffic_visitors)", sql)

        # Malformed entries are ignored safely
        parsed = parse_excluded_visitor_ids(
            "14B645C4-9097-4690-B547-639DC8E9218A, not-a-uuid; DROP TABLE users;, 546301eb-81ad-4c3f-8e9a-827facd0de30"
        )
        self.assertEqual(parsed, DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS)
        self.assertEqual(parse_excluded_visitor_ids(""), ())

        empty_sql = build_read_only_funnel_sql(())
        self.assertNotIn("admins(visitor_id)", empty_sql)
        self.assertNotIn("not-a-uuid", empty_sql)
        self.assertNotIn("DROP TABLE", empty_sql)

    def test_pulse_filter_is_read_only_and_conservative(self) -> None:
        sql = build_read_only_funnel_sql(DEFAULT_EXCLUDED_ADMIN_VISITOR_IDS)

        # Only read-only statements may ever reach production.
        self.assertTrue(sql.startswith("SET default_transaction_read_only = on;"))
        for forbidden in ("DELETE", "UPDATE", "INSERT", "TRUNCATE", "DROP", "ALTER"):
            self.assertNotIn(forbidden, sql.upper())

        # Machine-pulse heuristic: brand-new, direct-only, ultra short, never engaged.
        self.assertIn("pulse_candidates AS (", sql)
        self.assertIn("burst_pulse AS (", sql)
        self.assertIn("paired_pulse AS (", sql)
        self.assertIn("excluded_traffic_visitors AS (", sql)
        self.assertIn(f"AND page_views BETWEEN 1 AND {PULSE_MAX_PAGE_VIEWS}", sql)
        self.assertIn("AND direct_only", sql)
        self.assertIn("AND NOT saw_engaged_step", sql)
        self.assertIn(f"AND footprint_seconds <= {PULSE_MAX_FOOTPRINT_SECONDS}", sql)
        self.assertIn(f"INTERVAL '{PULSE_BURST_WINDOW_SECONDS} seconds'", sql)
        self.assertIn(f") >= {PULSE_BURST_MIN_VISITORS}", sql)
        self.assertIn(f"<= {PULSE_PAIR_WINDOW_SECONDS})", sql)
        # The paired rule must never touch visitors who saw a real landing/share page.
        self.assertIn("WHERE NOT c.saw_public_page", sql)
        # Detected pulses are unioned with the admin fingerprints before filtering.
        self.assertLess(sql.index("pulse_visitors AS ("), sql.index("excluded_traffic_visitors AS ("))
        self.assertLess(sql.index("excluded_traffic_visitors AS ("), sql.index("user_stats AS ("))

    def test_extract_json_payload_ignores_motd_banner(self) -> None:
        raw = (
            "████████ QR BANNER ████████\n"
            "Please scan QR code\n"
            f"{JSON_START_MARKER}{json.dumps({'users': {'total_users': 13}})}{JSON_END_MARKER}\n"
        )
        parsed = extract_json_payload(raw)
        self.assertEqual(parsed["users"]["total_users"], 13)

    def test_extract_json_payload_raises_when_missing_marker(self) -> None:
        with self.assertRaises(ValueError):
            extract_json_payload("plain text without markers")

    def test_cache_hit_and_stale_fallback_on_ssh_error(self) -> None:
        with tempfile.NamedTemporaryFile("wb", delete=False) as key_file:
            key_file.write(b"fake-key")
            key_path = key_file.name

        try:
            calls = {"n": 0}

            def fake_runner(cmd, **kwargs):
                calls["n"] += 1
                if calls["n"] == 1:
                    payload = json.dumps({"users": {"total_users": 15}, "db_now": "2026-12-08 15:00:00"})
                    return subprocess.CompletedProcess(
                        cmd,
                        0,
                        stdout=f"MOTD\n{JSON_START_MARKER}{payload}{JSON_END_MARKER}\n",
                        stderr="",
                    )
                return subprocess.CompletedProcess(cmd, 255, stdout="", stderr="Connection timed out")

            cfg = SSHConfig(host="127.0.0.1", key_path=key_path, known_hosts_path="")
            client = ProdDBClient(config=cfg, cache_ttl_seconds=60, runner=fake_runner)

            first = client.get_metrics(force_refresh=False)
            self.assertEqual(first["status"], "ok")
            self.assertEqual(first["source"], "live")
            self.assertEqual(first["data"]["users"]["total_users"], 15)

            second = client.get_metrics(force_refresh=False)
            self.assertEqual(second["source"], "live_cache")
            self.assertEqual(calls["n"], 1)

            third = client.get_metrics(force_refresh=True)
            self.assertEqual(third["status"], "degraded")
            self.assertEqual(third["source"], "live_stale_cache")
            self.assertTrue(third["stale"])
            self.assertEqual(third["data"]["users"]["total_users"], 15)
            self.assertEqual(calls["n"], 2)
        finally:
            os.unlink(key_path)


if __name__ == "__main__":
    unittest.main()
