import { articles, expect, test } from './fixtures'

const history = [
  { id: 8, template_key: 'default', template_id: null, template_name: '默认模板', version: 2 },
  { id: 7, template_key: 'default', template_id: null, template_name: '默认模板', version: 1 },
  { id: 6, template_key: 'template:2', template_id: 2, template_name: '深度分析', version: 1 },
  { id: 5, template_key: 'template:9', template_id: null, template_name: '已删除模板', version: 1 },
].map(item => ({ ...item, article_id: 1, summary_brief: `历史摘要 ${item.id}`, summary_detailed: `历史详细总结 ${item.id}`, entry_point: 'manual', created_at: '2026-12-07T06:20:00Z' }))

for (const theme of ['quiet', 'night']) {
  test(`summary selector groups versions and shares the selected snapshot in ${theme}`, async ({ page, app }, testInfo) => {
    await app.signIn()
    await page.addInitScript(value => localStorage.setItem('rsspal:theme', value), theme)
    await page.route('**/api/templates', route => route.fulfill({ json: [{ id: 2, name: '深度分析', is_system: true }, { id: 3, name: '未使用模板', is_system: false }] }))
    await page.route('**/api/articles/1', route => route.fulfill({ json: { article: articles[0], signals: {}, children: [], summary_history: history } }))
    let sharedVersion: unknown
    await page.route('**/api/articles/1/shares', async route => {
      if (route.request().method() === 'GET') return route.fulfill({ json: [] })
      sharedVersion = route.request().postDataJSON().summary_history_id
      return route.fulfill({ json: { id: 'history-share', url: 'https://example.com/share/history', status: 'active', legacy: false, created_at: '2026-12-07T06:20:00Z', expires_at: null } })
    })
    await page.goto('/articles/1')
    const selector = page.getByRole('combobox', { name: '总结模板与版本' })
    await expect(selector).toHaveValue('history:8')
    await expect(selector.locator('option')).toHaveText([
      '默认模板', '　默认模板 V2 · 12-07 14:20', '　默认模板 V1 · 12-07 14:20',
      '深度分析', '　深度分析 · 12-07 14:20', '未使用模板', '　已删除模板 · 12-07 14:20',
    ])
    await expect(page.getByText('历史摘要 8', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: /生成/ })).toHaveCount(0)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    if (testInfo.project.name !== 'desktop-chrome') expect((await selector.boundingBox())!.height).toBeGreaterThanOrEqual(44)
    await selector.selectOption('history:7')
    await expect(page.getByText('历史摘要 7', { exact: true })).toBeVisible()
    await page.getByRole('button', { name: '展开详细总结' }).click()
    await expect(page.getByText('历史详细总结 7', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: /生成/ })).toHaveCount(0)
    await page.getByRole('button', { name: '更多操作' }).click()
    await page.getByRole('menuitem', { name: '分享', exact: true }).click()
    await page.getByRole('button', { name: '创建新链接' }).click()
    await expect.poll(() => sharedVersion).toBe(7)
    await page.getByRole('dialog').getByRole('button', { name: '关闭', exact: true }).click()
    await selector.selectOption('history:5')
    await expect(page.getByText('历史摘要 5', { exact: true })).toBeVisible()
    await selector.selectOption('template:2')
    await expect(page.getByRole('button', { name: '重新生成', exact: true })).toBeEnabled()
    await testInfo.attach('summary-selector', { body: await page.screenshot(), contentType: 'image/png' })
  })
}

test('pending version streams independently of history selection and becomes the saved version', async ({ page, app }) => {
  await app.signIn()
  let completed = false
  const saved = { ...history[0], id: 10, version: 3, summary_brief: '保存的新摘要', created_at: '2026-12-08T06:20:00Z' }
  await page.route('**/api/articles/1', route => route.fulfill({ json: {
    article: articles[0], signals: {}, children: [],
    summary_history: completed ? [saved, ...history] : history,
    summary_job: completed ? { state: 'done' } : undefined,
  } }))
  await page.goto('/articles/1')
  // A controllable NDJSON response exercises the real streaming client while
  // keeping this UI test independent of an AI provider and backend service.
  await page.evaluate(() => {
    const original = window.fetch.bind(window)
    window.fetch = async (input, init) => {
      if (typeof input === 'string' && input.startsWith('/api/articles/1/summary?')) {
        const encoder = new TextEncoder()
        return new Response(new ReadableStream({
          start(controller) {
            ;(window as typeof window & { summaryFrame: (type: string, text?: string) => void }).summaryFrame = (type, text) => {
              controller.enqueue(encoder.encode(JSON.stringify({ type, text }) + '\n'))
              if (type === 'done') controller.close()
            }
          },
        }), { headers: { 'Content-Type': 'application/x-ndjson' } })
      }
      return original(input, init)
    }
  })
  const selector = page.getByRole('combobox', { name: '总结模板与版本' })
  await selector.selectOption('default')
  await page.getByRole('button', { name: '重新生成', exact: true }).click()
  await expect(selector).toHaveValue('pending')
  await expect(selector.locator('option[value="pending"]')).toHaveText('　默认模板 V3 生成中')
  await expect(page.getByRole('button', { name: '生成中', exact: true })).toBeDisabled()
  const frame = (type: string, text?: string) => page.evaluate(({ type, text }) => {
    ;(window as typeof window & { summaryFrame: (type: string, text?: string) => void }).summaryFrame(type, text)
  }, { type, text })
  await frame('brief_delta', '实时摘要')
  await expect(page.getByText(/实时摘要/)).toBeVisible()
  await selector.selectOption('history:7')
  await expect(page.getByText('历史摘要 7', { exact: true })).toBeVisible()
  await expect(page.getByText(/实时摘要/)).toHaveCount(0)
  await expect(page.getByRole('button', { name: /生成/ })).toHaveCount(0)
  await frame('brief_delta', '继续生成')
  await selector.selectOption('pending')
  await expect(page.getByText(/实时摘要继续生成/)).toBeVisible()
  await expect(page.getByRole('button', { name: '生成中', exact: true })).toBeDisabled()
  // Completion must select the new version even if a historical row is open.
  await selector.selectOption('history:7')
  completed = true
  await frame('brief_done', '保存的新摘要')
  await frame('done')
  await expect(selector).toHaveValue('history:10')
  await expect(selector.locator('option[value="pending"]')).toHaveCount(0)
  await expect(page.getByText('保存的新摘要', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: /生成/ })).toHaveCount(0)
})
