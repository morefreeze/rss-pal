import type { Locator, Page } from '@playwright/test'

import { sharedArticle, expect, test } from './fixtures'

// The share page derives its outline from the frozen body, so every entry must
// use the id the renderer assigned: 001 is the `#` title, then each `##` block
// followed by its two paragraphs. That is why "第 2 节" is block 005, not 004.

const settle = (page: Page) => page.evaluate(async () => {
  // Two frames let the viewport measure settle before the dock state is read.
  await new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())))
})

const press = (locator: Locator, project: string) =>
  project === 'desktop-chrome' ? locator.click() : locator.tap()

test('docks the outline beside the reading column on a desktop viewport', async ({ page, app }, testInfo) => {
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto('/share/page-ci-share')
  await settle(page)

  const panel = page.locator('.public-reader-doc > .toc-rail-panel')
  await expect(panel).toHaveCount(1)
  await expect(panel).toHaveAttribute('data-docked', 'true')
  await expect(panel).toHaveAttribute('data-open', 'true')
  await expect(page.locator('.toc-rail-strip')).toBeHidden()

  const items = panel.locator('.toc-rail-item')
  await expect(items.first()).toHaveText('浏览器验证正文 1')
  await expect(items.nth(1)).toHaveText('第 1 节')
  await expect(items.nth(2)).toHaveText('第 2 节')
  expect(await items.count()).toBeGreaterThanOrEqual(17)

  // Docked means real layout, not an overlay: the panel sits to the right of the
  // article body and never on top of it.
  const body = (await page.locator('.public-reader-content').boundingBox())!
  const rail = (await panel.boundingBox())!
  expect(rail.x).toBeGreaterThanOrEqual(body.x + body.width)
  expect(rail.width).toBeGreaterThan(120)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)

  // A row jumps the reader to its block and pulses it, exactly like the in-app
  // reader rail does.
  const target = page.locator('#article-section-005')
  await items.nth(2).click()
  await expect(target).toHaveClass(/article-anchor-highlight/)
  await expect(items.nth(2)).toHaveAttribute('aria-current', 'location')
  await expect.poll(() => target.evaluate(node => node.getBoundingClientRect().top))
    .toBeLessThan(page.viewportSize()!.height)
  await page.screenshot({ path: testInfo.outputPath('share-toc-desktop.png') })

  // The public page is anonymous: it must never ask for a derivation.
  expect(app.requests.filter(request => request.path.endsWith('/toc'))).toEqual([])
})

test('keeps the phone drawer behind the right-edge strip', async ({ page, app }, testInfo) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/share/page-ci-share')
  await settle(page)

  const panel = page.locator('.toc-rail-panel')
  await expect(panel).toHaveAttribute('data-docked', 'false')
  await expect(panel).toHaveAttribute('data-open', 'false')

  const strip = page.getByRole('button', { name: '展开文章目录' })
  await expect(strip).toBeVisible()
  const stripBounds = (await strip.boundingBox())!
  expect(stripBounds.x + stripBounds.width).toBeGreaterThanOrEqual(388)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)

  // Auto-expand survives the share page: reading down through the body pops the
  // drawer out. The gesture wants >3s of uninterrupted sampling plus real
  // travel, and the body only starts measuring once its top passes the header,
  // so the attempt starts inside the article and is retried, not guessed at.
  await expect(async () => {
    await page.evaluate(async () => {
      window.scrollTo({ top: 950, behavior: 'instant' })
      for (let step = 0; step < 30; step += 1) {
        window.scrollBy({ top: 38, behavior: 'instant' })
        await new Promise<void>(resolve => setTimeout(resolve, 150))
      }
    })
    await expect(panel).toHaveAttribute('data-open', 'true', { timeout: 600 })
  }).toPass({ timeout: 25_000 })

  // The drawer must sit above the phone's bottom edge and clear of the prose.
  const drawer = (await panel.boundingBox())!
  expect(drawer.y + drawer.height).toBeLessThanOrEqual(844 - 12)
  expect(drawer.y).toBeGreaterThan(0)

  await panel.locator('.toc-rail-item').nth(2).click()
  await expect(page.locator('#article-section-005')).toHaveClass(/article-anchor-highlight/)
  await expect(panel).toHaveAttribute('data-open', 'false')

  await press(strip, testInfo.project.name)
  await expect(panel).toHaveAttribute('data-open', 'true')

  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('share-toc-phone.png') })

  expect(app.requests.filter(request => request.path.endsWith('/toc'))).toEqual([])
})

test('shows nothing when the shared body has too few headings', async ({ page }) => {
  await page.route('**/api/share/page-ci-share', route => route.fulfill({
    json: { ...sharedArticle, content: '# 只有标题\n\n一段正文，没有任何可跳转的小节。' },
  }))
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.goto('/share/page-ci-share')
  await expect(page.getByRole('heading', { name: '页面验证文章 1：在不同屏幕上阅读' })).toBeVisible()
  await expect(page.locator('.toc-rail-panel')).toHaveCount(0)
  await expect(page.locator('.toc-rail-strip')).toHaveCount(0)
})
