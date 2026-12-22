import { expect, test, user } from './fixtures'

// The page CI fixture emulates a human visitor (`navigator.webdriver` is forced to false) so the
// rest of the suite can assert analytics behavior. These cases opt back into automation signals
// and must never reach the first-party traffic endpoints.

const trafficRequests = (app: { requests: { path: string }[] }) =>
  app.requests.filter(request => request.path === '/api/traffic/page-view' || request.path === '/api/traffic/funnel')

test('automation browsers report no first-party traffic', async ({ page, app }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'webdriver', { configurable: true, get: () => true })
  })
  await page.goto('/packs/engineering')
  await expect(page.getByRole('heading', { name: '4 个精选源' })).toBeVisible()
  expect(await page.evaluate(() => navigator.webdriver)).toBe(true)
  expect(trafficRequests(app)).toEqual([])
})

test('administrator sessions report no first-party traffic', async ({ page, context, app }) => {
  await context.addInitScript(admin => localStorage.setItem('user', JSON.stringify(admin)), { ...user, is_admin: true })
  await page.goto('/packs')
  await expect(page.getByRole('button', { name: '一键订阅这组源', exact: true }).first()).toBeVisible()
  expect(trafficRequests(app)).toEqual([])
})

test('anonymous readers still report landing views and funnel steps', async ({ page, app }) => {
  await page.goto('/packs')
  await expect.poll(() => trafficRequests(app).map(request => request.path)).toContain('/api/traffic/page-view')
  await expect.poll(() => trafficRequests(app).map(request => request.path)).toContain('/api/traffic/funnel')
})
