import type { Locator, Page } from '@playwright/test'
import { articles, expect, test, user } from './fixtures'
import { landingSamples } from '../src/data/landingSamples'

async function activate(target: Locator) {
  if (test.info().project.use.hasTouch) await target.tap()
  else await target.click()
}

async function expectNoHorizontalOverflow(page: Page) {
  await expect.poll(() => page.evaluate(() =>
    document.documentElement.scrollWidth <= window.innerWidth + 1,
  ), { message: 'The page must fit the viewport without horizontal scrolling' }).toBe(true)
}

async function expectOnScreen(target: Locator) {
  await expect(target).toBeVisible()
  await expect.poll(() => target.evaluate(element => {
    const bounds = element.getBoundingClientRect()
    const viewport = window.visualViewport
    const left = viewport?.offsetLeft ?? 0
    const top = viewport?.offsetTop ?? 0
    const right = left + (viewport?.width ?? window.innerWidth)
    const bottom = top + (viewport?.height ?? window.innerHeight)
    return bounds.left >= left - 1 && bounds.right <= right + 1 &&
      bounds.top >= top - 1 && bounds.bottom <= bottom + 1
  }), { message: 'The complete control must be inside the visible viewport' }).toBe(true)
}

async function expectMenuUsable(page: Page) {
  const menu = page.getByRole('menu')
  const remove = menu.getByRole('menuitem', { name: '删除' })
  await expectOnScreen(menu)
  await expectOnScreen(remove)
  await expect.poll(() => remove.evaluate(element => {
    const bounds = element.getBoundingClientRect()
    // A visible DOM node can still be covered by another stacking context.
    return element.contains(document.elementFromPoint(bounds.left + bounds.width / 2, bounds.top + bounds.height / 2))
  }), { message: 'The delete action must receive pointer/touch input' }).toBe(true)
}

async function openMenu(page: Page) {
  const trigger = page.getByRole('button', { name: '更多操作', exact: true })
  await trigger.scrollIntoViewIfNeeded()
  // Finish scrolling before opening: scrolling outside a menu dismisses it.
  await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))))
  await activate(trigger)
  await expect(trigger).toHaveAttribute('aria-expanded', 'true')
  await expectMenuUsable(page)
  return trigger
}

async function expectArticle(page: Page, id = 1) {
  await expect(page).toHaveURL(new RegExp(`/articles/${id}(?:\\?|$)`))
  await expect(page.getByRole('main', { name: '文章阅读器' }).getByRole('heading', { name: articles[id - 1].title, exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '更多操作', exact: true })).toBeVisible()
  await page.evaluate(() => document.fonts.ready)
}

test('anonymous homepage offers real samples and registration without horizontal overflow', async ({ page, app }) => {
  await page.goto('/')
  await expect(page).toHaveURL(/\/$/)
  await expect(page).toHaveTitle('中文 AI 摘要与个人 RSS 阅读台 - RSS Pal')
  await expect(page.getByRole('heading', { level: 1 })).toContainText('30 秒')
  await expectNoHorizontalOverflow(page)
  await expect(page.getByRole('link', { name: /浏览 6 组精选源/ })).toHaveAttribute('href', '/packs')
  const preview = page.getByRole('article', { name: '样例预览' })
  for (const sample of landingSamples) {
    await activate(page.getByRole('group', { name: '选择样例文章' }).getByRole('button', { name: new RegExp(sample.title) }))
    await expect(preview.getByRole('heading', { name: sample.title })).toBeVisible()
    await expect(preview.getByText(sample.conclusion)).toBeVisible()
    await activate(page.getByRole('button', { name: '原文对照' }))
    await expect(preview.getByText(sample.excerpt, { exact: true })).toBeVisible()
    await expect(preview.getByRole('link', { name: /阅读完整原文/ })).toHaveAttribute('href', sample.url)
    await expectNoHorizontalOverflow(page)
    await activate(page.getByRole('button', { name: 'AI 中文要点' }))
  }
  await expect(page.getByRole('link', { name: /免费注册并添加来源/ })).toHaveAttribute('href', '/register')
  expect(app.requests.some(request => request.path === '/api/auth/me')).toBe(false)
  await page.screenshot({ path: test.info().outputPath('landing.png'), fullPage: true })
})

test('authenticated homepage opens the existing article workspace', async ({ page, app }) => {
  await app.signIn()
  await page.goto('/')
  await expect(page).toHaveURL(/\/articles$/)
  await expect(page.getByRole('link', { name: articles[0].title, exact: true })).toBeVisible()
})

test('public registration and login share the same accessible visual shell', async ({ page }) => {
  await page.route('**/api/auth/methods', route => route.fulfill({ json: { public_registration: true, legacy_password: true, email: true, github: true, google: true, qq: true, apple: false } }))
  await page.route('**/api/auth/registration-config', route => route.fulfill({ json: { available: true, provider: 'tencent', site_key: 'page-ci' } }))
  await page.goto('/register?intent=use&share=s%3Ao6XKeCZTDZ22')
  await expect(page.getByRole('main').getByRole('heading', { level: 1, name: '注册 RSS Pal' })).toBeVisible()
  await expect(page.getByText('其他注册方式', { exact: true })).toBeVisible()
  await expect(page.getByText(/先完成安全验证，再查收 6 位邮箱验证码/)).toBeVisible()
  const codeBounds = (await page.getByLabel('邮箱验证码', { exact: true }).boundingBox())!
  const checkboxBounds = (await page.getByRole('checkbox', { name: '记住此设备 90 天' }).boundingBox())!
  expect(checkboxBounds.y).toBeGreaterThan(codeBounds.y + codeBounds.height)
  await expectNoHorizontalOverflow(page)
  await page.screenshot({ path: test.info().outputPath('register.png'), fullPage: true })
  await activate(page.getByRole('link', { name: '已有账号？登录' }))
  await expect(page).toHaveURL(/\/login\?intent=use&share=s%3Ao6XKeCZTDZ22/)
  await expect(page.getByRole('heading', { level: 1, name: '登录 RSS Pal' })).toBeVisible()
  await expect(page.getByText('其他登录方式', { exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: '免费注册' })).toBeVisible()
  await expectNoHorizontalOverflow(page)
  await page.screenshot({ path: test.info().outputPath('login.png'), fullPage: true })
})

test('login handles an error and opens the article list after successful submission', async ({ page, app }) => {
  await page.goto('/login')
  await expect(page.getByRole('heading', { name: '登录 RSS Pal' })).toBeVisible()
  await expectNoHorizontalOverflow(page)
  await page.getByLabel('用户名或邮箱', { exact: true }).fill(user.username)
  await page.getByLabel('密码', { exact: true }).fill('wrong-password')
  await activate(page.getByRole('button', { name: '登录', exact: true }))
  await expect(page.getByRole('alert')).toHaveText('账号或密码错误')
  await expect(page).toHaveURL(/\/login$/)

  await page.getByLabel('密码', { exact: true }).fill('page-ci-password')
  await activate(page.getByRole('button', { name: '登录', exact: true }))
  await expect(page).toHaveURL(/\/articles$/)
  await expect(page.getByRole('link', { name: articles[0].title, exact: true })).toBeVisible()
  await expectNoHorizontalOverflow(page)
  expect(app.requests.filter(request => request.path === '/api/auth/login').map(request => request.body)).toEqual([
    { username: user.username, password: 'wrong-password', remember: true },
    { username: user.username, password: 'page-ci-password', remember: true },
  ])
})

test('navigation opens an article and returns to the list on desktop and phone layouts', async ({ page, app }) => {
  await app.signIn()
  await page.goto('/articles')
  const list = page.locator('[aria-label="文章列表"]')
  await expect(list.getByRole('link', { name: articles[0].title, exact: true })).toBeVisible()
  if (page.viewportSize()!.width < 1200) {
    await activate(page.getByRole('button', { name: '导航与筛选' }))
    const navigation = page.getByRole('dialog', { name: '导航与阅读范围' })
    await expectOnScreen(navigation)
    await activate(navigation.getByRole('button', { name: '关闭导航' }))
    await expect(navigation).toBeHidden()
  } else {
    await expect(page.getByRole('complementary', { name: '导航与阅读范围' })).toBeVisible()
  }
  await activate(list.getByRole('link', { name: articles[0].title, exact: true }))
  await expectArticle(page)
  if (page.viewportSize()!.width < 768) await expect(list).toBeHidden()
  else await expect(list).toBeVisible()
  await expectNoHorizontalOverflow(page)
  await activate(page.getByRole('button', { name: '返回列表', exact: true }))
  await expect(page).toHaveURL(/\/articles$/)
  await expect(list.getByRole('link', { name: articles[0].title, exact: true })).toBeVisible()
})

test('article save and share controls work without leaving the reader', async ({ page, app }) => {
  await app.signIn()
  await page.goto('/articles/1')
  await expectArticle(page)
  const reader = page.getByRole('main', { name: '文章阅读器' })
  await activate(reader.getByRole('button', { name: '保存', exact: true }))
  await expect(reader.getByRole('button', { name: '已保存', exact: true })).toBeVisible()
  await activate(reader.getByRole('button', { name: '已保存', exact: true }))
  await expect(reader.getByRole('button', { name: '保存', exact: true })).toBeVisible()
  expect(app.requests.filter(request => request.path === '/api/preferences/save')).toEqual([
    { method: 'POST', path: '/api/preferences/save', body: { article_id: 1 } },
    { method: 'DELETE', path: '/api/preferences/save', body: { article_id: 1 } },
  ])

  await activate(page.getByRole('button', { name: '更多操作', exact: true }))
  await activate(page.getByRole('menuitem', { name: '分享', exact: true }))
  const dialog = page.getByRole('dialog')
  await expectOnScreen(dialog)
  await expect(dialog.getByText('正在加载分享链接…', { exact: true })).toBeHidden()
  await activate(dialog.getByRole('button', { name: '关闭', exact: true }))
  await expect(dialog).toBeHidden()
  await expect(page.getByRole('button', { name: '更多操作', exact: true })).toBeFocused()
  await expectArticle(page)
})

test('detail menu stays visible, Escape dismisses it, and delete targets the opened article', async ({ page, app }) => {
  await app.signIn()
  await page.goto('/articles/1')
  await expectArticle(page)
  const trigger = await openMenu(page)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('menu')).toBeHidden()
  await expect(trigger).toBeFocused()
  await expectArticle(page)
  expect(app.requests.filter(request => request.path.endsWith('/hide'))).toEqual([])

  await openMenu(page)
  await activate(page.getByRole('menuitem', { name: '删除' }))
  await expect(page.getByRole('menu')).toBeHidden()
  await expect.poll(() => app.requests.filter(request => request.path.endsWith('/hide'))).toEqual([
    { method: 'POST', path: '/api/articles/1/hide', body: null },
  ])
  await expect(page).not.toHaveURL(/\/articles\/1(?:\?|$)/)
})

test('detail menu fits narrow and landscape viewports and remains usable after resizing', async ({ page, app }) => {
  await app.signIn()
  await page.setViewportSize({ width: 320, height: 568 })
  await page.goto('/articles/1')
  await expectArticle(page)
  // This also exercises WebKit and Chromium at the smallest supported width.
  for (const viewport of [{ width: 320, height: 568 }, { width: 390, height: 844 }, { width: 844, height: 390 }]) {
    await page.setViewportSize(viewport)
    await expectNoHorizontalOverflow(page)
    await openMenu(page)
    await page.keyboard.press('Escape')
    await expect(page.getByRole('menu')).toBeHidden()
    await expectArticle(page)
  }

  await page.setViewportSize({ width: 320, height: 568 })
  await openMenu(page)
  await page.setViewportSize({ width: 390, height: 844 })
  await expectMenuUsable(page)
  await activate(page.getByRole('menuitem', { name: '删除' }))
  await expect(page).not.toHaveURL(/\/articles\/1(?:\?|$)/)
})

test('detail menu opens upward when its trigger is near the viewport bottom', async ({ page, app }) => {
  await app.signIn()
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/articles/1')
  await expectArticle(page)
  const trigger = page.getByRole('button', { name: '更多操作', exact: true })
  await trigger.scrollIntoViewIfNeeded()
  const initial = (await trigger.boundingBox())!
  // Change viewport height, never component styles, to leave too little room
  // below the actual toolbar. The menu must choose space above the trigger.
  await page.setViewportSize({ width: 390, height: Math.ceil(initial.y + initial.height + 12) })
  await page.evaluate(() => new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))))
  await expectOnScreen(trigger)
  await activate(trigger)
  await expectMenuUsable(page)
  await expect.poll(async () => {
    const anchor = (await trigger.boundingBox())!
    const menu = (await page.getByRole('menu').boundingBox())!
    return menu.y + menu.height <= anchor.y + 1
  }, { message: 'The menu must open above a trigger near the bottom edge' }).toBe(true)
})

test('public share shows content without login and explains expired links', async ({ page, app }) => {
  await page.goto('/share/page-ci-share')
  await expect(page.getByRole('heading', { name: articles[0].title, exact: true })).toBeVisible()
  await expect(page.getByRole('heading', { name: '浏览器验证正文 1', exact: true })).toBeVisible()
  await expect(page).toHaveTitle(`${articles[0].title} - RSS Pal`)
  await expectNoHorizontalOverflow(page)
  expect(app.requests.some(request => request.path === '/api/auth/me')).toBe(false)

  await page.goto('/share/expired')
  await expect(page.getByText('分享链接无效或已过期', { exact: true })).toBeVisible()
  await expectNoHorizontalOverflow(page)
})
