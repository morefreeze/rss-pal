#!/usr/bin/env python3
"""Keep Compose wget health checks independent of outbound proxies.

Uses only the standard library; Compose healthcheck tests use JSON flow lists.
"""
import json
import pathlib
import re
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]


class DockerHealthcheckProxyTest(unittest.TestCase):
    def test_all_wget_healthchecks_disable_proxy(self):
        compose = (ROOT / "docker-compose.yml").read_text()
        service = None
        in_healthcheck = False
        checked = set()
        for line in compose.splitlines():
            if not line.strip() or line.lstrip().startswith("#"):
                continue
            match = re.fullmatch(r"  ([\w-]+):", line)
            if match:
                service = match.group(1)
            if len(line) - len(line.lstrip()) <= 4:
                in_healthcheck = line == "    healthcheck:"
            if not in_healthcheck or not line.startswith("      test:"):
                continue
            # Fail explicitly if the representation changes, rather than
            # silently skipping a healthcheck that this test cannot inspect.
            command = json.loads(line.split("test:", 1)[1].strip())
            self.assertIsInstance(command, list, service)
            if not any(re.search(r"\bwget\b", arg) for arg in command):
                continue
            with self.subTest(service=service):
                self.assertEqual(command[:2], ["CMD", "wget"],
                                 "Update this test to inspect the new wget command form")
                self.assertTrue(
                    "--no-proxy" in command[2:]
                    or any(command[i:i + 2] == ["-Y", "off"]
                           for i in range(2, len(command) - 1)),
                    f"{service}: wget healthcheck must explicitly disable proxies",
                )
            checked.add(service)
        self.assertTrue({"api", "worker", "frontend"} <= checked,
                        f"Missing wget healthchecks: {checked}")


if __name__ == "__main__":
    unittest.main()
