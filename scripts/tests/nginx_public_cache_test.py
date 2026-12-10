#!/usr/bin/env python3
"""Exercise the shipped cache rules at both nginx hops with synthetic upstreams.

Requires Docker/OpenSSL. No production data or services are accessed.
"""
import concurrent.futures
import http.client
import pathlib
import ssl
import tempfile
import time
import uuid
import subprocess

from nginx_rate_limits_test import ROOT, run


def main():
    with tempfile.TemporaryDirectory(prefix="rsspal-cache-") as directory:
        tmp = pathlib.Path(directory)
        run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
            "-subj", "/CN=localhost", "-keyout", str(tmp / "localhost+2-key.pem"),
            "-out", str(tmp / "localhost+2.pem"))
        for domain in ("rss.morefreeze.top", "r.morefreeze.top"):
            cert = tmp / "live" / domain
            cert.mkdir(parents=True)
            (cert / "fullchain.pem").write_bytes((tmp / "localhost+2.pem").read_bytes())
            (cert / "privkey.pem").write_bytes((tmp / "localhost+2-key.pem").read_bytes())
        (tmp / "options-ssl-nginx.conf").write_text("")
        run("openssl", "dhparam", "-dsaparam", "-out", str(tmp / "ssl-dhparams.pem"), "2048")
        (tmp / "upstream.conf").write_text('''
map $arg_mode $fixture_cache_control {
    default "";
    nostore "no-store";
    private "private";
}
map $http_x_fixture_cookie $fixture_cookie {
    default "";
    yes "session=fixture";
}
server {
    listen 8080;
    listen 8082;
    default_type text/plain;
    add_header Cache-Control $fixture_cache_control always;
    add_header Set-Cookie $fixture_cookie always;
    location = /api/s/missing { return 404 "$request_id"; }
    location = /api/s/stale {
        if (-f /tmp/force-cache-error) { return 503; }
        add_header X-Accel-Expires 1;
        return 200 "$request_id";
    }
    location / { return 200 "$request_id|$http_authorization|$http_cookie|$request_method"; }
}
''')
        for config, tls in (("frontend/nginx.conf", False), ("deploy/nginx/rss-pal-tencent.conf", True)):
            ident = "rsspal-cache-test-" + uuid.uuid4().hex[:8]
            port = "443" if tls else "80"
            run("docker", "network", "create", ident)
            try:
                run("docker", "run", "-d", "--name", ident, "--network", ident, "--network-alias", "api",
                    "-p", f"127.0.0.1::{port}",
                    "-v", f"{tmp}:/etc/letsencrypt:ro", "-v", f"{tmp}:/etc/nginx/certs:ro",
                    "-v", f"{ROOT / config}:/etc/nginx/conf.d/default.conf:ro",
                    "-v", f"{tmp / 'upstream.conf'}:/etc/nginx/conf.d/upstream.conf:ro", "nginx:alpine")
                address = run("docker", "port", ident, port + "/tcp")

                def request(path, method="GET", headers=None, host="rss.morefreeze.top"):
                    conn = http.client.HTTPConnection(address, timeout=10)
                    try:
                        if tls:
                            # The shipped edge rejects unknown SNI; connect to
                            # the local fixture while retaining the real hostname.
                            conn.connect()
                            conn.sock = ssl._create_unverified_context().wrap_socket(conn.sock, server_hostname=host)
                        conn.request(method, path, headers={"Host": host, "X-Real-IP": "192.0.2.55", **(headers or {})})
                        response = conn.getresponse()
                        return response.status, response.read(), dict(response.getheaders())
                    finally:
                        conn.close()

                for _ in range(50):
                    try:
                        if request("/api/health")[0] == 200:
                            break
                    except OSError:
                        time.sleep(.1)
                else:
                    raise AssertionError("nginx did not become ready")

                for path in ("/packs", "/packs/engineering", "/api/s/public", "/api/share/public"):
                    first, hit = request(path), request(path)
                    assert first[0] == hit[0] == 200 and first[1] == hit[1], (config, path, first, hit)
                    # A cached public response must not answer a private request.
                    for headers in ({"Authorization": "Bearer secret"}, {"Authorization": "0"},
                                    {"Cookie": "session=private"}, {"Cookie": "0"}):
                        a, b = request(path, headers=headers), request(path, headers=headers)
                        assert a[1] != first[1] and a[1] != b[1], (config, path, headers, a, b)
                    for method in ("POST", "PUT", "PATCH", "DELETE", "OPTIONS"):
                        a, b = request(path, method), request(path, method)
                        assert a[1] != first[1] and a[1] != b[1], (path, method, a, b)
                    assert request(path)[1] == first[1], "private/write response poisoned public cache"
                    assert request(path, "HEAD")[0:2] == (200, b"")
                    # Private MISS must also not populate a fresh cache key.
                    fresh = path + "?fresh=private"
                    private = request(fresh, headers={"Cookie": "session=private"})
                    public = request(fresh)
                    assert private[1] != public[1] and request(fresh)[1] == public[1]
                    time.sleep(.2)  # remain below the edge's browse burst limit

                for path in ("/api/articles/1", "/api/feeds", "/api/explore", "/api/packs",
                             "/api/s/public/assets/0.png", "/api/s/no-store?mode=nostore",
                             "/api/s/private?mode=private"):
                    assert request(path)[1] != request(path)[1], ("unexpected cache", config, path)
                for path in ("/packs?cookie=1", "/api/s/sets-cookie"):
                    a = request(path, headers={"X-Fixture-Cookie": "yes"})
                    b = request(path, headers={"X-Fixture-Cookie": "yes"})
                    assert a[1] != b[1], "Set-Cookie response was cached"

                missing = request("/api/s/missing")
                assert missing[0] == 404 and request("/api/s/missing")[1] == missing[1]
                with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
                    responses = list(pool.map(lambda _: request("/api/s/concurrent"), range(8)))
                assert all(r[0] == 200 and r[1] == responses[0][1] for r in responses), "cache lock did not merge misses"

                main = request("/api/s/host-key")
                short = request("/api/s/host-key", host="r.morefreeze.top")
                assert main[1] != short[1], "host cache keys collided"
                assert request("/api/s/host-key", host="r.morefreeze.top")[1] == short[1]

                stale = request("/api/s/stale")
                run("docker", "exec", ident, "touch", "/tmp/force-cache-error")
                time.sleep(1.2)
                assert request("/api/s/stale")[0:2] == stale[0:2], "stale-on-error response unavailable"
                assert request("/api/s/stale", headers={"Authorization": "Bearer private"})[0] == 503, "private error request received public stale data"
                print("PASS cache hit, private/write bypass, no-store, lock, stale, host isolation:", config)
            finally:
                subprocess.run(["docker", "rm", "-f", ident], capture_output=True)
                subprocess.run(["docker", "network", "rm", ident], capture_output=True)


if __name__ == "__main__":
    main()
