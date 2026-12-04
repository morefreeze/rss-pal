import { mkdir } from 'node:fs/promises'
import { articles, expect, test } from './fixtures'

test('slim reader keeps the summary above the fold with one action row', async ({ page, app }, testInfo) => {
  const mobile = testInfo.project.name !== 'desktop-chrome'
  await page.setViewportSize(mobile ? { width: 390, height: 844 } : { width: 1440, height: 900 })
  await app.signIn()
  await page.route('**/api/articles/1', route => route.fulfill({ json: {
    article: {
      ...articles[0],
      summary_brief: '- 先读核心结论，按需深入细节。\n- 将常用操作集中在一行。\n- 保留原文与摘要之间的跳转。',
      summary_detailed: '## 深入分析\n\n' + '详细分析用于解释论据和背景，让摘要保持轻量。\n\n'.repeat(12) + '[跳转原文](#article-section-001)',
    }, signals: {}, children: [],
  } }))
  await page.route('**/api/articles/1/tags', route => route.fulfill({ json: {
    source: { feed_id: 1, title: '测试订阅' }, manual: [], suggestions: ['AI', '阅读', '设计', '效率', '产品'],
  } }))
  await page.goto('/articles/1')
  const reader = page.getByRole('main', { name: '文章阅读器' })
  await expect(reader.getByRole('heading', { name: articles[0].title })).toBeVisible()
  await expect(reader.getByText('保留原文与摘要之间的跳转。')).toBeVisible()
  await page.evaluate(() => document.fonts.ready)
  const viewportHeight = page.viewportSize()!.height
  for (const target of [reader.getByRole('heading', { name: articles[0].title }), reader.getByText('保留原文与摘要之间的跳转。')]) {
    const bounds = (await target.boundingBox())!
    expect(bounds.y).toBeGreaterThanOrEqual(0)
    expect(bounds.y + bounds.height).toBeLessThan(viewportHeight)
  }
  await expect(page.getByText(/本机 API Key/)).toHaveCount(0)
  await expect(reader.getByRole('heading', { name: '深入分析' })).toHaveCount(0)
  await expect(reader.getByRole('button', { name: '全部忽略' })).toHaveCount(0)
  const actionBar = reader.getByRole('group', { name: '文章操作' })
  const positions = await actionBar.getByRole('button').evaluateAll(buttons => buttons.map(button => button.getBoundingClientRect().top))
  expect(positions).toHaveLength(6)
  expect(Math.max(...positions) - Math.min(...positions)).toBeLessThanOrEqual(1)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth)).toBe(true)
  const bodyStart = (await reader.getByRole('heading', { name: '原文内容', exact: true }).boundingBox())!
  if (!mobile) expect(bodyStart.y + bodyStart.height).toBeLessThan(viewportHeight)
  await mkdir('/tmp/rss-p1-reader-slim', { recursive: true })
  await page.screenshot({ path: `/tmp/rss-p1-reader-slim/${testInfo.project.name}-${mobile ? '390x844' : '1440x900'}.png` })
  await page.screenshot({ path: `/tmp/rss-p1-reader-slim/${testInfo.project.name}-full.png`, fullPage: true })

  const suggestions = reader.getByRole('button', { name: 'AI 建议标签 (5)' })
  await expect(suggestions).toHaveAttribute('aria-expanded', 'false')
  await suggestions.click()
  await expect(reader.getByRole('button', { name: '全部忽略' })).toBeVisible()
  await suggestions.click()
  await reader.getByRole('button', { name: '展开详细总结' }).click()
  await expect(reader.getByRole('heading', { name: '深入分析' })).toBeVisible()
  await reader.getByRole('link', { name: '跳转原文', exact: true }).click()
  await expect(reader.locator('#article-section-001')).toHaveClass(/article-anchor-highlight/)
  await reader.getByRole('button', { name: '收起详细总结' }).click()
  await reader.getByRole('button', { name: '记下想法' }).click()
  await expect(reader.getByRole('textbox', { name: '我的随手记' })).toBeFocused()
  await reader.getByRole('button', { name: '取消', exact: true }).click()
  await reader.getByRole('button', { name: '更多操作' }).click()
  await page.getByRole('menuitem', { name: '阅读模式', exact: true }).click()
  await expect(page.getByRole('button', { name: /退出阅读模式/ })).toBeVisible()
  await page.keyboard.press('r')
  await expect(reader.getByRole('group', { name: '文章操作' })).toBeVisible()
})
