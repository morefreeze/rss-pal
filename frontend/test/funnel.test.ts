import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { emitFunnel, emitFunnelOnce, recordFunnelVisit, rememberFunnelEntry } from '../src/utils/funnel'

const request = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
beforeEach(() => { localStorage.clear(); request.mockClear(); vi.stubGlobal('fetch', request) })
afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks() })
const events = () => request.mock.calls.map(([, options]) => JSON.parse(options.body))

it.each(['/packs', '/packs/', '/packs/chinese', '/packs/engineering', '/packs/product/'])('attributes public pack visits to landing without collecting the slug: %s', path => {
  recordFunnelVisit(path, '?private=hidden', false)
  expect(events()).toHaveLength(1)
  expect(events()[0]).toMatchObject({ step: 'public_view', entry: 'landing' })
  recordFunnelVisit(path, '', true)
  expect(events()).toHaveLength(1)
  expect(JSON.stringify(events())).not.toContain('packs')
  expect(rememberFunnelEntry('/register', '?intent=pack&pack=chinese')).toBe('landing')
})

it('preserves first touch across registration and sends only anonymous allowlisted fields', () => {
  rememberFunnelEntry('/', '')
  emitFunnel('public_view', 'landing')
  rememberFunnelEntry('/register', '?share=s:secret')
  emitFunnel('register_success')
  expect(events().map(e => e.entry)).toEqual(['landing', 'landing'])
  expect(events()[1].visitor).toBe(events()[0].visitor)
  expect(Object.keys(events()[0]).sort()).toEqual(['entry', 'event', 'step', 'visitor'])
  expect(request.mock.calls[0][1]).toMatchObject({ credentials: 'omit', keepalive: true, referrerPolicy: 'no-referrer' })
  expect(JSON.stringify(events())).not.toContain('secret')
})

it.each(['/register', '/login'])('recognizes a cross-subdomain share arrival at %s', path => {
  expect(rememberFunnelEntry(path, '?share=s:private&intent=subscribe')).toBe('share')
  emitFunnel('register_success')
  expect(events()[0].entry).toBe('share')
})

it('routes short-host events through the existing public proxy', () => {
  vi.stubGlobal('window', { crypto, location: { hostname: 'r.morefreeze.top', pathname: '/abc', search: '' } })
  emitFunnel('public_view', 'share')
  expect(request.mock.calls[0][0]).toBe('/api/s/funnel')
  expect(events()[0].entry).toBe('share')
})

it('records first subscription and first read once, then return once per UTC day after 20 hours', () => {
  const first = Date.parse('2026-12-01T10:00:00Z')
  emitFunnelOnce('first_subscribe'); emitFunnelOnce('first_subscribe')
  recordFunnelVisit('/articles/1', '', false, first)
  recordFunnelVisit('/articles/1', '', true, first)
  recordFunnelVisit('/articles/2', '', true, first + 1000)
  recordFunnelVisit('/feeds', '', true, first + 19 * 3600000)
  recordFunnelVisit('/feeds', '', true, first + 20 * 3600000)
  recordFunnelVisit('/articles/2', '', true, first + 21 * 3600000)
  recordFunnelVisit('/articles', '', true, first + 48 * 3600000)
  expect(events().map(e => e.step)).toEqual(['first_subscribe', 'first_read', 'd1_return', 'd1_return'])
})

it('honors Do Not Track without writing anonymous storage', () => {
  vi.stubGlobal('navigator', { doNotTrack: '1' })
  rememberFunnelEntry('/', ''); emitFunnel('cta_click'); emitFunnelOnce('first_subscribe'); recordFunnelVisit('/articles/1', '', true)
  expect(localStorage.length).toBe(0)
  expect(request).not.toHaveBeenCalled()
})

it('fails silently when storage is blocked or the network rejects', async () => {
  request.mockRejectedValueOnce(new Error('offline'))
  expect(() => emitFunnel('cta_click')).not.toThrow()
  await Promise.resolve()
  vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('blocked') })
  expect(() => { emitFunnelOnce('first_subscribe'); recordFunnelVisit('/articles/1', '', true) }).not.toThrow()
})
