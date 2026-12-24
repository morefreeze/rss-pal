import { expect, test } from './fixtures'

test('share icons form one compact accessible row without overflow', async ({ page, isMobile }, testInfo) => {
  // Pin both mobile engines to the requested 390px phone width.
  if (isMobile) await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/share/page-ci-share')
  const share = page.getByRole('region', { name: '分享文章', exact: true })
  const toolbar = share.locator('.social-share-buttons')
  await expect(toolbar).toBeVisible()
  const size = isMobile ? 44 : 38
  const toolbarBounds = (await toolbar.boundingBox())!
  expect(toolbarBounds.height).toBe(size)
  expect((await share.boundingBox())!.height).toBeLessThanOrEqual(size + 24)
  let previousRight = toolbarBounds.x - 8
  for (const name of ['复制分享文案', '复制链接', '分享到 X', '分享到微信', '更多分享']) {
    const control = share.getByRole(name === '分享到 X' ? 'link' : 'button', { name, exact: true })
    await expect(control).toHaveAttribute('aria-label', name)
    await expect(control).toHaveAttribute('title', name)
    await expect(control.locator('svg[aria-hidden="true"]')).toHaveCount(1)
    await expect(control).toHaveText('')
    const bounds = (await control.boundingBox())!
    expect(bounds.y).toBeCloseTo(toolbarBounds.y, 1)
    expect(bounds.height).toBe(size)
    expect(bounds.width).toBe(size)
    expect(bounds.x).toBeGreaterThanOrEqual(previousRight + 7)
    expect(bounds.x + bounds.width).toBeLessThanOrEqual(page.viewportSize()!.width)
    previousRight = bounds.x + bounds.width
    await control.focus()
    await expect(control).toBeFocused()
    expect(await control.evaluate(element => getComputedStyle(element).outlineStyle)).toBe('solid')
  }
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  expect((await page.locator('.public-reader-heading').getByRole('heading', { level: 1 }).boundingBox())!.y).toBeLessThan(250)
  await page.screenshot({ path: testInfo.outputPath('share-icons.png') })
  await testInfo.attach('share-icons', { path: testInfo.outputPath('share-icons.png'), contentType: 'image/png' })
})

test('share dialog keeps its icon group compact beside link management actions', async ({ page, app, isMobile }, testInfo) => {
  if (isMobile) await page.setViewportSize({ width: 390, height: 844 })
  await app.signIn()
  await page.route('**/api/articles/1/shares', route => route.fulfill({ json: [{
    id: 'icon-toolbar', url: '/share/page-ci-share', status: 'active', legacy: false,
    created_at: '2026-12-03T00:00:00Z', expires_at: null,
  }] }))
  await page.goto('/articles/1')
  await page.getByRole('button', { name: '更多操作', exact: true }).click()
  await page.getByRole('menuitem', { name: '分享', exact: true }).click()
  const dialog = page.getByRole('dialog')
  const toolbar = dialog.locator('.social-share-buttons')
  await expect(toolbar).toBeVisible()
  await expect(dialog.getByRole('button', { name: '复制链接', exact: true })).toBeVisible()
  const size = isMobile ? 44 : 38
  const toolbarBounds = (await toolbar.boundingBox())!
  expect(toolbarBounds.height).toBe(size)
  for (const name of ['复制分享文案', '分享到 X', '分享到微信', '更多分享']) {
    const control = toolbar.getByRole('button', { name, exact: true })
    const bounds = (await control.boundingBox())!
    expect(bounds.y).toBeCloseTo(toolbarBounds.y, 1)
    expect(bounds.width).toBe(size)
    expect(bounds.height).toBe(size)
    expect(bounds.x).toBeGreaterThanOrEqual(0)
    expect(bounds.x + bounds.width).toBeLessThanOrEqual(page.viewportSize()!.width)
  }
  expect(await dialog.evaluate(element => element.scrollWidth <= element.clientWidth)).toBe(true)
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('share-dialog-icons.png') })
})

for (const hasSummary of [true, false]) {
  test(`share conversion card fits the viewport ${hasSummary ? 'after the summary' : 'after the heading'}`, async ({ page }) => {
    if (!hasSummary) {
      await page.route('**/api/share/page-ci-share', async route => {
        await route.fulfill({ json: {
          title: '无摘要分享', url: 'javascript:alert(1)', content: '# 原文正文\n\n阅读内容。',
          snapshotted_at: '2026-12-03T00:00:00Z',
        } })
      })
    }
    await page.goto('/share/page-ci-share')
    const card = page.getByRole('complementary', { name: '用 RSS Pal 阅读' })
    await expect(card).toBeVisible()
    expect(await card.evaluate(element => element.previousElementSibling?.className)).toContain(
      hasSummary ? 'public-reader-summary' : 'public-reader-heading',
    )
    // The body and its outline share one dock-aware wrapper directly after the card.
    expect(await card.evaluate(element => element.nextElementSibling?.className)).toContain('public-reader-doc')
    await expect(page.locator('.public-reader-doc > .public-reader-content')).toBeVisible()
    const primary = card.getByRole('link', { name: hasSummary ? '免费订阅此来源' : '免费使用 RSS Pal', exact: true })
    const login = card.getByRole('link', { name: '已有账号？登录' })
    const registerURL = new URL((await primary.getAttribute('href'))!)
    expect(registerURL.origin + registerURL.pathname).toBe('https://rss.morefreeze.top/register')
    expect(await login.getAttribute('href')).toBe(registerURL.href.replace('/register?', '/login?'))
    await card.scrollIntoViewIfNeeded()
    const bounds = await card.boundingBox()
    expect(bounds).not.toBeNull()
    expect(bounds!.x).toBeGreaterThanOrEqual(0)
    expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
    await primary.focus()
    await expect(primary).toBeFocused()
  })
}

for (const feed_title of ['⭐ 网摘', '微信公众号']) {
  test(`non-subscribable ${feed_title} share keeps the original and offers RSS Pal signup`, async ({ page }) => {
    const originalURL = feed_title === '⭐ 网摘'
      ? 'https://source.example/clipped-post'
      : 'https://mp.weixin.qq.com/s/zoS7GlReWPhfCjENGxXCdg'
    await page.route('**/api/share/page-ci-share', async route => {
      await route.fulfill({ json: {
        title: '收藏的长文', url: originalURL, feed_title, sharer_name: ' Admin ',
        summary_brief: '这篇文章的中文要点。', content: '# 原文正文\n\n阅读内容。',
        snapshotted_at: '2026-12-03T00:00:00Z',
      } })
    })
    await page.goto('/share/page-ci-share')
    const card = page.getByRole('complementary', { name: '用 RSS Pal 阅读' })
    const primary = card.getByRole('link', { name: '免费使用 RSS Pal', exact: true })
    await expect(primary).toBeVisible()
    await expect(primary).toHaveClass('public-reader-primary-cta')
    const registerURL = new URL((await primary.getAttribute('href'))!)
    expect(registerURL.origin + registerURL.pathname).toBe('https://rss.morefreeze.top/register')
    expect(registerURL.searchParams.get('intent')).toBe('use')
    expect(registerURL.searchParams.has('source')).toBe(false)
    await expect(card.getByRole('link', { name: '已有账号？登录' })).toHaveAttribute('href', registerURL.href.replace('/register?', '/login?'))
    await expect(page.getByRole('link', { name: '免费订阅此来源' })).toHaveCount(0)
    await expect(page.getByRole('link', { name: '订阅原始来源' })).toHaveCount(0)
    await expect(page.getByText(/^来自 .* 的分享$/)).toHaveCount(0)
    await expect(page.getByRole('link', { name: '阅读原文' })).toHaveAttribute('href', originalURL)
    await expect(page.getByRole('link', { name: '使用 RSS Pal', exact: true })).toHaveAttribute('href', registerURL.href)
    await expect(card).toContainText('用 RSS Pal 收藏长文、订阅你关注的博客和网站，自动抓取全文并提炼中文要点。')
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
  })
}
