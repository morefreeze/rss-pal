import type { Locator, Page } from '@playwright/test'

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

// The Linux WebKit driver hit-tests the fixed edge rail correctly but drops
// the synthesized touch activation there. Exercise its native button click;
// Chromium covers real taps, and the touch-release fallback has its own test.
const openRail = (strip: Locator, project: string) =>
  project === 'mobile-safari' && process.platform === 'linux' ? strip.click() : press(strip, project)

// Desktop scrolls the document, the phone shell scrolls .workspace-reader.
// Scrolling whichever one owns the article keeps the test engine-agnostic.
const scrollReader = (page: Page, distance = 600) => page.evaluate(async (dy) => {
  const shell = document.querySelector('.workspace-reader')
  const owner = shell instanceof HTMLElement && shell.scrollHeight > shell.clientHeight + 4 ? shell : window
  const top = () => owner instanceof HTMLElement ? owner.scrollTop : owner.scrollY
  const before = top()
  owner.scrollBy({ top: dy, behavior: 'instant' })
  // Let the native scroll event and the TOC's rAF sampler both run before we
  // check that the panel did not open.
  await new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())))
  return top() - before
}, distance)

// WebKit drops the click of a tap that lands while the page is still scrolling,
// exactly like a real iOS reader stopping a scroll. Wait for the reader to hold
// still before pressing anything.
const settleReader = (page: Page) => page.evaluate(async () => {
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
    if (stable >= 4) return
  }
})

test('reader TOC pops out while scrolling and jumps to a section', async ({ page, app }, testInfo) => {
  const mobile = testInfo.project.name !== 'desktop-chrome'
  await app.signIn()
  if (mobile) {
    await page.route('**/api/articles?*', route => route.fulfill({ json: [{
      ...articles[0], media_type: 'audio/wav',
      media_url: 'data:audio/wav;base64,UklGRiQAAABXQVZFZm10IBAAAAABAAEAQB8AAEAfAAABAAgAZGF0YQAAAAA=',
    }] }))
    await page.route('**/api/articles/1/playback', route => route.fulfill({ json: { position_seconds: 0, is_completed: false } }))
    await page.goto('/articles')
    await press(page.getByRole('button', { name: '播放', exact: true }), testInfo.project.name)
    await expect(page.getByRole('region', { name: 'Podcast player' })).toBeVisible()
  }
  // Keep the horizontal overflow check representative of a real article.
  await page.route('**/api/articles/1', route => route.fulfill({ json: {
    article: { ...articles[0], content: `${articles[0].content}\n\n- \`${'long_inline_identifier_'.repeat(12)}\`` },
    signals: {}, children: [],
  } }))
  // Registered after the fixture's catch-all route, so it wins for this path.
  await page.route('**/api/articles/1/toc', route => route.fulfill({ json: { state: 'ready', entries } }))
  if (mobile) await press(page.locator('.workspace-list a[href="/articles/1"]').first(), testInfo.project.name)
  else await page.goto('/articles/1')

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
  if (mobile) {
    const viewport = page.viewportSize()!
    expect(box.width / viewport.width).toBeLessThanOrEqual(0.72)
    expect(box.x + box.width).toBeCloseTo(viewport.width, 0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(viewport.width)
    // Dedicated phone readers intentionally unmount tabs; the real player
    // stays mounted, and --bottom-chrome reflects the current shell.
    await expect(page.locator('.mobile-tab-bar')).toHaveCount(0)
    const player = (await page.getByRole('region', { name: 'Podcast player' }).boundingBox())!
    const backToTop = page.getByRole('button', { name: '回到顶部' })
    await expect(backToTop).toBeVisible()
    const fab = (await backToTop.boundingBox())!
    expect(box.y + box.height).toBeLessThan(fab.y)
    expect(box.y + box.height).toBeLessThan(player.y)
    const leftStillInteractive = await page.evaluate(({ x, y, height }) => {
      const point = document.elementFromPoint(x / 2, y + height / 2)
      return !!point?.closest('.article-reader') && !point.closest('.toc-rail-panel')
    }, box)
    expect(leftStillInteractive).toBe(true)
    await testInfo.attach('toc-mobile-bounds', {
      body: JSON.stringify({ box, viewport, fab, player }), contentType: 'application/json',
    })
    await testInfo.attach('toc-mobile-open', { body: await page.screenshot(), contentType: 'image/png' })
  }

  if (mobile) {
    await settleReader(page)
    const outside = await page.evaluate(({ x, y, height }) => {
      const pointX = Math.round(x / 2)
      for (let pointY = Math.round(y + 4); pointY < y + height - 4; pointY += 8) {
        const target = document.elementFromPoint(pointX, pointY)
        if (target?.closest('.article-reader') && !target.closest('a, button, [role=button]')) {
          return { x: pointX, y: pointY }
        }
      }
      return null
    }, box)
    expect(outside).not.toBeNull()
    await page.touchscreen.tap(outside!.x, outside!.y)
    await expect(panel).toBeHidden()
    await openRail(strip, project)
    await expect(panel).toBeVisible()
  }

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
  await expect(panel).toHaveAttribute('data-open', 'false')
  await openRail(strip, project)
  await expect(panel).toHaveAttribute('data-open', 'true')
  await press(panel.getByRole('button', { name: '本篇一直收起' }), project)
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
  if (mobile) {
    await page.setViewportSize({ width: 375, height: page.viewportSize()!.height })
    const narrowBox = (await panel.boundingBox())!
    expect(narrowBox.width).toBeLessThanOrEqual(375 * 0.72)
    expect(narrowBox.x + narrowBox.width).toBeCloseTo(375, 0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(375)
  }
})

test('reader settings can disable TOC auto-open across articles and reloads', async ({ page, app }, testInfo) => {
  const project = testInfo.project.name
  await app.signIn()
  await page.route('**/api/articles/1', route => route.fulfill({ json: {
    article: { ...articles[0], summary_detailed: `- \`${'long_inline_identifier_'.repeat(12)}\`` },
    signals: {}, children: [],
  } }))
  await page.route(/\/api\/articles\/[12]\/toc$/, route => route.fulfill({ json: { state: 'ready', entries } }))
  await page.goto('/articles/1')
  await press(page.getByRole('button', { name: '更多操作' }), project)
  await press(page.getByRole('menuitem', { name: '阅读模式', exact: true }), project)
  await expect(page.getByRole('button', { name: /退出阅读模式/ })).toBeVisible()
  if (project !== 'desktop-chrome') {
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(page.viewportSize()!.width)
  }
  await press(page.getByRole('button', { name: '阅读设置' }), project)
  const setting = page.getByRole('checkbox', { name: '滚动时自动展开目录' })
  await expect(setting).toBeChecked()
  if (project !== 'desktop-chrome') {
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(page.viewportSize()!.width)
    await expect(setting).toBeInViewport()
  }
  await press(setting, project)
  await expect(setting).not.toBeChecked()

  await page.goto('/articles/2')
  const strip = page.getByRole('button', { name: '展开文章目录' })
  const panel = page.locator('#article-toc-2')
  for (const reload of [false, true]) {
    if (reload) await page.reload()
    await expect(strip).toBeVisible()
    expect(await scrollReader(page, 620)).toBeGreaterThan(0)
    await expect(panel).toBeHidden()
    expect(await scrollReader(page, -300)).toBeLessThan(0)
    await settleReader(page)
    await expect(panel).toBeHidden()
    await openRail(strip, project)
    await expect(panel).toBeVisible()
    await expect(panel.getByText('滚动自动展开已关闭')).toBeVisible()
    if (reload) {
      await press(panel.getByRole('button', { name: '关闭目录' }), project)
      await expect(panel).toBeHidden()
      await openRail(strip, project)
    }
    await press(panel.getByRole('button', { name: entries[1].title }), project)
    await expect(page.locator('#article-section-002')).toHaveClass(/article-anchor-highlight/)
    await settleReader(page)
    await expect(panel).toBeHidden()
  }
})
