import { expect, test } from './fixtures'

for (const count of [0, 1, 123]) {
  test(`desktop sidebar fits with ${count} unread articles`, async ({ page, app }, info) => {
    test.skip(!!info.project.use.isMobile)
    await app.signIn()
    await page.route('**/api/articles/unread-count', route => route.fulfill({ json: { count } }))
    await page.goto('/articles')
    const nav = page.getByRole('navigation', { name: '主导航' })
    const link = nav.getByRole('link', { name: count ? `文章，${count} 篇未读` : '文章', exact: true })
    const badge = link.locator('.unread-badge')
    await expect(link).toBeVisible()
    if (count) await expect(badge).toHaveText(count > 99 ? '99+' : String(count))
    await page.getByRole('button', { name: '收起侧栏' }).click()
    await expect(link).toBeVisible()
    await expect(badge).toHaveCount(count ? 1 : 0)
    if (count) {
      await expect(badge).toHaveCSS('font-size', '0px')
      const dot = (await badge.boundingBox())!
      const icon = (await link.locator('svg').boundingBox())!
      expect(dot.width).toBe(6)
      expect(dot.y + dot.height).toBeLessThanOrEqual(icon.y)
    }
    const overflow = () => nav.evaluate(el => el.scrollWidth - el.clientWidth)
    expect(await overflow()).toBe(0)
    await page.getByRole('button', { name: '展开侧栏' }).click()
    if (count) await expect(badge).toHaveCSS('font-size', '11px')
    await page.getByRole('button', { name: '收起侧栏' }).click()
    await page.setViewportSize({ width: 1440, height: 320 })
    await expect.poll(() => nav.evaluate(el => el.scrollHeight - el.clientHeight)).toBeGreaterThan(0)
    expect(await overflow()).toBe(0)
  })
}
