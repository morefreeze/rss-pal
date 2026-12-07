import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, it } from 'vitest'

const read = (path: string) => readFileSync(resolve(path), 'utf8')
const origin = 'https://rss.morefreeze.top'

it('ships index metadata with canonical and social previews', () => {
  const doc = new DOMParser().parseFromString(read('index.html'), 'text/html')
  expect(doc.documentElement.lang).toBe('zh-CN')
  expect(doc.title).toContain('中文 AI 摘要')
  expect(doc.querySelector('link[rel="canonical"]')?.getAttribute('href')).toBe(`${origin}/`)
  const expected = { 'og:type': 'website', 'og:site_name': 'RSS Pal', 'og:url': `${origin}/`, 'og:image': `${origin}/app-icon-512.png`, 'twitter:card': 'summary' }
  for (const [key, value] of Object.entries(expected)) {
    expect(doc.querySelector(`meta[property="${key}"], meta[name="${key}"]`)?.getAttribute('content')).toBe(value)
  }
  for (const key of ['description', 'og:title', 'og:description', 'twitter:title', 'twitter:description']) {
    expect(doc.querySelector(`meta[property="${key}"], meta[name="${key}"]`)?.getAttribute('content')?.length).toBeGreaterThan(10)
  }
  expect(readFileSync(resolve('public/app-icon-512.png')).length).toBeGreaterThan(0)
})

it('ships crawl directives and a valid sitemap including the official packs', () => {
  const robots = read('public/robots.txt')
  expect(robots).toContain('User-agent: *')
  for (const path of ['/', '/privacy.html', '/status']) expect(robots.split('\n')).toContain(`Allow: ${path}`)
  for (const path of ['/api/', '/admin/', '/settings', '/articles', '/feeds']) expect(robots).toContain(`Disallow: ${path}`)
  expect(robots).toContain(`Sitemap: ${origin}/sitemap.xml`)
  const sitemap = new DOMParser().parseFromString(read('public/sitemap.xml'), 'application/xml')
  expect(sitemap.querySelector('parsererror')).toBeNull()
  expect(sitemap.documentElement.namespaceURI).toBe('http://www.sitemaps.org/schemas/sitemap/0.9')
  expect(Array.from(sitemap.querySelectorAll('url > loc'), loc => loc.textContent)).toEqual(['/', '/privacy.html', '/status', '/packs', '/packs/chinese', '/packs/engineering', '/packs/product'].map(path => `${origin}${path}`))
})

it('serves crawler files as exact static routes only on the main nginx host', () => {
  const [main, short] = read('nginx.conf').split(/^server \{/m).slice(1)
  for (const [path, type] of [['robots.txt', 'text/plain'], ['sitemap.xml', 'application/xml']]) {
    const block = main.slice(main.indexOf(`location = /${path} {`)).split('\n    }')[0]
    expect(block).toContain('types { }')
    expect(block).toContain(`default_type ${type};`)
    expect(block).toContain('try_files $uri =404;')
    expect(block).not.toContain('/index.html')
    expect(short).not.toContain(path)
  }
})
