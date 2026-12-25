#!/usr/bin/env python3
"""Exercise the deployment helper against the actual single-file bind source."""
import pathlib
import re
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[2]
HELPER = ROOT / "scripts/ensure_image_proxy_nginx.py"
FIXTURE = ROOT / "scripts/tests/fixtures/nginx.prod.before-image-timeout.conf"


class ImageProxyNginxTest(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.path = pathlib.Path(self.directory.name) / "nginx.prod.conf"
        self.original = FIXTURE.read_text()
        self.path.write_text(self.original)
        self.path.chmod(0o640)

    def run_helper(self, *args, stdin=None):
        return subprocess.run(["python3", str(HELPER), *map(str, args)], input=stdin, capture_output=True, text=True)

    def without_summary(self, source):
        return re.sub(r'\n        location ~ "\^/api/articles/\[0-9\]\+/summary\$" \{\n.*?\n        \}\n', '', source, flags=re.S)

    def assert_refused_without_write(self, source):
        with tempfile.TemporaryDirectory(dir=self.path.parent) as directory:
            path = pathlib.Path(directory) / "nginx.prod.conf"
            original = source.encode("utf-8")
            path.write_bytes(original)
            path.chmod(0o640)
            inode = path.stat().st_ino
            result = self.run_helper(path)
            self.assertNotEqual(result.returncode, 0, "unsafe configuration accepted")
            self.assertEqual(path.read_bytes(), original)
            self.assertEqual(path.stat().st_ino, inode)
            self.assertEqual(path.stat().st_mode & 0o777, 0o640)
            self.assertEqual(list(path.parent.glob("*.bak")), [])
            self.assertEqual(list(path.parent.iterdir()), [path])

    def test_actual_mounted_template_backup_atomic_idempotent_and_restore(self):
        inode = self.path.stat().st_ino
        result = self.run_helper(self.path)
        self.assertEqual(result.returncode, 0, result.stderr)
        backup = pathlib.Path(result.stdout.strip())
        self.assertEqual(backup.read_text(), self.original)
        self.assertEqual(self.path.stat().st_mode & 0o777, 0o640)
        self.assertNotEqual(inode, self.path.stat().st_ino)
        updated = self.path.read_text()
        added = updated[updated.index("    location = /push-worker.js {"):updated.index("    location ^~ /api {")]
        exact = added[added.index("    location = /api/proxy/image {"):]
        self.assertIn("proxy_pass $upstream_api;", exact)
        self.assertIn("proxy_set_header Host $host;", exact)
        self.assertIn("proxy_read_timeout 120s;", exact)
        self.assertEqual(self.without_summary(updated.replace(added, "")), self.original)
        again = self.run_helper(self.path)
        self.assertEqual(again.returncode, 0, again.stderr)
        self.assertEqual(again.stdout, "")
        self.assertEqual(len(list(self.path.parent.glob("*.bak"))), 1)
        self.assertEqual(self.run_helper("--check-stdin", stdin=updated).returncode, 0)
        self.assertNotEqual(self.run_helper("--check-stdin", stdin=self.original).returncode, 0)
        restored = self.run_helper("--restore", backup, self.path)
        self.assertEqual(restored.returncode, 0, restored.stderr)
        self.assertEqual(self.path.read_text(), self.original)

    def test_custom_upstream_headers_and_unrelated_routes_are_preserved(self):
        self.original = self.original.replace("http://api:8080", "http://private-api:18080").replace(
            "proxy_set_header Host $host;", "proxy_set_header Host internal.example;"
        ).replace("    # SPA fallback.", "    location = /custom { return 204; }\n\n    # SPA fallback.")
        self.path.write_text(self.original)
        result = self.run_helper(self.path)
        self.assertEqual(result.returncode, 0, result.stderr)
        updated = self.path.read_text()
        added = updated[updated.index("    location = /push-worker.js {"):updated.index("    location ^~ /api {")]
        exact = added[added.index("    location = /api/proxy/image {"):]
        self.assertIn("http://private-api:18080", exact)
        self.assertIn("proxy_set_header Host internal.example;", exact)
        self.assertEqual(self.without_summary(updated.replace(added, "")), self.original)

    def test_existing_recognized_image_location_changes_only_timeout(self):
        self.assertEqual(self.run_helper(self.path).returncode, 0)
        valid = self.path.read_text()
        stale = valid.replace("proxy_read_timeout 120s;", "proxy_read_timeout 60s;", 1)
        self.path.write_text(stale)
        result = self.run_helper(self.path)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.path.read_text(), valid)
        self.assertEqual(pathlib.Path(result.stdout.strip()).read_text(), stale)

    def test_pwa_assets_have_exact_routes_and_revalidate(self):
        result = self.run_helper(self.path)
        self.assertEqual(result.returncode, 0, result.stderr)
        updated = self.path.read_text()
        for route in ("push-worker.js", "manifest.webmanifest"):
            with self.subTest(route=route):
                start = updated.index(f"    location = /{route} {{")
                block = updated[start:updated.index("    }", start)]
                self.assertIn("try_files $uri =404;", block)
                self.assertIn('add_header Cache-Control "no-cache, must-revalidate";', block)
                if route == "manifest.webmanifest":
                    self.assertIn("default_type application/manifest+json;", block)
        stale = updated.replace(
            'location = /push-worker.js {', 'location = /old-push-worker.js {', 1
        )
        self.assertNotEqual(self.run_helper("--check-stdin", stdin=stale).returncode, 0)

    def test_summary_stream_is_nested_under_api_and_does_not_change_generic_proxy(self):
        result = self.run_helper(self.path)
        self.assertEqual(result.returncode, 0, result.stderr)
        updated = self.path.read_text()
        start = updated.index('        location ~ "^/api/articles/[0-9]+/summary$" {')
        self.assertGreater(start, updated.index('    location ^~ /api {'))
        block = updated[start:updated.index('        }', start)]
        for required in ('proxy_pass $upstream_api;', 'proxy_set_header Host $host;', 'proxy_buffering off;', 'gzip off;', 'proxy_read_timeout 60s;', 'proxy_pass_header X-Accel-Buffering;'):
            self.assertIn(required, block)
        self.assertEqual(self.run_helper('--check-stdin', stdin=updated).returncode, 0)
        self.assertNotEqual(self.run_helper('--check-stdin', stdin=updated.replace('proxy_pass_header X-Accel-Buffering;', 'proxy_hide_header X-Accel-Buffering;')).returncode, 0)

    def test_edge_summary_touches_only_the_primary_tls_server(self):
        tracked = (ROOT / 'deploy/nginx/rss-pal-tencent.conf').read_text()
        first = self.run_helper('--edge-summary-stdin', stdin=tracked)
        self.assertEqual(first.returncode, 0, first.stderr)
        self.assertEqual(first.stdout, tracked)
        old = re.sub(r'    location ~ "\^/api/articles/\[0-9\]\+/summary\$" \{\n.*?\n    \}\n\n', '', tracked, flags=re.S)
        generated = self.run_helper('--edge-summary-stdin', stdin=old)
        self.assertEqual(generated.returncode, 0, generated.stderr)
        self.assertEqual(generated.stdout.count('proxy_pass_header X-Accel-Buffering;'), 1)
        self.assertEqual(self.run_helper('--edge-summary-stdin', stdin=generated.stdout).stdout, generated.stdout)
        self.assertEqual(old.split('server_name r.morefreeze.top;', 1)[1], generated.stdout.split('server_name r.morefreeze.top;', 1)[1])

    def test_loaded_nginx_dump_and_tracked_multihost_config(self):
        tracked = (ROOT / "frontend/nginx.conf").read_text()
        dump = "# configuration file /etc/nginx/nginx.conf:\nhttp { include /etc/nginx/conf.d/*.conf; }\n" + tracked
        result = self.run_helper("--check-stdin", stdin=dump)
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_refuses_more_specific_prefix_and_matching_or_unknown_regex(self):
        for route in [
            'location ^~ /api/proxy/ { return 403; }',
            'location /api/proxy/ { return 403; }',
            'location /api/proxy/im { return 403; }',
            'location "^~" "/api/proxy/" { return 403; }',
            'location ~ ^/api/proxy/image$ { return 403; }',
            'location ~ "^/api/proxy/image$" { return 403; }',
            'location "~*" "^/API/PROXY/IMAGE$" { return 403; }',
            'location ~ "(?i)^/api/proxy/image$" { return 403; }',
            'location ~ "^/not-image$|/api/proxy/image" { return 403; }',
            'location ~ "(?i)^/unrelated$" { return 403; }',
            r'location ~ "\x2fapi/proxy/image" { return 403; }',
            r'location ~ \\x2fapi/proxy/image { return 403; }',
            'location ~ [[:alpha:]] { return 403; }',
            'include private-routes.conf;',
        ]:
            with self.subTest(route=route):
                source = self.original.replace("    # API proxy.", "    " + route + "\n\n    # API proxy.")
                # A plain generic prefix permits nginx regex locations to
                # override it; inserting an exact route must not erase that.
                source = source.replace("location ^~ /api {", "location /api {")
                self.assert_refused_without_write(source)

    def test_refuses_quoted_directive_names_recursively_before_classification(self):
        routes = [
            '"location" ^~ /api/proxy/ { return 403; }',
            "'location' ^~ /api/proxy/ { return 403; }",
            '"include" private-routes.conf;',
            "'include' private-routes.conf;",
            'location /custom { "location" /custom/private { return 403; } }',
            'location /custom { "return" 204; }',
        ]
        sources = [self.original.replace("    # API proxy.", "    " + route + "\n\n    # API proxy.") for route in routes]
        sources += [self.original + quoted + ' { location /api/proxy/ { return 403; } }\n' for quoted in ['"server"', "'server'"]]
        for source in sources:
            with self.subTest(source=source[-180:]):
                self.assert_refused_without_write(source)

    def test_anchored_literal_prefix_proves_character_class_routes_disjoint(self):
        for pattern in ['^/share/([^/]+)$', '^/assets/[a-z]+$', '^/SHARE/([^/]+)$']:
            with self.subTest(pattern=pattern):
                route = f'    location ~* "{pattern}" {{ return 204; }}\n'
                source = self.original.replace('    # API proxy.', route + '    # API proxy.')
                self.path.write_text(source)
                result = self.run_helper(self.path)
                self.assertEqual(result.returncode, 0, result.stderr)
                updated = self.path.read_text()
                self.assertIn(route, updated)
                self.assertEqual(self.run_helper('--check-stdin', stdin=updated).returncode, 0)

    def test_literal_prefix_does_not_hide_ambiguous_or_matching_branches(self):
        for pattern in [
            '^/share/([^/]+)$|^/api/proxy/image$',
            '^/share/([^/]+)$|/api/proxy/image',
            '^/share/([^/]+)|/api/proxy/image',
            '^/share/(foo|[^/]+)$',  # Prefix shortcut also rejects nested branches.
            '/share/([^/]+)$',
            '^/[s]hare/([^/]+)$',
            '^/API/PROXY/[^/]+$',
            '^/a?pi/proxy/[^/]+$',
            '^/x*/api/proxy/[^/]+$',
            '^/x{0}/api/proxy/[^/]+$',
            '^/share/(?i)[^/]+$',
            r'^/share/\K[^/]+$',
        ]:
            with self.subTest(pattern=pattern):
                source = self.original.replace('    # API proxy.', f'    location ~* "{pattern}" {{ return 403; }}\n    # API proxy.')
                self.assert_refused_without_write(source)

    def test_refuses_proxy_pass_uri_components_before_backup(self):
        for suffix in ["/", "/base", "?query=1", "#fragment"]:
            for variable in [False, True]:
                with self.subTest(suffix=suffix, variable=variable):
                    source = self.original.replace("location ^~ /api {", "location /api/ {")
                    if variable:
                        source = source.replace("http://api:8080", "http://api:8080" + suffix)
                    else:
                        source = source.replace("        set $upstream_api http://api:8080;\n", "")
                        source = source.replace("proxy_pass $upstream_api;", "proxy_pass http://127.0.0.1:18080" + suffix + ";")
                    self.assert_refused_without_write(source)

    def test_unrelated_routes_and_origin_only_static_upstream_are_preserved(self):
        routes = '''    location /api/proxy/health { return 204; }
    location /api/proxy/image-extra { return 204; }
    location ~ "^/unrelated$" { return 204; }
    location ~ ^/api/media/ { return 204; }
    location ~* \\.(png|css)$ { return 404; }
    location "~*" "^/quoted-unrelated$" { return 200 "quoted argument"; }

'''
        source = self.original.replace("    # API proxy.", routes + "    # API proxy.")
        source = source.replace("        set $upstream_api http://api:8080;\n", "")
        source = source.replace("proxy_pass $upstream_api;", "proxy_pass http://127.0.0.1:18080;")
        source = source.replace("server_name localhost;", 'server_name "localhost";')
        self.path.write_text(source)
        result = self.run_helper(self.path)
        self.assertEqual(result.returncode, 0, result.stderr)
        updated = self.path.read_text()
        added = updated[updated.index("    location = /push-worker.js {"):updated.index("    location ^~ /api {")]
        exact = added[added.index("    location = /api/proxy/image {"):]
        self.assertEqual(self.without_summary(updated.replace(added, "")), source)
        self.assertIn("proxy_pass http://127.0.0.1:18080;", exact)
        again = self.run_helper(self.path)
        self.assertEqual(again.returncode, 0, again.stderr)
        self.assertEqual(again.stdout, "")

    def test_refuses_unknown_ambiguous_or_symlink_without_overwrite(self):
        cases = [
            self.original.replace("location ^~ /api {", "location ^~ /unknown {"),
            self.original.replace("proxy_read_timeout 60s;", "include hidden-api.conf;"),
            self.original.replace("location ^~ /api {", "location ^~ /api { if ($request_method = POST) { return 403; }"),
            self.original.replace("proxy_pass $upstream_api;", "proxy_pass $upstream_api; proxy_pass http://another;"),
            self.original + "server { location /api { proxy_pass http://ambiguous; } }",
            self.original.replace("location ^~ /api {", "location = /api/proxy/image { return 404; }\n    location ^~ /api {"),
        ]
        for source in cases:
            with self.subTest(source=source[-120:]):
                self.path.write_text(source)
                result = self.run_helper(self.path)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(self.path.read_text(), source)
                self.assertEqual(list(self.path.parent.glob("*.bak")), [])
        self.path.unlink()
        target = self.path.parent / "target"
        target.write_text(self.original)
        self.path.symlink_to(target)
        self.assertNotEqual(self.run_helper(self.path).returncode, 0)
        self.assertEqual(target.read_text(), self.original)

    def test_feedback_locations_cloned_with_18m_limit_and_60s_timeout(self):
        source = self.original.replace("proxy_read_timeout 60s;", "proxy_read_timeout 90s;")
        source = source.replace("http://api:8080", "http://private-api:18080")
        source = source.replace("proxy_set_header Host $host;", "proxy_set_header Host internal.example;")
        self.path.write_text(source)
        result = self.run_helper(self.path)
        self.assertEqual(result.returncode, 0, result.stderr)
        updated = self.path.read_text()
        for path in ("/api/feedback", "/api/public/feedback"):
            with self.subTest(path=path):
                start = updated.index(f"    location = {path} {{")
                block = updated[start:updated.index("    }", start)]
                self.assertIn("client_max_body_size 18m;", block)
                self.assertIn("proxy_pass $upstream_api;", block)
                self.assertIn("http://private-api:18080", block)
                self.assertIn("proxy_set_header Host internal.example;", block)
                self.assertIn("proxy_read_timeout 60s;", block)
        self.assertEqual(self.run_helper("--check-stdin", stdin=updated).returncode, 0)
        again = self.run_helper(self.path)
        self.assertEqual(again.returncode, 0, again.stderr)
        self.assertEqual(again.stdout, "")

    def test_existing_feedback_locations_repaired_and_checked(self):
        self.assertEqual(self.run_helper(self.path).returncode, 0)
        valid = self.path.read_text()
        # Wrong body size and wrong read timeout are repaired in place.
        stale_size = valid.replace("client_max_body_size 18m;", "client_max_body_size 5m;", 1)
        self.assertNotEqual(self.run_helper("--check-stdin", stdin=stale_size).returncode, 0)
        self.path.write_text(stale_size)
        self.assertEqual(self.run_helper(self.path).returncode, 0)
        self.assertEqual(self.path.read_text(), valid)

        # Missing client_max_body_size and missing proxy_read_timeout are inserted cleanly.
        minimal_feedback = valid.replace(
            "        client_max_body_size 18m;\n", "", 1
        ).replace(
            "        proxy_read_timeout 60s;\n", "", 1
        )
        self.assertNotEqual(self.run_helper("--check-stdin", stdin=minimal_feedback).returncode, 0)
        self.path.write_text(minimal_feedback)
        repaired_run = self.run_helper(self.path)
        self.assertEqual(repaired_run.returncode, 0, repaired_run.stderr)
        repaired = self.path.read_text()
        self.assertEqual(self.run_helper("--check-stdin", stdin=repaired).returncode, 0)
        start = repaired.index("    location = /api/feedback {")
        block = repaired[start:repaired.index("    }", start)]
        self.assertIn("client_max_body_size 18m;", block)
        self.assertIn("proxy_read_timeout 60s;", block)

        # Missing one of the two feedback locations fails --check-stdin.
        missing_public = valid.replace("location = /api/public/feedback {", "location = /api/other {", 1)
        self.assertNotEqual(self.run_helper("--check-stdin", stdin=missing_public).returncode, 0)

    def test_refuses_feedback_conflicts_mismatches_and_body_size_on_other_routes(self):
        self.assertEqual(self.run_helper(self.path).returncode, 0)
        valid = self.path.read_text()
        cases = [
            # client_max_body_size must remain forbidden on generic /api and /api/proxy/image.
            self.original.replace(
                "    location ^~ /api {\n",
                "    location ^~ /api {\n        client_max_body_size 18m;\n",
            ),
            valid.replace(
                "    location = /api/proxy/image {\n",
                "    location = /api/proxy/image {\n        client_max_body_size 18m;\n",
            ),
            # Conflicting prefix or regex locations for feedback endpoints.
            self.original.replace("    # API proxy.", "    location ^~ /api/public/ { return 403; }\n\n    # API proxy."),
            self.original.replace("    # API proxy.", '    location ~ "^/api/feedback$" { return 403; }\n\n    # API proxy.'),
            # Existing feedback location with unexpected directive or mismatched upstream.
            self.original.replace("    # API proxy.", "    location = /api/feedback { return 404; }\n\n    # API proxy."),
            valid.replace(
                "    location = /api/feedback {\n        client_max_body_size 18m;\n        set $upstream_api http://api:8080;",
                "    location = /api/feedback {\n        client_max_body_size 18m;\n        set $upstream_api http://other:8080;",
            ),
        ]
        for source in cases:
            with self.subTest(source=source[-160:]):
                self.assert_refused_without_write(source)


if __name__ == "__main__":
    unittest.main()
