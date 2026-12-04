import type { Page } from '@playwright/test'
import { articles, expect, test, user } from './fixtures'

async function expectDocked(page: Page) {
  await expect.poll(() => page.locator('.mobile-tab-bar').evaluate(element => {
    const rect = element.getBoundingClientRect()
    return Math.abs(rect.bottom - window.innerHeight)
  })).toBeLessThanOrEqual(1)
  await expect(page.locator('.mobile-tab-bar')).toBeInViewport()
}

async function scrollList(page: Page, bottom = true) {
  await page.locator('.workspace-list:not([hidden])').evaluate((element, end) => {
    element.scrollTo(0, end ? element.scrollHeight : Math.max(0, element.scrollTop - 450))
  }, bottom)
}

async function expectShell(page: Page) {
  await expect(page.locator('html')).toHaveClass(/mobile-shell-active/)
  await expect(page.locator('body')).toHaveClass(/mobile-shell-active/)
  await expect(page.locator('.mobile-tab-bar')).toHaveCSS('position', 'relative')
  await page.evaluate(() => window.scrollTo(0, 1000))
  expect(await page.evaluate(() => [window.scrollY, document.documentElement.scrollTop, document.body.scrollTop])).toEqual([0, 0, 0])
  await expectDocked(page)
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
  await page.route(/\/api\/articles\/\d+$/, route => {
    const id = Number(new URL(route.request().url()).pathname.split('/').pop())
    return route.fulfill({ json: { article: { ...articles[(id - 1) % 3], id }, signals: {}, children: [] } })
  })
  await page.goto('/articles')
  const cards = page.locator('[data-article-card]')
  await expect(cards).toHaveCount(20)
  await expectShell(page)
  const headerBox = (await page.locator('.workspace-mobile-header').boundingBox())!
  const listBox = (await page.locator('.workspace-list:not([hidden])').boundingBox())!
  const navBox = (await page.locator('.mobile-tab-bar').boundingBox())!
  expect(Math.abs(listBox.y - (headerBox.y + headerBox.height))).toBeLessThanOrEqual(1)
  expect(Math.abs(listBox.y + listBox.height - navBox.y)).toBeLessThanOrEqual(1)
  await expectDocked(page)
  for (const expected of [40, 45]) {
    await scrollList(page)
    // WebKit may prefetch the next batch before the intermediate count is
    // observed. Wait for progress, then check the exact exhausted-list count.
    await expect.poll(() => cards.count()).toBeGreaterThanOrEqual(expected)
    await expectDocked(page)
  }
  await expect(cards).toHaveCount(45)
  const list = page.locator('.workspace-list:not([hidden])')
  await expect.poll(() => list.evaluate(element => element.scrollTop)).toBeGreaterThan(0)
  for (const height of [650, 844, 500, 844]) {
    await page.setViewportSize({ width: 390, height })
    await scrollList(page)
    await expectDocked(page)
    await scrollList(page, false)
    await expectDocked(page)
  }
  // Emulate a nonzero top safe-area contribution to the body's border box.
  await page.evaluate(() => { document.body.style.paddingTop = '44px' })
  await expectShell(page)
  await page.evaluate(() => { document.body.style.removeProperty('padding-top') })
  await scrollList(page)
  const footer = await page.locator('.workspace-list:not([hidden]) .version-footer').boundingBox()
  const tabs = await page.locator('.mobile-tab-bar').boundingBox()
  expect(footer!.y + footer!.height).toBeLessThanOrEqual(tabs!.y)
  expect(Math.abs(tabs!.y - footer!.y - footer!.height - 16)).toBeLessThanOrEqual(1)
  await testInfo.attach('phone-list-bottom', { body: await page.screenshot(), contentType: 'image/png' })
  const lastCard = (await cards.last().boundingBox())!
  expect(lastCard.y).toBeGreaterThanOrEqual((await list.boundingBox())!.y)
  expect(lastCard.y + lastCard.height).toBeLessThanOrEqual(tabs!.y)
  await expectShell(page)

  // Window scrolling belongs only to the reader; returning preserves the
  // mounted list's own position, including across responsive breakpoints.
  await list.evaluate(element => element.scrollTo(0, 250))
  const opener = list.locator('a[href="/articles/3"]').first()
  await opener.scrollIntoViewIfNeeded()
  const savedScroll = await list.evaluate(element => element.scrollTop)
  expect(savedScroll).toBeGreaterThan(0)
  await opener.click()
  await expect(page.getByRole('main', { name: '文章阅读器' })).toBeVisible()
  await expect(page.locator('html')).not.toHaveClass(/mobile-shell-active/)
  await expect(page.locator('body')).not.toHaveClass(/mobile-shell-active/)
  await expect(page.locator('.mobile-tab-bar')).toHaveCount(0)
  await page.evaluate(() => window.scrollTo(0, 500))
  await expect.poll(() => page.evaluate(() => window.scrollY)).toBeGreaterThan(0)
  await page.getByRole('button', { name: '返回列表' }).click()
  await expectShell(page)
  await expect.poll(() => list.evaluate(element => element.scrollTop)).toBeCloseTo(savedScroll, 0)
  for (const width of [768, 1200, 390]) {
    await page.setViewportSize({ width, height: 844 })
    if (width >= 768) {
      await expect(page.locator('html')).not.toHaveClass(/mobile-shell-active/)
      await expect(page.locator('.mobile-tab-bar')).toHaveCount(0)
    } else await expectShell(page)
    await expect.poll(() => list.evaluate(element => element.scrollTop)).toBeCloseTo(savedScroll, 0)
  }
  await page.getByRole('button', { name: '导航与筛选' }).click()
  await expect(page.getByRole('dialog', { name: '导航与阅读范围' })).toBeVisible()
  await expectShell(page)
  await page.getByRole('button', { name: '关闭导航' }).click()
  await expectShell(page)
  await scrollList(page)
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

  await page.route('**/api/feeds', route => route.fulfill({ json: Array.from({ length: 25 }, (_, index) => ({
    id: index + 1, title: `测试订阅 ${index + 1}`, url: `https://source.example/feed-${index}.xml`,
    feed_type: 'rss', is_active: true, owner_id: 1, article_count: 3, unread_count: 3,
  })) }))
  await page.route('**/api/feed-catalog', route => route.fulfill({ json: [] }))
  await page.route('**/api/source-directory', route => route.fulfill({ json: { platforms: [], platform_count: 0, route_count: 0 } }))
  await page.getByRole('button', { name: '更多', exact: true }).click()
  await page.getByRole('button', { name: '订阅管理', exact: true }).click()
  await expect(page).toHaveURL(/\/feeds$/)
  await expect(page.getByText('测试订阅 25', { exact: true })).toBeVisible()
  await expectShell(page)
  const utility = page.locator('.workspace-utility .workspace-reader')
  await utility.evaluate(element => element.scrollTo(0, element.scrollHeight))
  await expect.poll(() => utility.evaluate(element => element.scrollTop)).toBeGreaterThan(0)
  await expectShell(page)
  await page.locator('.mobile-tab-bar').getByRole('link', { name: /文章/ }).click()
  await expectShell(page)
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

test('tablet and desktop reader return preserves scrolling but scope selection resets it', async ({ page, app }) => {
  await app.signIn()
  const rows = Array.from({ length: 20 }, (_, index) => ({ ...articles[index % 3], id: index + 1 }))
  await page.route('**/api/clip?*', route => route.fulfill({ json: { items: rows, total: rows.length } }))
  for (const width of [900, 1440]) {
    await page.setViewportSize({ width, height: 900 })
    await page.goto('/clip')
    const list = page.locator('.workspace-list:not([hidden])')
    await expect(list.locator('[data-article-card]')).toHaveCount(20)
    const opener = list.locator('a[href="/articles/3"]').first()
    await opener.evaluate(element => element.scrollIntoView({ block: 'start' }))
    const savedScroll = await list.evaluate(element => element.scrollTop)
    expect(savedScroll).toBeGreaterThan(0)
    await opener.click()
    await expect(page.getByRole('main', { name: '文章阅读器' })).toBeVisible()
    await page.getByRole('button', { name: '返回列表' }).click()
    await expect(page).toHaveURL(/\/clip$/)
    await expect.poll(async () => Math.abs(await list.evaluate(element => element.scrollTop) - savedScroll)).toBeLessThanOrEqual(1)

    await opener.click()
    await expect(page.getByRole('main', { name: '文章阅读器' })).toBeVisible()
    await expect.poll(() => list.evaluate(element => element.scrollTop)).toBeGreaterThan(0)
    if (width < 1200) await page.getByRole('button', { name: '导航与筛选' }).click()
    // Re-select the same scope: no fetch/loading collapse can accidentally
    // reset the list and hide the race between navigation and scroll events.
    await page.locator('.workspace-scopes').getByRole('button', { name: '全部', exact: true }).click()
    await expect(page).toHaveURL(/\/clip$/)
    await expect(page.getByRole('main', { name: '阅读概览' })).toBeVisible()
    await expect(list.locator('[data-article-card]')).toHaveCount(20)
    await expect.poll(() => list.evaluate(element => element.scrollTop)).toBe(0)
  }
})

test('clip, explore and briefing lists use the phone shell and retain each list offset', async ({ page, context, app }, testInfo) => {
  test.skip(testInfo.project.name === 'desktop-chrome', 'Phone navigation')
  await app.signIn()
  const admin = { ...user, is_admin: true }
  await context.addInitScript(value => localStorage.setItem('user', JSON.stringify(value)), admin)
  await page.route('**/api/auth/me', route => route.fulfill({ json: admin }))
  const rows = Array.from({ length: 45 }, (_, index) => ({ ...articles[index % 3], id: index + 1 }))
  await page.route('**/api/clip?*', route => {
    const params = new URL(route.request().url()).searchParams
    const offset = Number(params.get('offset') || 0)
    const limit = Number(params.get('limit') || 20)
    return route.fulfill({ json: { items: rows.slice(offset, offset + limit), total: rows.length } })
  })
  await page.route('**/api/explore?*', route => {
    const params = new URL(route.request().url()).searchParams
    const offset = Number(params.get('offset') || 0)
    return route.fulfill({ json: {
      articles: rows.slice(offset, offset + 20).map(row => ({ ...row, source_id: 1, source_title: '探索测试', topic: '技术', excerpt: '测试摘要', reason: '测试推荐', is_subscribed: false })),
      has_more: offset + 20 < rows.length, interests: [], discovery_channels: [], snapshot: null,
    } })
  })
  await page.route('**/api/explore/sources', route => route.fulfill({ json: [] }))
  await page.route('**/api/explore/articles/*/events', route => route.fulfill({ json: { ok: true } }))
  await page.route('**/api/daily-digest*', route => route.fulfill({ json: {
    requested_date: '2026-12-04', shown_date: '2026-12-04', mode: 'live', articles: rows,
  } }))
  await page.route('**/api/briefing/last-tab', route => route.fulfill({ json: { tab: 'daily' } }))
  await page.route('**/api/briefing/index*', route => route.fulfill({ json: {
    type: 'daily', today_label: '2026-12-04', pending_window_start: '2026-12-04', cached: ['2026-12-04'],
  } }))
  await page.goto('/clip')
  await expect(page.locator('[data-article-card]')).toHaveCount(20)
  await scrollList(page)
  await page.getByRole('button', { name: '加载更多', exact: true }).click()
  await expect(page.locator('[data-article-card]')).toHaveCount(40)
  await scrollList(page)
  await expectShell(page)
  const clipScroll = await page.locator('.workspace-list:not([hidden])').evaluate(element => element.scrollTop)
  await page.locator('.mobile-tab-bar').getByRole('link', { name: '探索' }).click()
  await expect(page.locator('.explore-article-card')).toHaveCount(20)
  for (const count of [40, 45]) {
    await scrollList(page)
    await expect.poll(() => page.locator('.explore-article-card').count()).toBeGreaterThanOrEqual(count)
    await expectShell(page)
  }
  await page.locator('.mobile-tab-bar').getByRole('link', { name: '简报' }).click()
  await expect(page.locator('.briefing-article-row')).toHaveCount(45)
  await scrollList(page)
  await expectShell(page)
  await page.locator('.mobile-tab-bar').getByRole('link', { name: '网摘' }).click()
  await expect.poll(() => page.locator('.workspace-list:not([hidden])').evaluate(element => element.scrollTop)).toBeCloseTo(clipScroll, 0)
  await expectShell(page)
})

test('phone player, reminder, toast and sheet remain above the flow navigation', async ({ page, context, app }, testInfo) => {
  test.skip(testInfo.project.name === 'desktop-chrome', 'Phone navigation')
  await app.signIn()
  await context.addInitScript(() => {
    localStorage.setItem('rsspal:activated:1', '1')
    localStorage.setItem('rsspal:push-nudge-read:1', '1')
  })
  await page.route('**/api/articles?*', route => route.fulfill({ json: [{
    ...articles[0], media_type: 'audio/wav',
    media_url: 'data:audio/wav;base64,UklGRiQAAABXQVZFZm10IBAAAAABAAEAQB8AAEAfAAABAAgAZGF0YQAAAAA=',
  }] }))
  await page.route('**/api/articles/1/playback', route => route.fulfill({ json: { position_seconds: 0, is_completed: false } }))
  await page.goto('/articles')
  const nudge = page.getByRole('complementary', { name: '新文章提醒' })
  await expect(nudge).toBeVisible()
  await page.getByRole('button', { name: '播放', exact: true }).click()
  const player = page.getByRole('region', { name: 'Podcast player' })
  await expect(player).toBeVisible()
  await expectShell(page)
  const tabs = (await page.locator('.mobile-tab-bar').boundingBox())!
  const playerBox = (await player.boundingBox())!
  expect(Math.abs(playerBox.y + playerBox.height - tabs.y)).toBeLessThanOrEqual(1)
  const nudgeBox = (await nudge.boundingBox())!
  expect(nudgeBox.y + nudgeBox.height).toBeLessThanOrEqual(playerBox.y - 15)
  await expect(page.locator('.workspace-list:not([hidden])')).toHaveCSS('padding-bottom', '80px')
  await page.evaluate(() => window.dispatchEvent(new CustomEvent('show-toast', { detail: { msg: '壳层提示测试', type: 'info', durationMs: 10000 } })))
  await expect(page.getByText('壳层提示测试')).toBeInViewport()
  await page.getByRole('button', { name: '更多', exact: true }).click()
  const close = page.getByRole('button', { name: '关闭更多菜单' })
  expect(await close.evaluate(element => {
    const rect = element.getBoundingClientRect()
    return element.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.y + rect.height / 2))
  })).toBe(true)
  await close.click()
  await page.getByRole('button', { name: '关闭播放器' }).click()
  await expect(player).toHaveCount(0)
  await expect(page.locator('.workspace-list:not([hidden])')).toHaveCSS('padding-bottom', '16px')
  await expectShell(page)
  await page.getByRole('button', { name: '更多', exact: true }).click()
  await page.getByRole('button', { name: '登出', exact: true }).click()
  await expect(page).toHaveURL(/\/login$/)
  await expect(page.getByRole('heading', { name: '登录 RSS Pal' })).toBeVisible()
  await expect(page.locator('.mobile-tab-bar')).toHaveCount(0)
  await expect(page.locator('html')).not.toHaveClass(/mobile-shell-active/)
  await expect(page.locator('body')).not.toHaveClass(/mobile-shell-active/)
  await page.waitForLoadState('networkidle')
})

test('mark-read continuation and filter reset scroll the phone list, not the window', async ({ page, app }, testInfo) => {
  test.skip(testInfo.project.name === 'desktop-chrome', 'Phone navigation')
  await app.signIn()
  let marked = false
  await page.route('**/api/articles?*', route => {
    const params = new URL(route.request().url()).searchParams
    const offset = Number(params.get('offset') || 0)
    const rows = Array.from({ length: 20 }, (_, index) => ({ ...articles[index % 3], id: index + 1, is_read: marked && index < 10 }))
    return route.fulfill({ json: rows.filter(row => params.get('unread') !== 'true' || !row.is_read).slice(offset, offset + 20) })
  })
  await page.route(/\/api\/articles\/\d+$/, route => route.fulfill({ json: { article: articles[0], signals: {}, children: [] } }))
  await page.route('**/api/articles/mark-read-range', route => {
    marked = true
    return route.fulfill({ json: { count: 10, article_ids: Array.from({ length: 10 }, (_, index) => index + 1), undo_token: '' } })
  })
  await page.goto('/articles')
  await expect(page.locator('[data-article-card]')).toHaveCount(20)
  const list = page.locator('.workspace-list:not([hidden])')
  const anchor = list.locator('[data-article-id="10"]').locator('..').locator('..')
  await anchor.getByRole('button', { name: '文章已读操作' }).click()
  await page.getByRole('menuitem', { name: '这篇及以上标记已读' }).click()
  await expect.poll(() => marked).toBe(true)
  await expect.poll(async () => {
    const target = (await list.locator('[data-article-id="11"]').boundingBox())!
    const bounds = (await list.boundingBox())!
    return Math.abs(target.y - bounds.y)
  }).toBeLessThanOrEqual(1)
  await expectShell(page)
  await page.getByRole('checkbox', { name: '仅未读' }).check()
  await expect(page.locator('[data-article-card]')).toHaveCount(10)
  await expect.poll(() => list.evaluate(element => element.scrollTop)).toBe(0)
  await expectShell(page)
})
