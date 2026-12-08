import json
import os
import subprocess
import tempfile
import unittest

from db_client import (
    JSON_END_MARKER,
    JSON_START_MARKER,
    ProdDBClient,
    SSHConfig,
    extract_json_payload,
)


class DBClientTest(unittest.TestCase):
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
