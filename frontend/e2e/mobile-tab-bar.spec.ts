import type { Page } from '@playwright/test'
import { articles, expect, test } from './fixtures'

async function expectDocked(page: Page) {
  await expect.poll(() => page.locator('.mobile-tab-bar').evaluate(element => {
    const rect = element.getBoundingClientRect()
    return Math.abs(rect.bottom - window.innerHeight)
  })).toBeLessThanOrEqual(1)
  await expect(page.locator('.mobile-tab-bar')).toBeInViewport()
}

test('mobile tabs stay docked through pagination, bottom scroll, resize and list shrink', async ({ page, app }, testInfo) => {
  test.skip(testInfo.project.name === 'desktop-chrome', 'Phone navigation')
  await app.signIn()
  let count = 45
  await page.route('**/api/articles?*', route => {
    const url = new URL(route.request().url())
    const offset = Number(url.searchParams.get('offset') || 0)
    const limit = Number(url.searchParams.get('limit') || 20)
    return route.fulfill({ json: Array.from({ length: count }, (_, index) => ({
      ...articles[index % articles.length], id: index + 1,
    })).slice(offset, offset + limit) })
  })
  await page.route(/\/api\/articles\/\d+$/, route => route.fulfill({ json: {
    article: articles[0], signals: {}, children: [],
  } }))
  await page.goto('/articles')
  const cards = page.locator('[data-article-card]')
  await expect(cards).toHaveCount(20)
  await expectDocked(page)
  for (const expected of [40, 45]) {
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight))
    // WebKit may prefetch the next batch before the intermediate count is
    // observed. Wait for progress, then check the exact exhausted-list count.
    await expect.poll(() => cards.count()).toBeGreaterThanOrEqual(expected)
    await expectDocked(page)
  }
  await expect(cards).toHaveCount(45)
  for (const height of [650, 844, 500, 844]) {
    await page.setViewportSize({ width: 390, height })
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight))
    await expectDocked(page)
    await page.evaluate(() => window.scrollBy(0, -450))
    await expectDocked(page)
  }
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight))
  const footer = await page.locator('.workspace-list:not([hidden]) .version-footer').boundingBox()
  const tabs = await page.locator('.mobile-tab-bar').boundingBox()
  expect(footer!.y + footer!.height).toBeLessThanOrEqual(tabs!.y)
  // Refresh the real list while at its bottom, forcing scroll-position clamping.
  count = 3
  await page.evaluate(() => window.dispatchEvent(new Event('article-content-changed')))
  await expect(cards).toHaveCount(3)
  await expectDocked(page)
  await page.evaluate(() => window.scrollTo(0, 0))
  await expectDocked(page)
  await page.getByRole('button', { name: '更多', exact: true }).click()
  const sheet = page.getByRole('dialog', { name: '更多', exact: true })
  await expect(sheet).toBeVisible()
  expect(await sheet.evaluate(element => getComputedStyle(element).zIndex)).toBe('1201')
  await page.getByRole('button', { name: '关闭更多菜单' }).click()
  await expectDocked(page)
})

for (const reducedMotion of ['reduce', 'no-preference'] as const) {
  test(`mobile chrome only animates reading mode with motion=${reducedMotion}`, async ({ page, app }, testInfo) => {
    test.skip(testInfo.project.name === 'desktop-chrome', 'Phone navigation')
    await page.emulateMedia({ reducedMotion })
    await app.signIn()
    await page.goto('/articles')
    const tabs = page.locator('.mobile-tab-bar')
    await expect(tabs).toBeVisible()
    await expect(tabs).toHaveCSS('transition-duration', '0s')
    // Exercise the CSS contract directly: the phone reader currently unmounts
    // tabs, but chrome hiding must still work for any mounted navigation.
    await page.evaluate(() => document.body.classList.add('reading-mode-active'))
    await expect(tabs).toHaveCSS('transition-duration', reducedMotion === 'reduce' ? '0s' : '0.22s')
    await expect(tabs).toHaveCSS('pointer-events', 'none')
    await expect.poll(() => tabs.evaluate(element => element.getBoundingClientRect().top >= window.innerHeight)).toBe(true)
    await page.evaluate(() => document.body.classList.add('reading-chrome-visible'))
    await expectDocked(page)
    await expect(tabs).toHaveCSS('pointer-events', 'auto')
    await page.evaluate(() => document.body.classList.remove('reading-mode-active', 'reading-chrome-visible'))
    await expectDocked(page)
    await expect(tabs).toHaveCSS('transition-duration', '0s')
  })
}

test('returning from the phone reader restores docked tabs and clears reading mode', async ({ page, app }, testInfo) => {
  test.skip(testInfo.project.name === 'desktop-chrome', 'Phone navigation')
  await app.signIn()
  await page.goto('/articles/1')
  const reader = page.getByRole('main', { name: '文章阅读器' })
  await expect(reader.getByRole('heading', { name: articles[0].title })).toBeVisible()
  await expect(page.locator('.mobile-tab-bar')).toHaveCount(0)
  await reader.getByRole('button', { name: '更多操作' }).click()
  await page.getByRole('menuitem', { name: '阅读模式', exact: true }).click()
  await expect(page.locator('body')).toHaveClass(/reading-mode-active/)
  await page.getByRole('button', { name: '返回列表' }).click()
  await expect(page.locator('body')).not.toHaveClass(/reading-mode-active|reading-chrome-visible/)
  await expectDocked(page)
})

test('tablet and desktop keep their list scroller without mobile tabs', async ({ page, app }) => {
  await app.signIn()
  for (const width of [768, 1200]) {
    await page.setViewportSize({ width, height: 900 })
    await page.goto('/articles')
    await expect(page.locator('[data-article-card]')).toHaveCount(3)
    await expect(page.locator('.mobile-tab-bar')).toHaveCount(0)
    await expect(page.locator('.workspace-list:not([hidden])')).toHaveCSS('position', 'fixed')
    await expect(page.locator('.workspace-list:not([hidden])')).toHaveCSS('overflow-y', 'auto')
    await expect(page.getByRole('main', { name: '阅读概览' })).toBeVisible()
  }
})
