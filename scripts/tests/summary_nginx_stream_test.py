#!/usr/bin/env python3
"""Exercise the real primary summary route across two nginx proxies.

The mock never calls a model. A second upstream write waits for the test to
observe the first through both nginx hops, so buffering cannot pass silently.
"""
import argparse
import pathlib
import subprocess
import tempfile

ROOT = pathlib.Path(__file__).resolve().parents[2]


def smoke(image):
    fixture = (ROOT / 'scripts/tests/fixtures/nginx.prod.before-image-timeout.conf').read_text()
    edge = (ROOT / 'deploy/nginx/rss-pal-tencent.conf').read_text()
    managed = subprocess.check_output(['python3', str(ROOT / 'scripts/ensure_image_proxy_nginx.py'), '--edge-summary-stdin'], input=edge, text=True)
    if managed != edge:
        raise RuntimeError('edge summary location differs from the deployment helper')
    with tempfile.TemporaryDirectory() as tmp:
        path = pathlib.Path(tmp)
        inner = path / 'before.conf'
        inner.write_text(fixture.replace('http://api:8080', 'http://127.0.0.1:19081'))
        subprocess.run(['python3', str(ROOT / 'scripts/ensure_image_proxy_nginx.py'), str(inner)], check=True, capture_output=True)
        source = inner.read_text()
        start = source.index('        location ~ "^/api/articles/[0-9]+/summary$" {')
        inner_block = source[start:source.index('        }', start) + len('        }')]
        start = edge.index('    location ~ "^/api/articles/[0-9]+/summary$" {')
        outer_block = edge[start:edge.index('    }', start) + len('    }')]
        (path / 'proxy.conf').write_text('gzip on; gzip_types application/x-ndjson;\n'
            'server { listen 19082; location ^~ /api {\n' + inner_block + '\n} }\n'
            'server { listen 19083;\n' + outer_block.replace('127.0.0.1:8082', '127.0.0.1:19082') + '\n}\n')
        (path / 'probe.sh').write_text('''#!/bin/sh
set -eu
nginx -t
nginx
(
  printf 'HTTP/1.1 200 OK\\r\\nContent-Type: application/x-ndjson\\r\\nCache-Control: no-store, no-transform\\r\\nX-Accel-Buffering: no\\r\\nConnection: close\\r\\n\\r\\n{"type":"heartbeat"}\\n'
  while [ ! -e /tmp/summary-first ]; do sleep 0.05; done
  printf '{"type":"done"}\\n'
) | nc -l -p 19081 >/dev/null &
wget -T 4 -S -q -O - --header 'Accept-Encoding: gzip' --post-data '{}' 'http://127.0.0.1:19083/api/articles/17/summary?stream=1' 2>/tmp/summary-headers | (
  IFS= read -r line
  test "$line" = '{"type":"heartbeat"}'
  touch /tmp/summary-first
  IFS= read -r line
  test "$line" = '{"type":"done"}'
)
grep -qi '^  X-Accel-Buffering: no' /tmp/summary-headers
grep -qi '^  Cache-Control: no-store, no-transform' /tmp/summary-headers
! grep -qi '^  Content-Encoding:' /tmp/summary-headers
''')
        subprocess.run(['docker', 'run', '--rm', '-v', f'{path}/proxy.conf:/etc/nginx/conf.d/default.conf:ro',
                        '-v', f'{path}/probe.sh:/probe.sh:ro', '--entrypoint', '/bin/sh', image, '/probe.sh'], check=True, timeout=25)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--image', default='nginx:alpine')
    smoke(parser.parse_args().image)
