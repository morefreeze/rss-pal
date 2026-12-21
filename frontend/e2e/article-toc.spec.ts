import type { Locator } from '@playwright/test'

import { articles, expect, test } from './fixtures'

// Entries must use the server's canonical anchors: the fixture article renders
// article-section-001 (title), 002 (first heading), 003 (its paragraph)…
const entries = [
  { anchor: 'article-section-001', title: '浏览器验证正文', level: 1 },
  { anchor: 'article-section-002', title: '第 1 节', level: 1 },
  { anchor: 'article-section-004', title: '第 2 节', level: 2 },
]

// The touch projects only synthesise a click from a real tap: a mouse-only
// click sequence on an SVG-in-button control can arrive without any click event
// on WebKit. Tapping is also what the reader actually does on a phone.
const press = (locator: Locator, project: string) =>
  project === 'desktop-chrome' ? locator.click() : locator.tap()

// Desktop scrolls the document, the phone shell scrolls .workspace-reader.
// Scrolling whichever one owns the article keeps the test engine-agnostic.
const scrollReader = (page: import('@playwright/test').Page) => page.evaluate(() => {
  const shell = document.querySelector('.workspace-reader')
  if (shell instanceof HTMLElement && shell.scrollHeight > shell.clientHeight + 4) {
    shell.scrollBy(0, 600)
    return
  }
  window.scrollBy(0, 600)
})

// WebKit drops the click of a tap that lands while the page is still scrolling,
// exactly like a real iOS reader stopping a scroll. Wait for the reader to hold
// still before pressing anything.
const settleReader = (page: import('@playwright/test').Page) => page.evaluate(async () => {
  const shell = document.querySelector('.workspace-reader')
  const owner = shell instanceof HTMLElement && shell.scrollHeight > shell.clientHeight + 4 ? shell : null
  const read = () => (owner ? owner.scrollTop : window.scrollY)
  let last = read()
  let stable = 0
  for (let attempt = 0; attempt < 60; attempt += 1) {
    await new Promise(resolve => setTimeout(resolve, 100))
    const current = read()
    stable = Math.abs(current - last) < 1 ? stable + 1 : 0
    last = current
    if (stable >= 2) return
  }
})

test('reader TOC pops out while scrolling and jumps to a section', async ({ page, app }, testInfo) => {
  const mobile = testInfo.project.name !== 'desktop-chrome'
  await page.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 })
  await app.signIn()
  // Registered after the fixture's catch-all route, so it wins for this path.
  await page.route('**/api/articles/1/toc', route => route.fulfill({ json: { state: 'ready', entries } }))
  await page.goto('/articles/1')

  const project = testInfo.project.name
  const reader = page.getByRole('main', { name: '文章阅读器' })
  await expect(reader.getByRole('heading', { name: articles[0].title })).toBeVisible()

  // The rail only appears once the server has settled a TOC for the article.
  const strip = page.locator('.toc-rail-strip')
  const panel = page.locator('#article-toc-1')
  await expect(strip).toHaveAttribute('aria-label', '展开文章目录')
  await expect(strip).toBeVisible()
  // A closed panel is visibility:hidden, so it is out of the accessibility tree
  // and out of the tab order — role queries must not find it.
  await expect(panel).toHaveAttribute('data-open', 'false')
  await expect(panel).toBeHidden()
  await expect(page.getByRole('navigation', { name: '文章目录' })).toHaveCount(0)
  await expect(panel.getByRole('button')).toHaveCount(0)

  // Scrolling pops it out, and the redundant strip steps aside.
  await scrollReader(page)
  await expect(panel).toHaveAttribute('data-open', 'true')
  await expect(panel).toBeVisible()
  await expect(page.getByRole('navigation', { name: '文章目录' })).toBeVisible()
  await expect(panel.getByRole('button', { name: entries[1].title })).toBeVisible()
  await expect(strip).toBeHidden()

  // The panel must stay inside the viewport on both layouts.
  const box = (await panel.boundingBox())!
  expect(box.x).toBeGreaterThanOrEqual(0)
  expect(box.x + box.width).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
  expect(box.y + box.height).toBeLessThanOrEqual(page.viewportSize()!.height + 1)

  // Jumping highlights the target section and retracts the panel.
  await press(panel.getByRole('button', { name: entries[1].title }), project)
  await expect(reader.locator('#article-section-002')).toHaveClass(/article-anchor-highlight/)
  await expect(panel).toHaveAttribute('data-open', 'false')
  const target = (await reader.locator('#article-section-002').boundingBox())!
  expect(target.y).toBeGreaterThanOrEqual(0)
  expect(target.y).toBeLessThan(page.viewportSize()!.height)

  // "Always retracted" is per article: the pin retracts the panel and the next
  // scroll leaves it in. (Mount-time restoration of the stored choice is
  // covered by the unit tests, which cannot race the reader's progress pings the
  // way a browser navigation does.)
  await settleReader(page)
  await press(strip, project)
  await expect(panel).toHaveAttribute('data-open', 'true')
  await press(panel.getByRole('button', { name: '自动展开' }), project)
  await expect(panel).toHaveAttribute('data-open', 'false')
  await expect(panel.locator('.toc-rail-pin[aria-pressed="true"]')).toHaveText('已收起')
  expect(await page.evaluate(() => localStorage.getItem('rsspal:toc-collapsed:1'))).toBe('1')

  await scrollReader(page)
  await expect(panel).toHaveAttribute('data-open', 'false')
  await expect(strip).toBeVisible()
  // Still openable on demand. Dispatched rather than tapped: WebKit drops the
  // click of a tap that races a scroll, which says nothing about the component.
  await strip.dispatchEvent('click')
  await expect(panel).toHaveAttribute('data-open', 'true')
})
