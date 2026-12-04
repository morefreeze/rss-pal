import { test, expect, articles } from './fixtures'

const suggestion = { url: 'https://author.example/feed.xml', title: '作者的独立博客', scope: 'author.example' }
async function mockClip(page: import('@playwright/test').Page, found = true) {
  await page.route('**/api/articles/1', route => route.fulfill({ json: { article: articles[0], from_bookmarklet: true, signals: {}, progress: null, children: [] } }))
  await page.route('**/api/articles/1/feed-suggestion', route => route.fulfill({ json: { suggestion: found ? suggestion : null } }))
}
test('clip subscription banner stays visible while scrolling and subscribes to the exact source', async ({ page, app }) => {
  await app.signIn()
  await mockClip(page)
  const writes: unknown[] = []
  await page.route('**/api/feeds', async route => {
    if (route.request().method() !== 'POST') return route.fallback()
    writes.push(route.request().postDataJSON())
    await route.fulfill({ status: 201, json: { id: 5, ...suggestion } })
  })
  await page.goto('/articles/1')
  const banner = page.getByRole('region', { name: '发现可订阅来源' })
  await expect(banner).toBeVisible()
  await expect(banner).toContainText(suggestion.title)
  await page.evaluate(() => window.scrollTo(0, 650))
  const button = banner.getByRole('button', { name: '一键订阅' })
  const box = (await button.boundingBox())!
  expect(box.y).toBeGreaterThanOrEqual(0)
  expect(box.y + box.height).toBeLessThan(page.viewportSize()!.height)
  const center = { x: box.x + box.width / 2, y: box.y + box.height / 2 }
  expect(await button.evaluate((element, point) => element.contains(document.elementFromPoint(point.x, point.y)), center)).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await page.screenshot({ path: test.info().outputPath('clip-feed-banner.png') })
  await button.click()
  await expect(banner).toBeHidden()
  expect(writes).toEqual([{ url: suggestion.url, feed_type: 'rss', expand_links: false, title: suggestion.title }])
  await expect(page).toHaveURL(/\/articles\/1$/)
})
test('clip banner can be dismissed and stays dismissed after reload', async ({ page, app }) => {
  await app.signIn(); await mockClip(page); await page.goto('/articles/1')
  await page.getByRole('button', { name: '关闭订阅提醒' }).click()
  await page.reload()
  await expect(page.getByRole('heading', { name: articles[0].title, exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: '发现可订阅来源' })).toBeHidden()
})
test('uncertain clip sources never show a subscription banner', async ({ page, app }) => {
  await app.signIn(); await mockClip(page, false); await page.goto('/articles/1')
  await expect(page.getByRole('heading', { name: articles[0].title, exact: true })).toBeVisible()
  await expect(page.getByRole('region', { name: '发现可订阅来源' })).toBeHidden()
})
test('reading mode retains a usable floating subscription banner', async ({ page, app }) => {
  await app.signIn(); await mockClip(page); await page.goto('/articles/1')
  await expect(page.getByRole('region', { name: '发现可订阅来源' })).toBeVisible()
  await page.keyboard.press('r')
  await expect(page.getByRole('button', { name: /退出阅读模式/ })).toBeVisible()
  await page.evaluate(() => window.scrollTo(0, 500))
  const button = page.getByRole('button', { name: '一键订阅' })
  const box = (await button.boundingBox())!
  expect(box.y).toBeGreaterThanOrEqual(0)
  expect(box.y + box.height).toBeLessThan(page.viewportSize()!.height)
  await page.getByRole('button', { name: '关闭订阅提醒' }).click()
  await expect(page.getByRole('region', { name: '发现可订阅来源' })).toBeHidden()
})
