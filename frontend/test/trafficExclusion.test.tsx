import { render } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SiteTraffic from '../src/components/SiteTraffic'
import { emitFunnel, emitFunnelOnce, recordFunnelVisit } from '../src/utils/funnel'
import {
  NO_TRACK_COOKIE_NAME,
  UMAMI_DISABLED_STORAGE_KEY,
  isAutomatedBrowser,
  isTrafficCollectionExcluded,
  trackUmamiEvent,
} from '../src/utils/telemetry'

const TRAFFIC_URLS = ['/api/traffic/page-view', '/api/traffic/funnel', '/api/s/funnel']

function stubWebdriver(value: boolean | undefined) {
  Object.defineProperty(navigator, 'webdriver', { configurable: true, value })
}

function clearNoTrackCookie() {
  document.cookie = `${NO_TRACK_COOKIE_NAME}=; Path=/; Max-Age=0`
}

function trafficCalls(request: ReturnType<typeof vi.fn>) {
  return request.mock.calls.filter(([url]) => TRAFFIC_URLS.includes(String(url)))
}

function stubFetch() {
  const request = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', request)
  return request
}

beforeEach(() => {
  localStorage.clear()
  clearNoTrackCookie()
  stubWebdriver(false)
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  clearNoTrackCookie()
  stubWebdriver(false)
  delete window.umami
})

describe('automation detection', () => {
  it('only treats navigator.webdriver === true as automation', () => {
    expect(isAutomatedBrowser()).toBe(false)
    stubWebdriver(undefined)
    expect(isAutomatedBrowser()).toBe(false)
    stubWebdriver(true)
    expect(isAutomatedBrowser()).toBe(true)
    expect(isTrafficCollectionExcluded()).toBe(true)
  })

  it('flags admin sessions and explicit opt-outs but keeps normal visitors', () => {
    expect(isTrafficCollectionExcluded()).toBe(false)

    localStorage.setItem('user', JSON.stringify({ id: 2, is_admin: false }))
    expect(isTrafficCollectionExcluded()).toBe(false)

    localStorage.setItem('user', JSON.stringify({ id: 1, is_admin: true }))
    expect(isTrafficCollectionExcluded()).toBe(true)
    // Persisted markers keep later boots and other subdomains quiet as well.
    expect(localStorage.getItem(UMAMI_DISABLED_STORAGE_KEY)).toBe('1')
    expect(document.cookie).toContain(`${NO_TRACK_COOKIE_NAME}=1`)
  })
})

describe('first-party traffic collection gate', () => {
  it.each([
    ['cached admin session', () => localStorage.setItem('user', JSON.stringify({ id: 1, is_admin: true }))],
    ['umami.disabled marker', () => localStorage.setItem(UMAMI_DISABLED_STORAGE_KEY, '1')],
    ['rsspal_no_track=1 cookie', () => { document.cookie = `${NO_TRACK_COOKIE_NAME}=1; Path=/` }],
    ['automation browser', () => stubWebdriver(true)],
  ])('skips page views and funnel events for %s', (_label, prepare) => {
    prepare()
    const request = stubFetch()

    render(<MemoryRouter initialEntries={['/packs/chinese']}><SiteTraffic /></MemoryRouter>)

    expect(trafficCalls(request)).toHaveLength(0)
    expect(emitFunnel('public_view', 'landing')).toBe(false)
    expect(() => recordFunnelVisit('/articles/1', '', true)).not.toThrow()
    expect(trafficCalls(request)).toHaveLength(0)
    emitFunnelOnce('first_subscribe')
    expect(localStorage.getItem('rsspal.funnel.first_subscribe')).toBeNull()
    expect(trafficCalls(request)).toHaveLength(0)
  })

  it.each([
    ['cached admin session', () => localStorage.setItem('user', JSON.stringify({ id: 1, is_admin: true }))],
    ['automation browser', () => stubWebdriver(true)],
  ])('suppresses Umami events for %s', (_label, prepare) => {
    prepare()
    const track = vi.fn()
    window.umami = { track }
    trackUmamiEvent('funnel_public_view', { entry: 'landing' })
    expect(track).not.toHaveBeenCalled()
  })

  it('still records page views and funnel steps for anonymous readers', () => {
    const request = stubFetch()

    render(<MemoryRouter initialEntries={['/packs/chinese']}><SiteTraffic /></MemoryRouter>)

    expect(request.mock.calls.map(([url]) => url)).toEqual(['/api/traffic/funnel', '/api/traffic/page-view'])
    expect(emitFunnel('cta_click')).toBe(true)
    emitFunnelOnce('first_subscribe')
    expect(localStorage.getItem('rsspal.funnel.first_subscribe')).toBe('1')
  })

  it('still records for signed-in non-admin readers', () => {
    localStorage.setItem('user', JSON.stringify({ id: 2, is_admin: false }))
    const request = stubFetch()

    render(<MemoryRouter initialEntries={['/articles/42']}><SiteTraffic /></MemoryRouter>)
    recordFunnelVisit('/articles/42', '', true)

    expect(trafficCalls(request).length).toBeGreaterThan(0)
  })
})
