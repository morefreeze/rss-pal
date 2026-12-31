import { mkdirSync } from 'node:fs'
import { articles, expect, test, user } from './fixtures'

const output = '/tmp/rss-p2-public-packs'
const urls = ['https://openai.com/news/rss.xml', 'https://lilianweng.github.io/index.xml', 'https://github.blog/feed/', 'https://www.qbitai.com/feed']
test.beforeEach(async ({ page }) => {
  await page.route('**/api/feed-catalog', route => route.fulfill({ json: [] }))
  await page.route('**/api/source-directory', route => route.fulfill({ json: { platforms: [], platform_count: 0, route_count: 0 } }))
})
async function noOverflow(page: import('@playwright/test').Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true)
}

test('public pack index, details, copied link, and recovery fit desktop and mobile', async ({ page, isMobile, app }, info) => {
  if (isMobile) await page.setViewportSize({ width: 390, height: 844 })
  await page.addInitScript(() => { Object.defineProperty(navigator, 'clipboard', { value: { writeText: async (value: string) => { (window as unknown as { copiedPack: string }).copiedPack = value } } }) })
  await page.goto('/packs')
  await expect(page).toHaveTitle('精选订阅合集 - RSS Pal')
  await expect(page.getByRole('button', { name: '一键订阅这组源', exact: true })).toHaveCount(6)
  await noOverflow(page)
  mkdirSync(output, { recursive: true })
  if (info.project.name === 'desktop-chrome') await page.screenshot({ path: `${output}/packs-index-desktop.png`, fullPage: true })
  await page.getByRole('article').filter({ has: page.getByRole('heading', { name: 'AI 与工程前沿' }) }).getByRole('link', { name: /查看详情/ }).click()
  await expect(page).toHaveURL(/\/packs\/engineering$/)
  await expect(page).toHaveTitle('AI 与工程前沿 - RSS Pal')
  await expect(page.getByRole('heading', { name: '4 个精选源' })).toBeVisible()
  for (const name of ['OpenAI News', 'Lil’Log', 'The GitHub Blog', '量子位']) await expect(page.getByText(name, { exact: true })).toBeVisible()
  await noOverflow(page)
  if (info.project.name === 'desktop-chrome') await page.screenshot({ path: `${output}/pack-detail-desktop.png`, fullPage: true })
  if (info.project.name === 'mobile-safari') await page.screenshot({ path: `${output}/pack-detail-mobile.png`, fullPage: true })
  await page.getByRole('button', { name: '复制合集链接' }).click()
  await expect(page.getByText('合集链接已复制')).toBeVisible()
  expect(await page.evaluate(() => (window as unknown as { copiedPack: string }).copiedPack)).toBe('https://rss.morefreeze.top/packs/engineering')
  for (const path of ['/packs/unknown', '/packs/a/b']) {
    await page.goto(path)
    await expect(page.getByRole('heading', { name: '未找到这个订阅合集' })).toBeVisible()
    await expect(page.getByRole('link', { name: '浏览精选合集', exact: true })).toHaveAttribute('href', '/packs')
    await noOverflow(page)
  }
  const events = app.requests.filter(request => request.path === '/api/traffic/funnel')
  expect(events.some(request => (request.body as { step: string; entry: string }).step === 'public_view' && (request.body as { entry: string }).entry === 'landing')).toBe(true)
  expect(JSON.stringify(events.map(event => event.body))).not.toContain('engineering')
})

test('logged-out CTA keeps pack intent through registration and password login, then auto-imports once', async ({ page, app }) => {
  const feeds: { id: number; title: string; url: string; feed_type: string }[] = []
  await page.route('**/api/auth/registration-config', route => route.fulfill({ json: { available: false } }))
  await page.route('**/api/feeds', route => route.fulfill({ json: feeds }))
  await page.route('**/api/feeds/batch', route => {
    const { feeds: entries } = route.request().postDataJSON() as { feeds: { url: string }[] }
    const results = entries.map(({ url }) => {
      const feed = { id: feeds.length + 1, title: '合集测试源', url, feed_type: 'rss' }
      feeds.push(feed)
      return { status: 'success', feed }
    })
    return route.fulfill({ json: { results } })
  })
  await page.route('**/api/feeds/*/fetch', route => route.fulfill({ json: { new_articles: 0 } }))
  await page.goto('/packs/engineering')
  await page.getByRole('button', { name: '一键订阅这组源（4 个来源）' }).click()
  await expect(page).toHaveURL(/\/register\?intent=pack&pack=engineering$/)
  await page.getByRole('link', { name: '已有账号？登录' }).click()
  await expect(page).toHaveURL(/\/login\?intent=pack&pack=engineering$/)
  await page.getByPlaceholder('用户名或邮箱').fill(user.username)
  await page.getByPlaceholder('密码', { exact: true }).fill('page-ci-password')
  await page.getByRole('button', { name: '登录', exact: true }).click()
  await expect(page).toHaveURL(/\/articles\/1$/)
  expect(feeds.map(feed => feed.url)).toEqual(urls)
  await expect(page.getByRole('main').getByRole('heading', { name: articles[0].title, exact: true })).toBeVisible()
  const steps = app.requests.filter(request => request.path === '/api/traffic/funnel').map(request => (request.body as { step: string }).step)
  expect(steps).toContain('cta_click')
  expect(steps.filter(step => step === 'first_subscribe')).toHaveLength(1)
  await noOverflow(page)
})

test('logged-in import skips existing sources and leaves an actionable summary when no article is ready', async ({ page, app }) => {
  await app.signIn()
  const feeds = [{ id: 1, title: 'Existing GitHub', url: 'https://github.blog/feed', feed_type: 'rss' }]
  let posts = 0
  await page.route('**/api/feeds', route => route.fulfill({ json: feeds }))
  await page.route('**/api/feeds/batch', route => {
    posts++
    const { feeds: entries } = route.request().postDataJSON() as { feeds: { url: string }[] }
    const results = entries.map(({ url }) => {
      const feed = { id: feeds.length + 1, title: 'New feed', url, feed_type: 'rss' }
      feeds.push(feed)
      return { status: 'success', feed }
    })
    return route.fulfill({ json: { results } })
  })
  await page.route('**/api/feeds/*/fetch', route => route.fulfill({ json: { new_articles: 0 } }))
  await page.route('**/api/articles?*', route => route.fulfill({ json: [] }))
  await page.goto('/packs/engineering')
  await expect(page.getByRole('link', { name: '返回阅读台 →' })).toBeVisible()
  const subscribe = page.getByRole('button', { name: '一键订阅这组源（4 个来源）' })
  await subscribe.click()
  await expect(page.getByText('已订阅「AI 与工程前沿」中的 3 个来源，跳过 1 个已订阅来源')).toBeVisible()
  await expect(page.getByRole('link', { name: '进入阅读台 →' })).toHaveAttribute('href', '/articles')
  await subscribe.click()
  await expect(page.getByText('这组来源你已全部订阅')).toBeVisible()
  expect(posts).toBe(1)
  await noOverflow(page)
})

test('post-auth feed page consumes pack once and keeps a success banner when fetching is pending', async ({ page, app }) => {
  await app.signIn()
  const feeds: { id: number; title: string; url: string; feed_type: string }[] = []
  await page.route('**/api/feeds', route => route.fulfill({ json: feeds }))
  await page.route('**/api/feeds/batch', route => {
    const { feeds: entries } = route.request().postDataJSON() as { feeds: { url: string }[] }
    const results = entries.map(({ url }) => {
      const feed = { id: feeds.length + 1, title: '合集测试源', url, feed_type: 'rss' }
      feeds.push(feed)
      return { status: 'success', feed }
    })
    return route.fulfill({ json: { results } })
  })
  await page.route('**/api/feeds/*/fetch', route => route.fulfill({ json: { new_articles: 0 } }))
  await page.route('**/api/articles?*', route => route.fulfill({ json: [] }))
  await page.goto('/feeds?pack=engineering')
  await expect(page).toHaveURL(/\/feeds$/)
  await expect(page.getByText('已订阅「AI 与工程前沿」中的 4 个来源，跳过 0 个已订阅来源')).toBeVisible()
  expect(feeds).toHaveLength(4)
  await page.reload()
  await expect(page.getByRole('heading', { name: '订阅管理' })).toBeVisible()
  expect(feeds).toHaveLength(4)
  await noOverflow(page)
})

test('same-route pack navigation cancels the batch and restores the subscribe button', async ({ page, app }) => {
  await app.signIn()
  const feeds: { id: number; title: string; url: string; feed_type: string }[] = []
  let posts = 0
  let release!: () => void
  const deferred = new Promise<void>(resolve => { release = resolve })
  await page.route('**/api/feeds', route => route.fulfill({ json: feeds }))
  await page.route('**/api/feeds/batch', async route => {
    posts++
    if (posts === 1) await deferred
    const { feeds: entries } = route.request().postDataJSON() as { feeds: { url: string }[] }
    const results = entries.map(({ url }) => {
      const feed = { id: feeds.length + 1, title: '合集测试源', url, feed_type: 'rss' }
      feeds.push(feed)
      return { status: 'success', feed }
    })
    return route.fulfill({ json: { results } })
  })
  await page.route('**/api/feeds/*/fetch', route => route.fulfill({ json: { new_articles: 0 } }))
  await page.route('**/api/articles?*', route => route.fulfill({ json: [] }))
  await page.goto('/packs')
  const card = page.getByRole('article').filter({ has: page.getByRole('heading', { name: 'AI 与工程前沿' }) })
  const subscribe = card.getByRole('button')
  await subscribe.click()
  await expect.poll(() => posts).toBe(1)
  await page.getByRole('link', { name: '精选订阅合集', exact: true }).click()
  release()
  await expect(subscribe).toBeEnabled()
  await expect(subscribe).toHaveText('一键订阅这组源')
  await expect(card.getByRole('status', { includeHidden: true })).toBeEmpty()
  expect(posts).toBe(1)
  await subscribe.click()
  await expect(card.getByText('这组来源你已全部订阅')).toBeVisible()
  expect(posts).toBe(1)
  expect(feeds).toHaveLength(4)
  await noOverflow(page)
})

test('partial post-auth import retains counts and working retry/read links despite an available article', async ({ page, app }) => {
  await app.signIn()
  const feeds: { id: number; title: string; url: string; feed_type: string }[] = []
  let posts = 0
  await page.route('**/api/feeds', route => route.fulfill({ json: feeds }))
  await page.route('**/api/feeds/batch', route => {
    posts++
    const { feeds: entries } = route.request().postDataJSON() as { feeds: { url: string }[] }
    const results = entries.map(({ url }) => {
      if (url === urls[1]) return { status: 'failed', reason: 'temporarily unavailable' }
      const feed = { id: feeds.length + 1, title: '合集测试源', url, feed_type: 'rss' }
      feeds.push(feed)
      return { status: 'success', feed }
    })
    return route.fulfill({ json: { results } })
  })
  await page.route('**/api/feeds/*/fetch', route => route.fulfill({ json: { new_articles: 0 } }))
  await page.goto('/feeds?pack=engineering')
  const banner = page.getByRole('status').filter({ hasText: '1 个来源暂未成功' })
  await expect(banner).toBeVisible()
  await expect(banner).toContainText('已订阅「AI 与工程前沿」中的 3 个来源，跳过 0 个已订阅来源；1 个来源暂未成功，请重试。')
  await expect(page).toHaveURL(/\/feeds$/)
  expect(posts).toBe(1)
  expect(feeds).toHaveLength(3)
  const retry = banner.getByRole('link', { name: '重试这个合集' })
  const read = banner.getByRole('link', { name: '进入阅读台 →' })
  await expect(retry).toHaveAttribute('href', '/packs/engineering')
  await expect(read).toHaveAttribute('href', '/articles/1')
  await noOverflow(page)
  await read.click()
  await expect(page).toHaveURL(/\/articles\/1$/)
  await page.goBack()
  // Revisiting the already-consumed feed URL must not start another import.
  await expect(page).toHaveURL(/\/feeds$/)
  expect(posts).toBe(1)
})
