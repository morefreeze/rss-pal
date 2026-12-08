#!/usr/bin/env python3
"""Validate shipped nginx files and exercise real limits against a local stub.

Requires Docker and OpenSSL. No production services or external APIs are used.
TLS files and the upstream are fixtures; the three shipped configs are unchanged.
"""
import concurrent.futures
import json
import pathlib
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
import uuid

ROOT = pathlib.Path(__file__).resolve().parents[2]


def run(*args):
    return subprocess.check_output(args, text=True, stderr=subprocess.STDOUT).strip()


def main():
    ident = "rsspal-rate-test-" + uuid.uuid4().hex[:8]
    with tempfile.TemporaryDirectory(prefix="rsspal-nginx-") as tmp:
        tmp = pathlib.Path(tmp)
        run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
            "-subj", "/CN=localhost", "-keyout", str(tmp / "localhost+2-key.pem"),
            "-out", str(tmp / "localhost+2.pem"))
        for domain in ("rss.morefreeze.top", "r.morefreeze.top"):
            directory = tmp / "live" / domain
            directory.mkdir(parents=True)
            (directory / "fullchain.pem").write_bytes((tmp / "localhost+2.pem").read_bytes())
            (directory / "privkey.pem").write_bytes((tmp / "localhost+2-key.pem").read_bytes())
        (tmp / "options-ssl-nginx.conf").write_text("")
        run("openssl", "dhparam", "-dsaparam", "-out", str(tmp / "ssl-dhparams.pem"), "2048")
        mounts = ["-v", f"{tmp}:/etc/letsencrypt:ro", "-v", f"{tmp}:/etc/nginx/certs:ro"]
        for config in ("frontend/nginx.conf", "deploy/nginx/rss-pal-tencent.conf",
                       "deploy/nginx/r-morefreeze-bootstrap.conf"):
            result = run("docker", "run", "--rm", *mounts, "-v",
                         f"{ROOT / config}:/etc/nginx/conf.d/default.conf:ro",
                         "nginx:alpine", "nginx", "-t")
            assert "test is successful" in result, result
            print(f"PASS nginx -t: {config}")

        # The container resolves api to itself, where a separate listener stubs
        # the backend. This preserves exact/^~ route selection and real-IP maps.
        (tmp / "upstream.conf").write_text('server { listen 8080; location / { return 200 "ok"; } }')
        run("docker", "network", "create", ident)
        try:
            run("docker", "run", "-d", "--name", ident, "--network", ident,
                "--network-alias", "api", "-p", "127.0.0.1::80", *mounts,
                "-v", f"{ROOT / 'frontend/nginx.conf'}:/etc/nginx/conf.d/default.conf:ro",
                "-v", f"{tmp / 'upstream.conf'}:/etc/nginx/conf.d/upstream.conf:ro", "nginx:alpine")
            address = run("docker", "port", ident, "80/tcp")

            def request(path, ip):
                req = urllib.request.Request("http://" + address + path,
                                             headers={"Host": "rss.morefreeze.top", "X-Real-IP": ip})
                try:
                    with urllib.request.urlopen(req, timeout=10) as response:
                        return response.status, response.read(), response.headers
                except urllib.error.HTTPError as response:
                    return response.code, response.read(), response.headers

            for _ in range(30):
                try:
                    if request("/", "192.0.2.1")[0] == 200:
                        break
                except OSError:
                    time.sleep(.1)
            else:
                raise AssertionError("nginx did not become ready")
            with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool:
                normal = list(pool.map(lambda _: request("/api/articles", "192.0.2.2"), range(40)))
            assert all(status == 200 for status, _, _ in normal), normal
            for index, path in enumerate(("/api/auth/login", "/api/articles/search?q=test",
                                          "/api/feeds/preview", "/api/articles/1/summary",
                                          "/api/explore/articles/1/content", "/api/insights/generate")):
                ip = f"192.0.2.{index+10}"
                with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool:
                    responses = list(pool.map(lambda _: request(path, ip), range(25)))
                limited = [r for r in responses if r[0] == 429]
                assert limited, (path, responses)
                for _, body, headers in limited:
                    assert json.loads(body)["error"] == "too_many_requests"
                    assert headers.get("Retry-After") == "60"
                assert request(path, f"198.51.100.{index+10}")[0] == 200, "IPs share a bucket"
                print("PASS burst limit, JSON 429 and IP isolation:", path)
            print("PASS ordinary API 40-request burst")
        finally:
            subprocess.run(["docker", "rm", "-f", ident], capture_output=True)
            subprocess.run(["docker", "network", "rm", ident], capture_output=True)


if __name__ == "__main__":
    main()
