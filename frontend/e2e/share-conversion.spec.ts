import { expect, test } from './fixtures'

for (const hasSummary of [true, false]) {
  test(`share conversion card fits the viewport ${hasSummary ? 'after the summary' : 'after the heading'}`, async ({ page }) => {
    if (!hasSummary) {
      await page.route('**/api/share/page-ci-share', async route => {
        await route.fulfill({ json: {
          title: '无摘要分享', url: 'javascript:alert(1)', content: '# 原文正文\n\n阅读内容。',
          snapshotted_at: '2026-12-03T00:00:00Z',
        } })
      })
    }
    await page.goto('/share/page-ci-share')
    const card = page.getByRole('complementary', { name: '用 RSS Pal 阅读' })
    await expect(card).toBeVisible()
    expect(await card.evaluate(element => element.previousElementSibling?.className)).toContain(
      hasSummary ? 'public-reader-summary' : 'public-reader-heading',
    )
    expect(await card.evaluate(element => element.nextElementSibling?.className)).toContain('public-reader-content')
    const primary = card.getByRole('link', { name: hasSummary ? '免费订阅此来源' : '免费使用 RSS Pal', exact: true })
    const login = card.getByRole('link', { name: '已有账号？登录' })
    const registerURL = new URL((await primary.getAttribute('href'))!)
    expect(registerURL.origin + registerURL.pathname).toBe('https://rss.morefreeze.top/register')
    expect(await login.getAttribute('href')).toBe(registerURL.href.replace('/register?', '/login?'))
    await card.scrollIntoViewIfNeeded()
    const bounds = await card.boundingBox()
    expect(bounds).not.toBeNull()
    expect(bounds!.x).toBeGreaterThanOrEqual(0)
    expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
    await primary.focus()
    await expect(primary).toBeFocused()
  })
}
