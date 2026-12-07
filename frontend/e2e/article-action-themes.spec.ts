import type { Locator } from '@playwright/test'
import { expect, test } from './fixtures'

// Resolve transparent layers and hover opacity, not just the raw CSS color.
async function colors(target: Locator) {
  return target.evaluate(element => {
    const rgba = (value: string) => {
      const parts = value.match(/[\d.]+/g)!.map(Number)
      return [parts[0], parts[1], parts[2], parts[3] ?? 1]
    }
    const over = (front: number[], back: number[]) => front.slice(0, 3).map((v, i) => v * front[3] + back[i] * (1 - front[3]))
    const luminance = (rgb: number[]) => rgb.map(v => v / 255).map(v => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4).reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0)
    const style = getComputedStyle(element)
    const ancestors: Element[] = []
    for (let node = element.parentElement; node; node = node.parentElement) ancestors.unshift(node)
    const behind = ancestors.reduce((bg, node) => over(rgba(getComputedStyle(node).backgroundColor), bg), [255, 255, 255])
    const bg = over(rgba(style.backgroundColor), behind)
    const fg = over(rgba(style.color), bg)
    const opacity = Number(style.opacity)
    const paintedBg = over([...bg, opacity], behind)
    const paintedFg = over([...fg, opacity], behind)
    const a = luminance(paintedFg), b = luminance(paintedBg)
    const icon = element.querySelector('svg')
    return {
      color: style.color, background: style.backgroundColor, border: style.borderColor,
      effectiveBackground: paintedBg, opacity,
      iconColor: icon ? getComputedStyle(icon).color : null,
      contrast: (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05),
    }
  })
}

for (const context of ['workspace', 'standalone CSS']) {
  for (const theme of ['night', 'neon', 'paper', 'quiet', 'pearl', 'default']) {
    test(`${context} article actions remain readable in ${theme}`, async ({ page, app }, testInfo) => {
      await app.signIn()
      await page.addInitScript(value => localStorage.setItem('rsspal:theme', value), theme === 'default' ? 'quiet' : theme)
      await page.goto('/articles/1')
      const reader = page.locator('.workspace-article-reader')
      await expect(reader).toBeVisible()
      // /articles/:id always mounts ReadingWorkspace in production. This extra
      // variant isolates the base ArticlePage CSS without inventing a route.
      if (context === 'standalone CSS') await reader.evaluate(node => {
        node.classList.remove('workspace-article-reader')
        document.body.classList.remove('reading-workspace-mounted')
      })
      if (theme === 'default') await page.evaluate(() => document.body.removeAttribute('data-theme'))
      else await expect(page.locator('body')).toHaveAttribute('data-theme', theme)
      // Avoid sampling an intermediate transition color.
      await page.addStyleTag({ content: '*, *::before, *::after { transition: none !important; }' })
      const evidence: Record<string, Awaited<ReturnType<typeof colors>>> = {}
      const check = async (target: Locator, label: string) => {
        await expect(target).toBeVisible()
        await page.mouse.move(0, 0)
        evidence[label] = await colors(target)
        expect(evidence[label].contrast, `${label}: ${JSON.stringify(evidence[label])}`).toBeGreaterThanOrEqual(4.5)
        if (evidence[label].iconColor) expect(evidence[label].iconColor).toBe(evidence[label].color)
        await target.hover()
        evidence[`${label} hover`] = await colors(target)
        expect(evidence[`${label} hover`].contrast, `${label} hover: ${JSON.stringify(evidence[`${label} hover`])}`).toBeGreaterThanOrEqual(4.5)
      }
      const bar = page.getByRole('group', { name: '文章操作' })
      const buttons = bar.getByRole('button')
      await expect(buttons).toHaveCount(6)
      expect(await buttons.evaluateAll(nodes => nodes.map(node => node.getAttribute('aria-label')))).toEqual(['喜欢', '不喜欢', '保存', '标记已读', '复制链接', '更多操作'])
      const rects = await buttons.evaluateAll(nodes => nodes.map(node => { const r = node.getBoundingClientRect(); return { top: r.top, width: r.width, height: r.height, right: r.right } }))
      expect(Math.max(...rects.map(r => r.top)) - Math.min(...rects.map(r => r.top))).toBeLessThanOrEqual(1)
      for (const rect of rects) { expect(rect.width).toBe(44); expect(rect.height).toBe(44); expect(rect.right).toBeLessThanOrEqual(page.viewportSize()!.width) }
      expect(await bar.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)

      await check(bar.getByRole('button', { name: '标记已读' }), `${context} unread`)
      await bar.getByRole('button', { name: '标记已读' }).click()
      await expect(bar.getByRole('button', { name: '标记未读' })).toHaveAttribute('aria-pressed', 'true')
      await check(bar.getByRole('button', { name: '标记未读' }), `${context} completed`)
      await bar.getByRole('button', { name: '标记未读' }).click()
      await expect(bar.getByRole('button', { name: '标记已读' })).toHaveAttribute('aria-pressed', 'false')
      expect(app.requests.some(r => r.path === '/api/progress/1' && (r.body as { is_completed?: boolean })?.is_completed)).toBe(true)
      expect(app.requests.some(r => r.path === '/api/progress/1/reset')).toBe(true)

      await bar.getByRole('button', { name: '更多操作' }).click()
      const menu = page.getByRole('menu')
      await expect(menu).toBeVisible()
      const background = await menu.evaluate(node => getComputedStyle(node).backgroundColor)
      const surfaces: Record<string, string> = { night: 'rgb(36, 36, 36)', neon: 'rgb(18, 42, 71)', paper: 'rgb(237, 228, 198)', quiet: 'rgb(255, 255, 255)', pearl: 'rgb(255, 255, 255)', default: 'rgb(255, 255, 255)' }
      const expectedSurface = context === 'workspace' && theme !== 'default'
        ? (['night', 'neon'].includes(theme) ? 'rgb(36, 38, 40)' : 'rgb(246, 246, 245)')
        : surfaces[theme]
      expect(background).toBe(expectedSurface)
      // Even without the elevated token, the component falls back to this theme's surface.
      await page.evaluate(() => document.body.style.setProperty('--bg-elevated', 'initial'))
      await expect(menu).toHaveCSS('background-color', expectedSurface)
      await page.evaluate(() => document.body.style.removeProperty('--bg-elevated'))
      await expect(menu.getByRole('menuitem')).toHaveText([' 分享', ' 阅读模式', ' 删除'])
      for (const name of ['分享', '阅读模式', '删除']) await check(menu.getByRole('menuitem', { name, exact: true }), `menu ${name}`)
      await testInfo.attach('menu', { body: await page.screenshot(), contentType: 'image/png' })
      await menu.getByRole('menuitem', { name: '阅读模式' }).click()
      await check(page.getByRole('button', { name: /退出阅读模式/ }), 'reading exit')
      await check(page.getByRole('button', { name: 'AI 摘要', exact: true }), 'reading summary')
      await check(page.getByRole('button', { name: '阅读设置', exact: true }), 'reading settings')
      await testInfo.attach('theme-contrast', { body: JSON.stringify({ theme, context, menuBackground: background, rects, evidence }, null, 2), contentType: 'application/json' })
    })
  }
}
