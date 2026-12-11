import { mkdir } from 'node:fs/promises'
import { test, expect, user } from './fixtures'

const stages = ['public_view', 'cta_click', 'register_success', 'first_subscribe', 'first_read', 'd1_return']
const steps = (counts: number[]) => stages.map((step, i) => ({ step, visitors: counts[i], events: Math.round(counts[i] * 1.8) }))
const snapshot = {
  generated_at: '2026-12-04T08:00:00Z', collection_available_since: '2026-12-01T00:00:00Z',
  window_start: '2026-12-03T08:00:00Z', window_end: '2026-12-04T08:00:00Z', hours: 24,
  status: 'available', retention_days: 30, new_users: 52,
  registration: { attempts: 60, success: 52, failed: 8 }, captcha: { success: 60, rejected: 4, unavailable: 0 },
  limit_total: 0, time_series: [], groups: [], queues: [], alerts: [], recent_events: [], next_before_id: null,
  captcha_expires_at: null, collection_dropped: 0,
  cost: { utc_day: '2026-12-04', ledger_retention_note: '每日账本按 UTC 统计', estimate_status: 'not_configured', estimated_today: null, daily_alert_budget: null, currency: 'CNY', by_task: [], by_user: [] },
  funnel: {
    collection_since: '2026-12-03T12:00:00Z', partial: true,
    steps: steps([1200, 360, 180, 135, 90, 18]),
    by_entry: [
      { entry: 'landing', steps: steps([900, 270, 90, 72, 45, 9]) },
      { entry: 'share', steps: steps([500, 150, 100, 65, 50, 10]) },
      { entry: 'direct', steps: steps([10, 20, 5, 3, 2, 1]) },
      { entry: 'other', steps: steps([0, 0, 0, 0, 0, 0]) },
    ],
  },
}

test.beforeEach(async ({ page, app, context }, testInfo) => {
  await app.signIn()
  const admin = { ...user, is_admin: true }
  await context.addInitScript(current => localStorage.setItem('user', JSON.stringify(current)), admin)
  await page.route('**/api/auth/me', route => route.fulfill({ json: admin }))
  await page.route('**/api/admin/monitoring?*', route => route.fulfill({ json: snapshot }))
  await page.route('**/api/admin/ai/zai-quota*', route => route.fulfill({
    json: { fetched_at: '2026-12-04T08:00:00Z', cached: false, cache_ttl_seconds: 60, keys: [] },
  }))
  if (testInfo.project.name.startsWith('mobile')) await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/admin/monitoring')
})

test('entry filters update the visual funnel and KPIs, preserve deduplication and fit the viewport', async ({ page }, testInfo) => {
  const panel = page.getByRole('region', { name: '转化漏斗', exact: true })
  const kpis = panel.getByRole('group', { name: '核心转化指标' })
  const filters = panel.getByRole('group', { name: '筛选漏斗入口' })
  await expect(kpis.getByText('1,200', { exact: true })).toBeVisible()
  await expect(kpis.getByText('15.0%', { exact: true })).toBeVisible()
  await expect(panel.getByText(/所选窗口不完整/)).toBeVisible()
  await filters.getByRole('button', { name: '文章分享' }).click()
  await expect(filters.getByRole('button', { name: '文章分享' })).toHaveAttribute('aria-pressed', 'true')
  await expect(kpis.getByText('500', { exact: true })).toBeVisible()
  await expect(kpis.getByText('20.0%', { exact: true })).toHaveCount(2)
  await expect(kpis.getByText('50.0%', { exact: true })).toBeVisible()
  await expect(panel.getByRole('row', { name: /文章分享/ })).toHaveAttribute('aria-current', 'true')
  await expect(panel.getByRole('listitem')).toHaveCount(6)
  await expect(panel.getByRole('listitem').nth(1)).toContainText('30.0%')
  await expect(panel.getByRole('table').getByRole('columnheader')).toHaveCount(10)
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)

  const comparison = panel.getByRole('region', { name: /入口来源对比/ })
  if (testInfo.project.name.startsWith('mobile')) {
    expect(await comparison.evaluate(el => el.scrollWidth > el.clientWidth)).toBe(true)
    await comparison.evaluate(el => { el.scrollLeft = el.scrollWidth })
    expect(await comparison.evaluate(el => el.scrollLeft)).toBeGreaterThan(0)
    await comparison.evaluate(el => { el.scrollLeft = 0 })
  }
  await page.evaluate(() => document.fonts.ready)
  await panel.scrollIntoViewIfNeeded()
  await mkdir('/tmp/rss-p1-funnel-panel', { recursive: true })
  // Keep a complete panel capture and an unmodified, CSS-pixel viewport capture.
  const name = testInfo.project.name === 'desktop-chrome' ? 'desktop-1440' : testInfo.project.name === 'mobile-chrome' ? 'mobile-390' : 'mobile-safari-390'
  await panel.screenshot({ path: `/tmp/rss-p1-funnel-panel/${name}-panel.png`, scale: 'css' })
  await panel.evaluate(el => el.scrollIntoView({ block: 'start' }))
  await page.evaluate(() => window.scrollBy(0, -72))
  await page.screenshot({ path: `/tmp/rss-p1-funnel-panel/${name}.png`, scale: 'css' })

  await filters.getByRole('button', { name: '直接访问' }).click()
  await expect(panel.getByRole('listitem').nth(1)).toContainText('200.0%')
  const widths = await panel.locator('.funnel-bar-fill').evaluateAll(bars => bars.map(bar => Number.parseFloat((bar as HTMLElement).style.width)))
  expect(widths).toEqual([50, 100, 25, 15, 10, 5])
  await filters.getByRole('button', { name: '其他', exact: true }).click()
  await expect(panel.getByText('当前入口在所选时间段内暂无事件。')).toBeVisible()
  await expect(kpis.getByText('—', { exact: true })).toHaveCount(3)
  await expect(panel).not.toContainText(/NaN|Infinity/)
  expect(await panel.locator('.funnel-bar-fill').evaluateAll(bars => bars.every(bar => (bar as HTMLElement).style.width === '0%'))).toBe(true)

  await filters.getByRole('button', { name: '全部入口' }).focus()
  await page.keyboard.press('Enter')
  await expect(kpis.getByText('1,200', { exact: true })).toBeVisible()
  await expect(filters.getByRole('button', { name: '全部入口' })).toBeFocused()
  await expect(panel.getByText(/首次入口归因.*短链站与主站分别去重/)).toBeVisible()
  await expect(panel.getByText(/首读至少 20 小时.*UTC 日一次/)).toBeVisible()
})

test('dark theme retains readable funnel controls and contained comparison scrolling', async ({ page }, testInfo) => {
  await page.evaluate(() => document.body.setAttribute('data-theme', 'night'))
  const panel = page.getByRole('region', { name: '转化漏斗', exact: true })
  await expect(panel.getByRole('button', { name: '全部入口' })).toBeVisible()
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  await panel.screenshot({ path: testInfo.outputPath('funnel-dark.png'), scale: 'css' })
})
