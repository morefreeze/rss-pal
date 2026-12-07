import { articles, expect, test } from './fixtures'

for (const theme of ['quiet', 'night']) {
  test(`summary history scrolls within the card and switches versions in ${theme}`, async ({ page, app }, testInfo) => {
    await app.signIn()
    await page.addInitScript(value => localStorage.setItem('rsspal:theme', value), theme)
    await page.route('**/api/articles/1', route => route.fulfill({ json: {
      article: articles[0], signals: {}, children: [],
      summary_history: Array.from({ length: 8 }, (_, index) => ({
        id: 8 - index, article_id: 1, template_id: index < 2 ? null : index,
        template_key: index < 2 ? 'default' : `template-${index}`,
        template_name: index < 2 ? '默认模板' : `不同角度的深度分析模板 ${index}`,
        version: index === 0 ? 2 : 1,
        summary_brief: `历史摘要 ${8 - index}`, summary_detailed: `历史详细总结 ${8 - index}`,
        entry_point: 'manual', created_at: '2026-12-07T06:20:00Z',
      })),
    } }))
    await page.goto('/articles/1')
    const reader = page.getByRole('main', { name: '文章阅读器' })
    const rail = page.getByRole('group', { name: '总结历史版本' })
    const latest = rail.getByRole('button', { name: '默认模板 V2 · 12-07 14:20', exact: true })
    const older = rail.getByRole('button', { name: '默认模板 V1 · 12-07 14:20', exact: true })
    await expect(latest).toHaveAttribute('aria-pressed', 'true')
    await expect(latest).toHaveCSS('border-radius', '999px')
    await expect(reader.getByText(articles[0].summary_brief, { exact: true })).toBeVisible()
    expect(await rail.evaluate(node => node.scrollWidth > node.clientWidth)).toBe(true)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    const tops = await rail.getByRole('button').evaluateAll(nodes => nodes.map(node => node.getBoundingClientRect().top))
    expect(Math.max(...tops) - Math.min(...tops)).toBeLessThanOrEqual(1)
    const controls = page.locator('.summary-controls')
    const controlsBounds = (await controls.boundingBox())!
    expect((await rail.boundingBox())!.y).toBeGreaterThanOrEqual(controlsBounds.y + controlsBounds.height)
    if (testInfo.project.name !== 'desktop-chrome') {
      expect((await latest.boundingBox())!.height).toBeGreaterThanOrEqual(44)
    }
    const selectedColor = await latest.evaluate(node => getComputedStyle(node).backgroundColor)
    const unselectedColor = await older.evaluate(node => getComputedStyle(node).backgroundColor)
    expect(selectedColor).not.toBe(unselectedColor)
    await older.click()
    await expect(older).toHaveAttribute('aria-pressed', 'true')
    await expect(page.getByText('历史摘要 7', { exact: true })).toBeVisible()
    await page.getByRole('button', { name: '展开详细总结' }).click()
    await expect(page.getByText('历史详细总结 7', { exact: true })).toBeVisible()
    await latest.click()
    await expect(reader.getByText(articles[0].summary_brief, { exact: true })).toBeVisible()
    await testInfo.attach('summary-history', { body: await page.screenshot(), contentType: 'image/png' })
  })
}
