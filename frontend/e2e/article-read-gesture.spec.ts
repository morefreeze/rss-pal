import { articles, expect, test } from './fixtures'

test('a delayed release click cannot open the unread row that replaced a long-pressed article', async ({ page, context, browserName, app }, testInfo) => {
  test.skip(testInfo.project.name === 'desktop-chrome', 'Touch gesture regression')
  await app.signIn()
  let marked = false
  await page.route('**/api/articles?*', route => {
    const unread = new URL(route.request().url()).searchParams.get('unread') === 'true'
    return route.fulfill({ json: marked && unread ? articles.slice(1) : articles })
  })
  await page.route('**/api/articles/mark-read-range', route => {
    expect(route.request().postDataJSON()).toMatchObject({ anchor_id: 1, direction: 'single', unread: true })
    marked = true
    return route.fulfill({ json: { count: 1, article_ids: [1], undo_token: '' } })
  })
  await page.goto('/articles')
  await page.getByRole('checkbox', { name: '仅未读' }).check()
  const first = page.locator('[data-article-id="1"] [data-article-reader-link]')
  const second = page.locator('[data-article-id="2"] [data-article-reader-link]')
  await expect(first).toBeVisible()
  const firstHandle = (await first.elementHandle())!
  const bounds = (await first.boundingBox())!
  const point = { x: Math.round(bounds.x + 15), y: Math.round(bounds.y + bounds.height / 2) }
  const cdp = browserName === 'chromium' ? await context.newCDPSession(page) : null
  if (cdp) {
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [point] })
  } else {
    await firstHandle.dispatchEvent('touchstart', {
      touches: [{ identifier: 1, clientX: point.x, clientY: point.y }],
    })
  }
  await expect(first).toHaveCount(0)
  if (cdp) {
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
  } else {
    await firstHandle.dispatchEvent('touchend', {
      touches: [], changedTouches: [{ identifier: 1, clientX: point.x, clientY: point.y }],
    })
  }
  // Deliver a compatibility click where the finger was, even on engines that
  // drop it themselves when the touched node is removed. Exercise both the
  // framework handlers and native link default action rather than mouse.click,
  // which would start a new, intentional pointer interaction.
  const click = await second.evaluate(async (link, { x, y }) => {
    await new Promise(resolve => setTimeout(resolve, 600))
    const target = document.elementFromPoint(x, y)
    return {
      hitShiftedLink: target === link || link.contains(target),
      defaultPrevented: !target?.dispatchEvent(new MouseEvent('click', {
        bubbles: true, cancelable: true, detail: 1, clientX: x, clientY: y,
      })),
    }
  }, point)
  expect(click).toEqual({ hitShiftedLink: true, defaultPrevented: true })
  await expect(page).toHaveURL(/\/articles$/)
  await second.tap()
  await expect(page).toHaveURL(/\/articles\/2$/)
})
