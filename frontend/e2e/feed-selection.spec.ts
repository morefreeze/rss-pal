import type { Page } from '@playwright/test'
import { articles, expect, test } from './fixtures'

const feeds = [1, 2].map(id => ({ id, title: `订阅来源 ${id}`, url: `https://source.example/${id}.xml`, feed_type: 'rss', is_active: true, article_count: 1, unread_count: 1 }))
const rows = articles.slice(0, 2).map((article, index) => ({ ...article, feed_id: index + 1, feed_title: feeds[index].title }))
test.beforeEach(async ({ page, app }) => {
  await app.signIn()
  await page.route('**/api/feeds', route => route.fulfill({ json: feeds }))
  await page.route('**/api/feed-catalog', route => route.fulfill({ json: [] }))
  await page.route('**/api/source-directory', route => route.fulfill({ json: { platforms: [], platform_count: 0, route_count: 0, fetched_at: '2026-12-01T08:00:00Z' } }))
  await page.route('**/api/articles?*', route => {
    const params = new URL(route.request().url()).searchParams
    return route.fulfill({ json: params.get('saved') === 'true' ? [] : rows.filter(row => !params.has('feed_id') || row.feed_id === Number(params.get('feed_id'))) })
  })
})
async function openScopes(page: Page) {
  if (test.info().project.name !== 'desktop-chrome' && !await page.getByRole('dialog', { name: '导航与阅读范围' }).isVisible()) {
    await page.getByRole('button', { name: '导航与筛选', exact: true }).click()
  }
}
async function expectFeed(page: Page, id: number) {
  await expect(page).toHaveURL(new RegExp(`/articles\\?feed_id=${id}$`))
  await expect(page.getByRole('link', { name: rows[id - 1].title, exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: rows[id === 1 ? 1 : 0].title, exact: true })).toHaveCount(0)
  await expect(page.locator('.workspace-source-list button', { hasText: '已保存' })).toHaveAttribute('aria-pressed', 'false')
  await expect(page.locator('.workspace-source-list button', { hasText: feeds[id - 1].title })).toHaveAttribute('aria-pressed', 'true')
}
for (const viewport of [{ width: 1440, height: 900 }, { width: 900, height: 800 }, { width: 390, height: 844 }]) {
  test(`nested feed picker fits the list at ${viewport.width}px without horizontal scrolling`, async ({ page }, info) => {
    await page.setViewportSize(viewport)
    await page.goto('/articles')
    await expect(page.getByRole('link', { name: rows[0].title, exact: true })).toBeVisible()
    if (viewport.width >= 768) {
      await page.getByRole('link', { name: rows[0].title, exact: true }).click()
      await expect(page.getByRole('main', { name: '文章阅读器' })).toBeVisible()
    }
    const list = page.locator('.workspace-list:not([hidden])')
    await list.getByRole('button', { name: '列表选项', exact: true }).click()
    await list.getByRole('button', { name: /订阅筛选/ }).click()
    const search = list.getByPlaceholder('搜索订阅...')
    await expect(search).toBeFocused()
    const geometry = await list.evaluate(element => {
      const bounds = element.getBoundingClientRect()
      const popover = element.querySelector('.feed-picker-popover')!.getBoundingClientRect()
      const input = element.querySelector('.feed-picker-search')!.getBoundingClientRect()
      return { listLeft: bounds.left + element.clientLeft, listRight: bounds.left + element.clientLeft + element.clientWidth,
        popoverLeft: popover.left, popoverRight: popover.right, inputLeft: input.left, inputRight: input.right,
        scrollWidth: element.scrollWidth, clientWidth: element.clientWidth, scrollLeft: element.scrollLeft }
    })
    await info.attach(`picker-geometry-${viewport.width}`, { body: JSON.stringify(geometry, null, 2), contentType: 'application/json' })
    expect(geometry.popoverLeft).toBeGreaterThanOrEqual(geometry.listLeft)
    expect(geometry.popoverRight).toBeLessThanOrEqual(geometry.listRight)
    expect(geometry.inputLeft).toBeGreaterThanOrEqual(geometry.popoverLeft)
    expect(geometry.inputRight).toBeLessThanOrEqual(geometry.popoverRight)
    expect(geometry.scrollWidth).toBeLessThanOrEqual(geometry.clientWidth)
    expect(geometry.scrollLeft).toBe(0)
    await search.fill('2')
    await list.getByRole('option', { name: /订阅来源 2/ }).click()
    await expectFeed(page, 2)
  })
}
for (const target of ['card', 'title']) {
  test(`cached workspace filters after a subscription ${target} click and exits saved mode`, async ({ page }) => {
    await page.goto('/articles')
    await expect(page.getByRole('link', { name: rows[0].title, exact: true })).toBeVisible()
    // Retain a DOM marker to prove this is an in-app trip through the cached list.
    await page.locator('.workspace-list').evaluate(element => element.setAttribute('data-cache-probe', 'retained'))
    await openScopes(page)
    await page.locator('.workspace-source-list').getByRole('button', { name: '已保存', exact: true }).click()
    await expect(page.getByRole('link', { name: rows[0].title, exact: true })).toHaveCount(0)
    // A same-path selection may leave the mobile drawer open.
    await openScopes(page)
    await page.getByRole('link', { name: '添加和管理订阅' }).click()
    const title = page.getByRole('link', { name: feeds[1].title, exact: true })
    await expect(title).toHaveAttribute('href', '/articles?feed_id=2')
    if (target === 'title') await title.click()
    else await title.locator('xpath=ancestor::div[contains(@class,"card-clickable")]').getByText(/个人订阅/).click()
    await expectFeed(page, 2)
    await expect(page.locator('.workspace-list[data-cache-probe="retained"]')).toBeVisible()
    await page.getByRole('button', { name: '列表选项', exact: true }).click()
    await page.getByRole('button', { name: /订阅筛选/ }).click()
    await page.getByRole('option', { name: /订阅来源 1/ }).click()
    await expectFeed(page, 1)
  })
}
test('reader source and scope navigation keep the selected feed stable', async ({ page }) => {
  await page.goto('/articles?feed_id=1')
  await page.getByRole('link', { name: rows[0].title, exact: true }).click()
  await expect(page.getByRole('main', { name: '文章阅读器' })).toBeVisible()
  if (test.info().project.name === 'desktop-chrome') {
    await page.locator('.workspace-source-list').getByRole('button', { name: /订阅来源 2/ }).click()
    await expectFeed(page, 2)
    await page.getByRole('button', { name: '全部文章', exact: true }).click()
    await expect(page.getByRole('link', { name: rows[0].title, exact: true })).toBeVisible()
    await page.getByRole('link', { name: rows[0].title, exact: true }).click()
    await page.getByRole('button', { name: '列表选项', exact: true }).click()
    await page.getByRole('button', { name: /订阅筛选/ }).click()
    await page.getByRole('option', { name: /订阅来源 1/ }).click()
    await expectFeed(page, 1)
    await page.getByRole('button', { name: '列表选项', exact: true }).click()
    await page.getByRole('link', { name: rows[0].title, exact: true }).click()
  }
  // Actual ArticlePage -> ArticleSourceLink -> cached ArticleListPage path.
  await page.getByRole('main', { name: '文章阅读器' }).getByRole('link', { name: '查看 测试订阅 的文章' }).click()
  await expectFeed(page, 1)
  await page.getByRole('link', { name: '查看 订阅来源 1 的文章' }).click()
  await expectFeed(page, 1)
})
test('management keeps OPML last and restores the directory preference after reload', async ({ page }) => {
  await page.goto('/feeds')
  await expect(page.getByRole('link', { name: feeds[1].title, exact: true })).toBeVisible()
  const opml = page.locator('#opml')
  await expect(opml).not.toHaveAttribute('open')
  expect(await opml.evaluate(element => Boolean(element.previousElementSibling?.classList.contains('card-clickable')))).toBe(true)
  await page.getByRole('button', { name: '收起', exact: true }).click()
  await expect(page.locator('#popular-feeds-groups')).toBeHidden()
  await page.reload()
  await expect(page.getByRole('button', { name: '展开', exact: true })).toHaveAttribute('aria-expanded', 'false')
  await expect(page.locator('#popular-feeds-groups')).toBeHidden()
  await page.getByRole('button', { name: '展开', exact: true }).click()
  await expect(page.locator('#popular-feeds-groups')).toBeVisible()
  expect(await page.getByLabel('订阅可见范围').evaluate(element => element.classList.contains('card'))).toBe(false)
  await page.screenshot({ path: test.info().outputPath('subscription-management.png'), fullPage: true })
  await page.evaluate(() => document.body.setAttribute('data-theme', 'night'))
  await expect(page.getByLabel('订阅可见范围')).toBeVisible()
  await page.screenshot({ path: test.info().outputPath('subscription-management-night.png'), fullPage: true })
  await page.goto('/feeds#opml')
  await expect(opml).toHaveAttribute('open')
  await page.getByText('导入 / 导出 OPML', { exact: true }).click()
  await expect(opml).not.toHaveAttribute('open')
})
