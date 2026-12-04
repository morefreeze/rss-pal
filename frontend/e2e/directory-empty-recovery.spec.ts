import { test, expect } from './fixtures'

for (const existingFeed of [false, true]) {
  test(`empty clipping list distinguishes onboarding from a feed filter (existing feed: ${existingFeed})`, async ({ page, app }) => {
    await app.signIn()
    await page.route('**/api/feeds', route => route.fulfill({ json: existingFeed ? [{ id: 4, title: '网摘', feed_type: 'clip' }] : [] }))
    await page.route('**/api/clip?*', route => route.fulfill({ json: { items: [], total: 0 } }))
    await page.route('**/api/tags', route => route.fulfill({ json: [] }))
    await page.route('**/api/settings/shortcuts', route => route.fulfill({ json: { connections: 0 } }))
    await page.route('**/api/settings/bookmarklet-token', route => route.fulfill({ json: { token: 'test-token' } }))
    await page.goto('/articles?view=clip')
    const tools = page.getByRole('link', { name: '去配置收藏工具' })
    if (existingFeed) {
      await expect(page.getByText('当前筛选条件下暂无网摘')).toBeVisible()
      await expect(tools).toHaveCount(0)
    } else {
      await expect(tools).toBeVisible()
      await expect(tools).toHaveAttribute('href', '/settings#tools')
      await expect(page.getByRole('link', { name: '先去看看订阅文章' })).toHaveAttribute('href', '/articles')
    }
    await expect(page.getByRole('button', { name: '全部已读' })).toHaveCount(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    await page.screenshot({ path: test.info().outputPath('empty-clips.png') })
    if (!existingFeed) {
      await tools.click()
      await expect(page).toHaveURL(/\/settings#tools$/)
    }
  })
}

test('unavailable share offers main-site recovery without overflow', async ({ page }) => {
  await page.route('**/api/share/page-ci-share', route => route.fulfill({ status: 404, json: {} }))
  await page.goto('/share/page-ci-share')
  await expect(page.getByText('分享链接无效或已过期')).toBeVisible()
  await expect(page.getByRole('link', { name: '了解 RSS Pal' })).toHaveAttribute('href', 'https://rss.morefreeze.top/')
  await expect(page.getByRole('link', { name: '免费开始使用' })).toHaveAttribute('href', 'https://rss.morefreeze.top/register')
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await page.screenshot({ path: test.info().outputPath('invalid-share.png') })
})
