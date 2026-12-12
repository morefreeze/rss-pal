const { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } = require('node:fs')
const { tmpdir } = require('node:os')
const { join, resolve } = require('node:path')
const { spawnSync } = require('node:child_process')

const nginx = readFileSync(resolve('nginx.conf'), 'utf8')
const serverBlocks = nginx.split(/(?=^server\s*\{)/m).filter(block => /^server\s*\{/m.test(block))

function serverFor(name) {
  return serverBlocks.find(block => new RegExp(`server_name\\s+[^;]*\\b${name.replaceAll('.', '\\.')}\\b[^;]*;`).test(block))
}

const mainBlock = serverFor('rss.morefreeze.top')
if (!mainBlock) {
  throw new Error('nginx.conf should keep a main server for localhost and rss.morefreeze.top')
}
if (!mainBlock.includes('server_name localhost rss.morefreeze.top;')) {
  throw new Error('main server should name localhost and rss.morefreeze.top together')
}
if (!mainBlock.includes('access_log off;')) {
  throw new Error('main server should disable access logging')
}

const shortBlock = serverFor('r.morefreeze.top')
if (!shortBlock) {
  throw new Error('nginx.conf should define an isolated r.morefreeze.top server')
}

for (const expected of [
  'listen 80;',
  'listen 443 ssl;',
  'http2 on;',
  'server_name r.morefreeze.top;',
  'ssl_certificate /etc/nginx/certs/localhost+2.pem;',
  'ssl_certificate_key /etc/nginx/certs/localhost+2-key.pem;',
  'access_log off;',
]) {
  if (!shortBlock.includes(expected)) {
    throw new Error(`short-share server should include: ${expected}`)
  }
}

function locationFor(directive) {
  const marker = `    ${directive} {`
  const start = shortBlock.indexOf(marker)
  if (start < 0) {
    throw new Error(`short-share server should define: ${directive}`)
  }
  const next = shortBlock.indexOf('\n    location ', start + marker.length)
  return shortBlock.slice(start, next < 0 ? shortBlock.length : next)
}

const shortAPILocation = locationFor('location ^~ /api/s/')
const telemetryConfigLocation = locationFor('location = /api/public/telemetry-config')
const imageProxyLocation = locationFor('location = /api/proxy/image')
for (const [name, block] of [
  ['/api/s/', shortAPILocation],
  ['/api/public/telemetry-config', telemetryConfigLocation],
  ['/api/proxy/image', imageProxyLocation],
]) {
  if (!block.includes('set $upstream_api http://api:8080;') || !block.includes('proxy_pass $upstream_api;')) {
    throw new Error(`${name} should proxy to api:8080 inside its own location`)
  }
  if ([...block.matchAll(/^\s*proxy_pass\s+/gm)].length !== 1) {
    throw new Error(`${name} should own exactly one proxy_pass`)
  }
}

const umamiScriptLocation = locationFor('location = /u/s.js')
const umamiCollectLocation = locationFor('location = /u/api/send')
if (!umamiScriptLocation.includes('limit_except GET HEAD { deny all; }') || !umamiScriptLocation.includes('proxy_pass $upstream_umami/script.js;')) {
  throw new Error('/u/s.js should only allow GET/HEAD and proxy to $upstream_umami/script.js')
}
if (!umamiCollectLocation.includes('limit_except POST { deny all; }') || !umamiCollectLocation.includes('proxy_pass $upstream_umami/api/send;')) {
  throw new Error('/u/api/send should only allow POST and proxy to $upstream_umami/api/send')
}

const rootCodeLocation = locationFor('location ~ "^/((0|1|2|3|4|5|6|7|8|9|A|B|C|D|E|F|G|H|I|J|K|L|M|N|O|P|Q|R|S|T|U|V|W|X|Y|Z|a|b|c|d|e|f|g|h|i|j|k|l|m|n|o|p|q|r|s|t|u|v|w|x|y|z){12})$"')
for (const expected of [
  'proxy_pass $upstream_api/internal/share-page/short/$1;',
  'proxy_intercept_errors on;',
  'error_page 502 503 504 =200 /index.html;',
  'proxy_hide_header Cache-Control;',
  'proxy_hide_header Referrer-Policy;',
  'proxy_hide_header X-Content-Type-Options;',
  'add_header Cache-Control "no-store" always;',
  'add_header Referrer-Policy "no-referrer" always;',
  'add_header X-Content-Type-Options "nosniff" always;',
]) {
  if (!rootCodeLocation.includes(expected)) {
    throw new Error(`short-code root location should include: ${expected}`)
  }
}

const catchAllLocation = locationFor('location /')
if (!catchAllLocation.includes('return 404;')) {
  throw new Error('short-share catch-all location should return 404 inside its own block')
}

const assetLocation = locationFor('location ^~ /assets/')
for (const expected of ['try_files $uri =404;', 'add_header Cache-Control "public, immutable";']) {
  if (!assetLocation.includes(expected)) {
    throw new Error(`/assets/ location should include: ${expected}`)
  }
}
const faviconLocations = [
  locationFor('location = /favicon.svg'),
  locationFor('location = /favicon-32.png'),
  locationFor('location = /apple-touch-icon.png'),
]
if (faviconLocations.some(block => !block.includes('try_files $uri =404;'))) {
  throw new Error('each short-share favicon location should serve only its exact existing file')
}
const staticDenyLocation = locationFor('location ~* \\.(js|css|png|jpg|jpeg|gif|ico|svg|woff|woff2)$')
if (!staticDenyLocation.includes('return 404;')) {
  throw new Error('short-share static-extension fallback should return 404 inside its own block')
}
const staticLocations = [assetLocation, ...faviconLocations, staticDenyLocation]
if (staticLocations.some(block => block.includes('proxy_pass'))) {
  throw new Error('short-share static locations must never proxy requests')
}

if (/location\s+(?:\^~\s+)?\/api(?:\s|\{)/.test(shortBlock)) {
  throw new Error('short-share server must not expose a generic /api location')
}
for (const forbidden of ['/packs', '/packs/chinese', '/Aa000000000_', '/login', '/register', '/articles', '/status']) {
  if (shortBlock.includes(forbidden)) {
    throw new Error(`short-share server must not expose application route: ${forbidden}`)
  }
}

const proxyPasses = [...shortBlock.matchAll(/^\s*proxy_pass\s+([^;]+);/gm)].map(match => match[1])
if (
  proxyPasses.length !== 6 ||
  proxyPasses.filter(target => target === '$upstream_api').length !== 3 ||
  !proxyPasses.includes('$upstream_api/internal/share-page/short/$1') ||
  !proxyPasses.includes('$upstream_umami/script.js') ||
  !proxyPasses.includes('$upstream_umami/api/send')
) {
  throw new Error(`short-share server should have exactly six allowlisted proxies, got: ${proxyPasses.join(', ')}`)
}
const upstreams = [...shortBlock.matchAll(/^\s*set\s+\$upstream_api\s+([^;]+);/gm)].map(match => match[1])
if (upstreams.length !== 4 || upstreams.some(target => target !== 'http://api:8080')) {
  throw new Error(`short-share API proxies should all resolve api:8080, got: ${upstreams.join(', ')}`)
}
const umamiUpstreams = [...shortBlock.matchAll(/^\s*set\s+\$upstream_umami\s+([^;]+);/gm)].map(match => match[1])
if (umamiUpstreams.length !== 2 || umamiUpstreams.some(target => target !== 'http://umami:3000')) {
  throw new Error(`short-share Umami proxies should all resolve umami:3000, got: ${umamiUpstreams.join(', ')}`)
}

const shortAPIIndex = shortBlock.indexOf('location ^~ /api/s/')
const staticExtensionIndex = shortBlock.indexOf('location ~* \\.(js|css|png|jpg|jpeg|gif|ico|svg|woff|woff2)$')
if (shortAPIIndex < 0 || staticExtensionIndex < 0 || shortAPIIndex > staticExtensionIndex) {
  throw new Error('short-share API prefix should explicitly outrank the later static-extension regex')
}

const fallback = locationFor('location = /index.html')
for (const expected of ['internal;', 'try_files $uri =404;', 'add_header Cache-Control "no-store" always;', 'add_header Referrer-Policy "no-referrer" always;', 'add_header X-Content-Type-Options "nosniff" always;']) {
  if (!fallback.includes(expected)) throw new Error(`short fallback should include: ${expected}`)
}
if (!/location \^~ \/internal\/\s*\{\s*return 404;\s*\}/.test(mainBlock)) {
  throw new Error('main host must deny externally requested internal endpoints')
}
const longLocation = mainBlock.slice(mainBlock.indexOf('location ~ "^/share/([^/]+)$"'), mainBlock.indexOf('    # Internal error-page'))
for (const expected of ['proxy_pass $upstream_api/internal/share-page/long/$1;', 'proxy_intercept_errors on;', 'error_page 502 503 504 =200 /index.html;', 'add_header Cache-Control "no-store" always;', 'add_header Referrer-Policy "no-referrer" always;', 'add_header X-Content-Type-Options "nosniff" always;']) {
  if (!longLocation.includes(expected)) throw new Error(`long share proxy should include: ${expected}`)
}

const parserDir = mkdtempSync(join(tmpdir(), 'rss-pal-nginx-test-'))
const certDir = join(parserDir, 'certs')
const network = `rss-pal-share-test-${process.pid}`
const gateway = `${network}-frontend`
const upstream = `${network}-api`
function docker(args) {
  const result = spawnSync('docker', args, { encoding: 'utf8' })
  if (result.status !== 0) throw new Error(`docker ${args[0]} failed: ${result.stderr || result.error}`)
  return result
}
mkdirSync(certDir)

try {
  const certificate = spawnSync('openssl', [
    'req', '-x509', '-nodes', '-newkey', 'rsa:2048',
    '-keyout', join(certDir, 'localhost+2-key.pem'),
    '-out', join(certDir, 'localhost+2.pem'),
    '-subj', '/CN=localhost',
    '-days', '1',
  ], { encoding: 'utf8' })
  if (certificate.status !== 0) {
    throw new Error(`could not generate temporary nginx test certificate:\n${certificate.stderr || certificate.stdout || certificate.error}`)
  }

  const parsed = spawnSync('docker', [
    'run', '--rm', '--entrypoint', 'nginx',
    '-v', `${resolve('nginx.conf')}:/etc/nginx/conf.d/default.conf:ro`,
    '-v', `${certDir}:/etc/nginx/certs:ro`,
    'nginx:alpine', '-t',
  ], { encoding: 'utf8' })
  if (parsed.status !== 0) {
    throw new Error(`real nginx parser rejected the deployment config:\n${parsed.stderr || parsed.stdout || parsed.error}`)
  }
  console.log((parsed.stderr || parsed.stdout).trim())

  // Exercise the deployment config, including nginx's internal redirect and
  // header inheritance, rather than only matching strings in the file.
  writeFileSync(join(parserDir, 'upstream.conf'), `server {
    listen 8080;
    location = /internal/share-page/short/Aa0000000000 { return 502; }
    location = /internal/share-page/long/unavailable { return 503; }
    # Match Gin's trailing-slash redirect, so accidental proxying cannot look
    # like a successful SPA response in this regression test.
    location = /internal/share-page/long/Abcd1234/ { return 301 /internal/share-page/long/Abcd1234; }
    location = /internal/share-page/long/a/b { return 404; }
    location /internal/share-page/ {
      add_header Cache-Control "no-store";
      add_header Referrer-Policy "no-referrer";
      add_header X-Content-Type-Options "nosniff";
      return 200 "share endpoint: $uri";
    }
    location / { return 404; }
  }`)
  mkdirSync(join(parserDir, 'html'))
  writeFileSync(join(parserDir, 'html/index.html'), '<html><head><title>RSS Pal</title></head><body>fallback shell</body></html>')
  docker(['network', 'create', network])
  docker(['run', '-d', '--rm', '--name', upstream, '--network', network, '--network-alias', 'api',
    '-v', `${join(parserDir, 'upstream.conf')}:/etc/nginx/conf.d/default.conf:ro`, 'nginx:alpine'])
  docker(['run', '-d', '--rm', '--name', gateway, '--network', network,
    '-v', `${resolve('nginx.conf')}:/etc/nginx/conf.d/default.conf:ro`,
    '-v', `${certDir}:/etc/nginx/certs:ro`,
    '-v', `${join(parserDir, 'html')}:/usr/share/nginx/html:ro`, 'nginx:alpine'])
  // Container creation returns before nginx necessarily accepts connections.
  docker(['exec', gateway, 'sh', '-c', 'attempt=0; until wget -q -O /dev/null http://127.0.0.1/index.html; do attempt=$((attempt + 1)); [ "$attempt" -lt 50 ] || exit 1; sleep 0.1; done'])
  function request(host, path, status) {
    const result = spawnSync('docker', ['exec', gateway, 'wget', '-S', '-O', '-', '--header', `Host: ${host}`, `http://127.0.0.1${path}`], { encoding: 'utf8' })
    if (!result.stderr.includes(`HTTP/1.1 ${status}`)) throw new Error(`${host}${path}: expected ${status}, got ${result.stderr}`)
    return result
  }
  for (const [host, path, expectedBody] of [
    ['rss.morefreeze.top', '/share/Abcd1234', 'share endpoint: /internal/share-page/long/Abcd1234'],
    ['r.morefreeze.top', '/Bb1111111111', 'share endpoint: /internal/share-page/short/Bb1111111111'],
    ['rss.morefreeze.top', '/share/unavailable', 'fallback shell'],
    ['r.morefreeze.top', '/Aa0000000000', 'fallback shell'],
  ]) {
    const response = request(host, path, 200)
    if (!response.stdout.includes(expectedBody)) throw new Error(`${host}${path}: wrong upstream or fallback body`)
    for (const header of ['Cache-Control: no-store', 'Referrer-Policy: no-referrer', 'X-Content-Type-Options: nosniff']) {
      if (response.stderr.split(header).length !== 2) throw new Error(`${host}${path}: missing or duplicate ${header}`)
    }
  }
  for (const path of ['/share/Abcd1234/', '/share/a/b']) {
    const response = request('rss.morefreeze.top', path, 200)
    if (!response.stdout.includes('fallback shell') || /Location:|HTTP\/1.1 30/i.test(response.stderr)) {
      throw new Error(`${path}: must serve the SPA shell directly without an internal redirect`)
    }
  }
  for (const path of ['/share/Abcd1234', '/share/Abcd1234/', '/share/a/b', '/packs', '/packs/chinese', '/Aa000000000_', '/login', '/register', '/articles', '/status', '/api', '/api/auth/me', '/u', '/u/', '/u/login', '/u/api/websites', '/', '/index.html', '/internal/share-page/short/Bb1111111111', '/Aa000000000', '/Aa00000000000']) {
    request('r.morefreeze.top', path, 404)
  }
  request('rss.morefreeze.top', '/internal/share-page/long/Abcd1234', 404)
} finally {
  spawnSync('docker', ['rm', '-f', gateway, upstream], { encoding: 'utf8' })
  spawnSync('docker', ['network', 'rm', network], { encoding: 'utf8' })
  rmSync(parserDir, { recursive: true, force: true })
}

console.log('nginx short-share host test passed')
