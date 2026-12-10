const { test } = require('node:test')
const assert = require('node:assert/strict')
const { readFileSync, writeFileSync, mkdtempSync, mkdirSync, rmSync } = require('node:fs')
const { resolve, join } = require('node:path')
const { tmpdir } = require('node:os')
const { spawnSync } = require('node:child_process')

const config = readFileSync(resolve('nginx.conf'), 'utf8')
test('pack routes use main-host prefix proxies with revalidation and outage fallback', () => {
  const [main, short] = config.split(/^server \{/m).slice(1)
  for (const directive of ['location = /packs {', 'location ^~ /packs/ {']) {
    const block = main.slice(main.indexOf(directive)).split('\n    }')[0]
    assert.ok(block.includes('proxy_intercept_errors on;'))
    assert.ok(block.includes('error_page 502 503 504 =200 /index.html;'))
    assert.ok(block.includes('add_header Cache-Control "no-cache, must-revalidate" always;'))
  }
  assert.ok(!short.includes('/packs'))
  const validated = spawnSync('python3', ['../scripts/ensure_image_proxy_nginx.py', '--check-stdin'], { input: config, encoding: 'utf8' })
  assert.equal(validated.status, 0, validated.stderr || 'image proxy validator rejected nginx routes')
  assert.ok(JSON.parse(readFileSync('package.json', 'utf8')).scripts['test:legacy'].includes('test/*.test.cjs'))
})

test('real nginx forwards slugs, confines malformed paths, falls back on outage, and closes short host', () => {
  const dir = mkdtempSync(join(tmpdir(), 'rss-pal-pack-nginx-'))
  const network = `rss-pal-packs-test-${process.pid}`
  const upstream = `${network}-api`, gateway = `${network}-frontend`
  const run = (command, args) => {
    const result = spawnSync(command, args, { encoding: 'utf8', timeout: 60000 })
    assert.equal(result.status, 0, `${command} ${args[0]}: ${result.stderr || result.error}`)
    return result
  }
  const docker = args => run('docker', args)
  try {
    mkdirSync(join(dir, 'certs')); mkdirSync(join(dir, 'html'))
    run('openssl', ['req', '-x509', '-nodes', '-newkey', 'rsa:2048', '-keyout', join(dir, 'certs/localhost+2-key.pem'), '-out', join(dir, 'certs/localhost+2.pem'), '-subj', '/CN=localhost', '-days', '1'])
    writeFileSync(join(dir, 'html/index.html'), '<html><head><title>Fallback</title></head><body>fallback shell</body></html>')
    writeFileSync(join(dir, 'upstream.conf'), `server {
      listen 8080;
      location = /internal/pack-page/product { return 503; }
      location = /internal/pack-page/unknown { return 200 '<html><head><meta name="robots" content="noindex"></head><body>unknown pack</body></html>'; }
      location /internal/pack-page { add_header Cache-Control "no-cache, must-revalidate"; return 200 "pack endpoint: $uri"; }
      location / { return 404; }
    }`)
    docker(['network', 'create', network])
    docker(['run', '-d', '--rm', '--name', upstream, '--network', network, '--network-alias', 'api', '-v', `${join(dir, 'upstream.conf')}:/etc/nginx/conf.d/default.conf:ro`, 'nginx:alpine'])
    docker(['run', '-d', '--rm', '--name', gateway, '--network', network, '-v', `${resolve('nginx.conf')}:/etc/nginx/conf.d/default.conf:ro`, '-v', `${join(dir, 'certs')}:/etc/nginx/certs:ro`, '-v', `${join(dir, 'html')}:/usr/share/nginx/html:ro`, 'nginx:alpine'])
    docker(['exec', gateway, 'sh', '-c', 'attempt=0; until wget -q -O /dev/null http://127.0.0.1/index.html; do attempt=$((attempt + 1)); [ "$attempt" -lt 50 ] || exit 1; sleep 0.1; done'])
    const request = (host, path, status = 200) => {
      const result = spawnSync('docker', ['exec', gateway, 'wget', '-S', '-O', '-', '--header', `Host: ${host}`, `http://127.0.0.1${path}`], { encoding: 'utf8', timeout: 15000 })
      assert.ok(result.stderr.includes(`HTTP/1.1 ${status}`), `${host}${path}: ${result.stderr}`)
      return result
    }
    for (const [path, expected] of [['/packs', '/internal/pack-page'], ['/packs/', '/internal/pack-page'], ['/packs/chinese', '/internal/pack-page/chinese'], ['/packs/engineering?utm_source=test', '/internal/pack-page/engineering'], ['/packs/chinese/', '/internal/pack-page/chinese']]) {
      const response = request('rss.morefreeze.top', path)
      assert.equal(response.stdout, `pack endpoint: ${expected}`)
      assert.equal(response.stderr.split('Cache-Control: no-cache, must-revalidate').length, 2)
    }
    for (const path of ['/packs/unknown', '/packs/a/b', '/packs/chinese/extra', '/packs/internal/share-page/a', '/packs/unknown.js']) {
      assert.ok(request('rss.morefreeze.top', path).stdout.includes('content="noindex"'))
    }
    assert.ok(request('rss.morefreeze.top', '/packs/product').stdout.includes('fallback shell'))
    for (const path of ['/internal/pack-page', '/internal/pack-page/chinese', '/packs/../internal/pack-page']) request('rss.morefreeze.top', path, 404)
    for (const path of ['/packs', '/packs/chinese', '/packs/engineering', '/login', '/index.html', '/Abc12345678_', '/Abc1234567890']) request('r.morefreeze.top', path, 404)
    docker(['rm', '-f', upstream])
    // Warm public pages remain available during an upstream outage; a cold
    // cache key must still reach the existing SPA recovery shell.
    assert.equal(request('rss.morefreeze.top', '/packs').stdout, 'pack endpoint: /internal/pack-page')
    assert.ok(request('rss.morefreeze.top', '/packs?cache_miss=outage').stdout.includes('fallback shell'))
  } finally {
    spawnSync('docker', ['rm', '-f', gateway, upstream], { encoding: 'utf8' })
    spawnSync('docker', ['network', 'rm', network], { encoding: 'utf8' })
    rmSync(dir, { recursive: true, force: true })
  }
})
