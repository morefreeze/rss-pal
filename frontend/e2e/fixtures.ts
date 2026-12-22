import { test as base, expect } from '@playwright/test'

export const user = {
  id: 1,
  username: 'page-ci',
  nickname: '页面验证',
  is_admin: false,
  needs_nickname: false,
  needs_password: false,
}

const timestamp = '2026-12-01T08:00:00Z'
export const articles = [1, 2, 3].map(id => ({
  id,
  feed_id: 1,
  feed_title: '测试订阅',
  title: `页面验证文章 ${id}：在不同屏幕上阅读`,
  url: `https://source.example/articles/${id}`,
  content: `# 浏览器验证正文 ${id}\n\n` + Array.from({ length: 16 }, (_, index) =>
    `## 第 ${index + 1} 节\n\n这是一段用于验证阅读布局的固定内容。文章应能正常滚动，按钮应始终可用。\n\n` +
    '[阅读来源](https://source.example/about) 与 **加粗内容**。',
  ).join('\n\n'),
  summary_brief: '固定摘要：用于检查列表、详情和菜单的页面行为。',
  summary_detailed: '## 文章摘要\n\n- 页面布局\n- 阅读与分享',
  published_at: timestamp,
  fetched_at: timestamp,
  word_count: 1800,
  reading_minutes: 6,
  processing_state: 'ready',
  manual_tags: [],
}))

const feed = {
  id: 1,
  title: '测试订阅',
  url: 'https://source.example/feed.xml',
  last_fetched_at: timestamp,
  fetch_interval_minutes: 60,
  is_active: true,
  owner_id: user.id,
  feed_type: 'rss',
  created_at: timestamp,
  article_count: articles.length,
  unread_count: articles.length,
  expand_links: false,
}

export const sharedArticle = {
  ...articles[0],
  snapshotted_at: timestamp,
  sharer_name: '页面验证',
  registration_allowed: false,
}

type ApiRequest = { method: string; path: string; body: unknown }
type AppFixture = { signIn(): Promise<void>; requests: ApiRequest[] }

// Only the HTTP boundary is mocked. Tests use the actual production JS, CSS,
// router, components and browser layout. Every test gets its own API state.
export const test = base.extend<{ app: AppFixture }>({
  app: [async ({ page, context, baseURL }, use, testInfo) => {
    const origin = new URL(baseURL!).origin
    const requests: ApiRequest[] = []
    const unexpected: string[] = []
    const pageErrors: string[] = []
    const hidden = new Set<number>()
    const saved = new Set<number>()
    const progress = new Map<number, unknown>()
    page.on('pageerror', error => pageErrors.push(error.message))

    // Playwright always reports `navigator.webdriver === true`, which the app treats as an
    // automation session and excludes from first-party traffic collection. Page CI emulates a
    // real visitor so the analytics assertions below exercise the human path.
    await context.addInitScript(() => {
      Object.defineProperty(navigator, 'webdriver', { configurable: true, get: () => false })
    })

    await context.route('**/*', async route => {
      const request = route.request()
      const url = new URL(request.url())
      const method = request.method()
      const path = url.pathname
      if (url.origin !== origin) {
        unexpected.push(`${method} ${url.origin}${path}`)
        await route.abort('blockedbyclient')
        return
      }
      if (!path.startsWith('/api/')) {
        await route.continue()
        return
      }

      const body = request.postDataJSON() as Record<string, unknown> | null
      requests.push({ method, path, body })
      const reply = (json: unknown, status = 200) => route.fulfill({ status, json })
      const key = `${method} ${path}`
      const publicEndpoints = [
        'GET /api/auth/methods', 'POST /api/auth/init', 'POST /api/auth/login',
        'GET /api/health', 'POST /api/traffic/page-view',
        'POST /api/traffic/funnel', 'POST /api/s/funnel',
        'GET /api/public/telemetry-config',
        'GET /api/share/page-ci-share', 'GET /api/share/expired',
      ]
      if (!publicEndpoints.includes(key) && request.headers().authorization !== 'Bearer synthetic-page-ci-token') {
        unexpected.push(`Missing test authorization: ${key}`)
        return reply({ error: '未登录' }, 401)
      }
      switch (key) {
        case 'GET /api/auth/methods':
          return reply({ public_registration: false, legacy_password: true, email: false, qq: false, github: false, google: false, apple: false })
        case 'POST /api/auth/init':
          return reply({ error: '管理员已存在' }, 409)
        case 'POST /api/auth/login':
          return body?.username === user.username && body?.password === 'page-ci-password'
            ? reply({ token: 'synthetic-page-ci-token', user })
            : reply({ error: '账号或密码错误' }, 401)
        case 'GET /api/auth/me':
          return reply(user)
        case 'GET /api/health':
          return reply({ status: 'ok', version: 'page-ci' })
        case 'GET /api/feeds':
          return reply([feed])
        case 'GET /api/tags/sidebar':
          return reply({ tags: [], total_count: articles.length - hidden.size, untagged_count: articles.length - hidden.size })
        case 'GET /api/articles/unread-count':
          return reply({ count: articles.length - hidden.size })
        case 'GET /api/articles': {
          const rows = articles.filter(article => !hidden.has(article.id) &&
            (url.searchParams.get('saved') !== 'true' || saved.has(article.id)))
          const offset = Number(url.searchParams.get('offset') || 0)
          const limit = Number(url.searchParams.get('limit') || 20)
          // Match the lean list contract: full content arrives via detail GET.
          return reply(rows.slice(offset, offset + limit).map(({ content: _content, summary_detailed: _summary, ...article }) => article))
        }
        case 'GET /api/templates':
        case 'GET /api/tags':
          return reply([])
        case 'POST /api/preferences/save':
          saved.add(Number(body?.article_id))
          return reply({ ok: true })
        case 'DELETE /api/preferences/save':
          saved.delete(Number(body?.article_id))
          return reply({ ok: true })
        case 'POST /api/events':
        case 'POST /api/preferences/read-duration':
        case 'POST /api/traffic/page-view':
        case 'POST /api/traffic/funnel':
        case 'POST /api/s/funnel':
          return route.fulfill({ status: 204 })
        case 'GET /api/public/telemetry-config':
          return reply({ umami: { enabled: false }, rum: { enabled: false } })
        case 'GET /api/share/page-ci-share':
          return reply(sharedArticle)
        case 'GET /api/share/expired':
          return reply({ error: '分享链接已过期' }, 404)
      }

      const match = path.match(/^\/api\/articles\/(\d+)(?:\/(tags|capture-drafts|hide|shares))?$/)
      const article = articles.find(candidate => candidate.id === Number(match?.[1]))
      if (match && article) {
        if (method === 'GET') {
          switch (match[2]) {
            case undefined:
              return reply({ article, signals: { like: 0, dislike: 0, save: saved.has(article.id) ? 1 : 0 }, progress: progress.get(article.id) ?? null, children: [], hidden: hidden.has(article.id), fetched_link_urls: [] })
            case 'tags':
              return reply({ source: { feed_id: 1, title: feed.title }, manual: [], suggestions: [] })
            case 'capture-drafts':
              return reply({ drafts: [], fetched_link_urls: [] })
            case 'shares':
              return reply([])
          }
        }
        if (method === 'POST' && match[2] === 'hide') {
          hidden.add(article.id)
          return reply({ hidden: true, hidden_at: timestamp })
        }
      }
      const resetMatch = path.match(/^\/api\/progress\/([123])\/reset$/)
      if (resetMatch && method === 'POST') {
        progress.delete(Number(resetMatch[1]))
        return reply({})
      }
      const progressMatch = path.match(/^\/api\/progress\/([123])$/)
      if (progressMatch) {
        const id = Number(progressMatch[1])
        if (method === 'GET') return reply({ progress: progress.get(id) ?? null })
        if (method === 'POST') {
          const value = { article_id: id, ...body, updated_at: timestamp }
          progress.set(id, value)
          return reply(value)
        }
      }
      if (method === 'POST' && /^\/api\/reading-history\/article\/[123]$/.test(path)) {
        return route.fulfill({ status: 204 })
      }
      // Reader TOC defaults to "no TOC" so the article specs keep their existing
      // layout assertions. article-toc.spec.ts overrides this route to serve
      // entries and assert the rail itself.
      const tocMatch = path.match(/^\/api\/articles\/(\d+)\/toc$/)
      if (method === 'POST' && tocMatch) {
        return articles.some(article => article.id === Number(tocMatch[1]))
          ? reply({ state: 'none', reason: '页面验证固定返回无目录' })
          : reply({ error: '文章不存在' }, 404)
      }
      unexpected.push(key)
      return reply({ error: `Missing page CI fixture: ${key}` }, 500)
    })

    await use({
      requests,
      signIn: async () => {
        await context.addInitScript(currentUser => {
          localStorage.setItem('token', 'synthetic-page-ci-token')
          localStorage.setItem('user', JSON.stringify(currentUser))
        }, user)
      },
    })

    expect.soft(unexpected, 'Unexpected API or external network requests').toEqual([])
    expect.soft(pageErrors, 'Uncaught browser errors').toEqual([])
    if (testInfo.status !== testInfo.expectedStatus) {
      await testInfo.attach('api-requests', { body: JSON.stringify(requests, null, 2), contentType: 'application/json' })
    }
  }, { auto: true }],
})

export { expect } from '@playwright/test'
