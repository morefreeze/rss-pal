import { articles, expect, test, user } from './fixtures'

async function noOverflow(page: import('@playwright/test').Page) {
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
}

test('zero-feed activation previews a sample and opens the first article without account interruption', async ({ page, app }, info) => {
  await app.signIn()
  await page.route('**/api/auth/me', route => route.fulfill({ json: { ...user, needs_password: true, needs_nickname: true } }))
  const feeds: { id: number; url: string; title: string; feed_type: string }[] = []
  let ready = false
  await page.route('**/api/feeds', route => route.fulfill({ json: feeds }))
  await page.route('**/api/feeds/batch', route => {
    const { feeds: entries } = route.request().postDataJSON() as { feeds: { url: string }[] }
    const results = entries.map(({ url }) => {
      const feed = { id: feeds.length + 1, url, title: '新订阅', feed_type: 'rss' }
      feeds.push(feed)
      return { status: 'success', feed }
    })
    return route.fulfill({ json: { results } })
  })
  await page.route('**/api/feeds/*/fetch', route => { ready = true; return route.fulfill({ json: { new_articles: 1 } }) })
  await page.route('**/api/articles?*', route => route.fulfill({ json: ready ? articles : [] }))
  await page.route('**/api/articles', route => route.fulfill({ json: ready ? articles : [] }))
  await page.goto('/articles')
  await expect(page.getByRole('heading', { name: '选一组你关心的来源，60 秒开始第一篇阅读' })).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(feeds).toHaveLength(0)
  await noOverflow(page)
  if (info.project.name === 'desktop-chrome') {
    const sample = page.getByRole('article', { name: '示例阅读预览' })
    await expect(sample).toBeVisible()
    await expect(page.getByRole('heading', { name: '选择一篇文章' })).toBeHidden()
    await sample.getByRole('button', { name: '原文摘录' }).click()
    await expect(sample.getByText(/Attention is, to some extent/)).toBeVisible()
  }
  await page.getByRole('button', { name: '确认订阅所选来源 (4)' }).click()
  await expect(page).toHaveURL(/\/articles\/1$/)
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByRole('main').getByRole('heading', { name: articles[0].title, exact: true })).toBeVisible()
  expect(feeds).toHaveLength(4)
  await noOverflow(page)
  await page.getByRole('button', { name: '返回列表', exact: true }).click()
  await expect(page.getByRole('heading', { name: '设置登录密码' })).toBeVisible()
  await page.getByRole('button', { name: '稍后设置' }).click()
  if (info.project.name === 'desktop-chrome') {
    await expect(page.getByRole('article', { name: '示例阅读预览' })).toHaveCount(0)
    await expect(page.getByRole('heading', { name: '选择一篇文章' })).toBeVisible()
  }
})

test('zero-feed slow fetch retains its status and actionable links without overflow', async ({ page, app }) => {
  await app.signIn()
  let id = 0
  await page.route('**/api/feeds', route => route.fulfill({ json: [] }))
  await page.route('**/api/feeds/batch', route => {
    const { feeds } = route.request().postDataJSON() as { feeds: { url: string }[] }
    return route.fulfill({ json: { results: feeds.map(feed => ({ status: 'success', feed: { ...feed, id: ++id } })) } })
  })
  await page.route('**/api/feeds/*/fetch', route => route.fulfill({ json: { new_articles: 0 } }))
  await page.route('**/api/articles?*', route => route.fulfill({ json: [] }))
  await page.route('**/api/articles', route => route.fulfill({ json: [] }))
  await page.goto('/articles')
  await page.getByRole('button', { name: '确认订阅所选来源 (4)' }).click()
  const status = page.getByText('已为你添加 4 个订阅，正在后台抓取首篇文章…')
  await expect(status).toBeVisible()
  await expect(page.getByRole('link', { name: '查看文章列表', exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: '去订阅管理添加其他源' })).toBeVisible()
  await noOverflow(page)
  await page.waitForTimeout(5500)
  await expect(status).toBeVisible()
})

test('feed management keeps adding and recommendations discoverable and opens the first subscription', async ({ page, app }) => {
  await app.signIn()
  const feed = { id: 1, title: '精选测试来源', url: 'https://source.example/feed.xml', feed_type: 'rss', is_active: true }
  let added = false
  await page.route('**/api/feeds', route => {
    if (route.request().method() === 'POST') { added = true; return route.fulfill({ json: feed }) }
    return route.fulfill({ json: added ? [feed] : [] })
  })
  await page.route('**/api/feed-catalog', route => route.fulfill({ json: [] }))
  await page.route('**/api/source-directory', route => route.fulfill({ json: { platforms: [], platform_count: 0, route_count: 0 } }))
  await page.route('**/api/feeds/preview*', route => route.fulfill({ json: { feed_title: feed.title, feed_type: 'rss', actual_url: feed.url, items: [{ title: articles[0].title, url: articles[0].url }] } }))
  await page.route('**/api/feeds/1/fetch', route => route.fulfill({ json: { new_articles: 1, feed_title: feed.title } }))
  await page.goto('/feeds')
  await expect(page.getByRole('heading', { name: '添加订阅', exact: true })).toBeInViewport()
  await expect(page.getByRole('link', { name: '浏览精选推荐' })).toBeInViewport()
  await noOverflow(page)
  await page.locator('#feed-source-url').fill(feed.url)
  await page.getByRole('button', { name: '预览', exact: true }).click()
  await expect(page.getByRole('button', { name: '确认订阅', exact: true })).toBeVisible()
  expect(added).toBe(false)
  await page.getByRole('button', { name: '确认订阅', exact: true }).click()
  await expect(page).toHaveURL(/\/articles\/1$/)
  await noOverflow(page)
})
