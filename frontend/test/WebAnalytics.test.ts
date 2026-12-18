import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { persistAccountSession } from '../src/api/accountAuth'
import { logout } from '../src/api/client'
import {
  NO_TRACK_COOKIE_NAME,
  UMAMI_DISABLED_STORAGE_KEY,
  buildCrossOriginIgnoreRegex,
  buildNoTrackCookie,
  disableUmamiForAdmin,
  hasNoTrackCookie,
  initWebAnalytics,
  isSameOriginUrl,
  resetTelemetryForTest,
  sanitizeTelemetryUrl,
  syncAdminUmamiExclusion,
  trackUmamiEvent,
} from '../src/utils/telemetry'

function mockTelemetryFetch(overrides?: { umamiEnabled?: boolean; rumEnabled?: boolean }) {
  const umamiEnabled = overrides?.umamiEnabled ?? true
  const rumEnabled = overrides?.rumEnabled ?? false
  const fetchMock = vi.fn().mockResolvedValue({
    ok: true,
    json: async () => ({
      umami: {
        enabled: umamiEnabled,
        website_id: '550e8400-e29b-41d4-a716-446655440000',
        script_url: '/u/s.js',
        host_url: '/u',
        domains: 'rss.morefreeze.top,r.morefreeze.top',
      },
      rum: rumEnabled
        ? {
            enabled: true,
            id: 'XVDLdIgKkw10evRRRO',
            host_url: 'https://rumt-zh.com',
            env: 'production',
          }
        : { enabled: false },
    }),
  })
  globalThis.fetch = fetchMock as unknown as typeof fetch
  return fetchMock
}

describe('web analytics telemetry loader', () => {
  const originalFetch = globalThis.fetch

  beforeEach(() => {
    localStorage.clear()
    resetTelemetryForTest()
    Object.defineProperty(navigator, 'doNotTrack', {
      configurable: true,
      value: '0',
    })
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
    localStorage.clear()
    resetTelemetryForTest()
    vi.restoreAllMocks()
  })

  it('initializes telemetry even when browser Do Not Track is set to 1', async () => {
    Object.defineProperty(navigator, 'doNotTrack', {
      configurable: true,
      value: '1',
    })
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        umami: {
          enabled: true,
          website_id: '550e8400-e29b-41d4-a716-446655440000',
          script_url: '/u/s.js',
          host_url: '/u',
        },
        rum: { enabled: false },
      }),
    })
    globalThis.fetch = fetchMock as unknown as typeof fetch

    await initWebAnalytics()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const script = document.querySelector('script[data-rsspal-umami="1"]') as HTMLScriptElement | null
    expect(script).not.toBeNull()
    expect(script?.dataset.doNotTrack).toBeUndefined()
  })

  it('injects first-party Umami script once, flushes queued events, and initializes Aegis with privacy guards', async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        umami: {
          enabled: true,
          website_id: '550e8400-e29b-41d4-a716-446655440000',
          script_url: '/u/s.js',
          host_url: '/u',
          domains: 'rss.morefreeze.top,r.morefreeze.top',
        },
        rum: {
          enabled: true,
          id: 'XVDLdIgKkw10evRRRO',
          host_url: 'https://rumt-zh.com',
          env: 'production',
        },
      }),
    })
    globalThis.fetch = fetchMock as unknown as typeof fetch

    const aegisCalls: Record<string, unknown>[] = []
    class FakeAegis {
      constructor(cfg: Record<string, unknown>) {
        aegisCalls.push(cfg)
      }
    }

    // Queue an event before the Umami script loads.
    trackUmamiEvent('funnel_public_view', { entry: 'landing' })

    await initWebAnalytics({ loadAegis: async () => ({ default: FakeAegis }) })
    await initWebAnalytics({ loadAegis: async () => ({ default: FakeAegis }) })

    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/public/telemetry-config',
      expect.objectContaining({ method: 'GET', credentials: 'omit' }),
    )

    const scripts = document.querySelectorAll('script[data-rsspal-umami="1"]')
    expect(scripts).toHaveLength(1)
    const script = scripts[0] as HTMLScriptElement
    expect(script.getAttribute('src')).toBe('/u/s.js')
    expect(script.dataset.websiteId).toBe('550e8400-e29b-41d4-a716-446655440000')
    expect(script.dataset.hostUrl).toBe('/u')
    expect(script.dataset.domains).toBe('rss.morefreeze.top,r.morefreeze.top')
    expect(script.dataset.doNotTrack).toBeUndefined()

    const umamiTrack = vi.fn()
    window.umami = { track: umamiTrack }
    script.onload?.(new Event('load'))
    expect(umamiTrack).toHaveBeenCalledWith('funnel_public_view', { entry: 'landing' })

    expect(aegisCalls).toHaveLength(1)
    const cfg = aegisCalls[0]
    expect(cfg.id).toBe('XVDLdIgKkw10evRRRO')
    expect(cfg.hostUrl).toBe('https://rumt-zh.com')
    expect(cfg.spa).toBe(true)
    expect(cfg.reportApiSpeed).toBe(true)
    expect(cfg.reportAssetSpeed).toBe(true)
    const apiCfg = cfg.api as Record<string, unknown>
    expect(apiCfg.apiDetail).toBe(false)
    expect(apiCfg.reportRequest).toBe(false)
    expect(apiCfg.ignoreHackReg).toBeInstanceOf(RegExp)

    // Cross-origin personal AI calls are dropped by beforeReport / beforeReportSpeed.
    const beforeReportSpeed = cfg.beforeReportSpeed as (payload: unknown) => unknown
    expect(beforeReportSpeed({ url: 'https://api.openai.com/v1/chat/completions' })).toBe(false)
    const sanitized = beforeReportSpeed({
      url: `${window.location.origin}/api/articles?utm_source=v2ex&token=secret123`,
    }) as Record<string, unknown>
    expect(sanitized.url).toBe(`${window.location.origin}/api/articles?utm_source=v2ex`)
  })

  it('keeps cross-origin ignore regex and URL sanitizer accurate', () => {
    const regex = buildCrossOriginIgnoreRegex('rss.morefreeze.top')
    expect(regex.test('https://api.anthropic.com/v1/messages')).toBe(true)
    expect(regex.test('https://rss.morefreeze.top.evil.example/v1')).toBe(true)
    expect(regex.test('https://rss.morefreeze.top/api/articles')).toBe(false)
    expect(regex.test('/api/articles')).toBe(false)

    expect(isSameOriginUrl('/api/articles', 'https://rss.morefreeze.top')).toBe(true)
    expect(isSameOriginUrl('https://api.openai.com/v1', 'https://rss.morefreeze.top')).toBe(false)

    expect(
      sanitizeTelemetryUrl('https://rss.morefreeze.top/register?utm_source=zhihu&share=s:abc&code=123456'),
    ).toBe('https://rss.morefreeze.top/register?utm_source=zhihu')
  })

  it('fails silently when config endpoint returns an error', async () => {
    globalThis.fetch = vi.fn().mockRejectedValue(new Error('network')) as unknown as typeof fetch
    await expect(initWebAnalytics()).resolves.toBeUndefined()
    expect(document.querySelector('script[data-rsspal-umami="1"]')).toBeNull()
  })

  it.each(['1', 'true'])('skips Umami loading and event tracking when localStorage umami.disabled=%s', async value => {
    localStorage.setItem(UMAMI_DISABLED_STORAGE_KEY, value)
    mockTelemetryFetch({ umamiEnabled: true, rumEnabled: true })

    const aegisCalls: Record<string, unknown>[] = []
    class FakeAegis {
      constructor(cfg: Record<string, unknown>) {
        aegisCalls.push(cfg)
      }
    }

    const umamiTrack = vi.fn()
    window.umami = { track: umamiTrack }
    trackUmamiEvent('funnel_public_view', { entry: 'landing' })

    await initWebAnalytics({ loadAegis: async () => ({ default: FakeAegis }) })

    expect(document.querySelector('script[data-rsspal-umami="1"]')).toBeNull()
    expect(window.umami).toBeUndefined()
    expect(umamiTrack).not.toHaveBeenCalled()
    expect(aegisCalls).toHaveLength(1)

    // Subsequent events are also dropped even if window.umami were restored.
    window.umami = { track: umamiTrack }
    trackUmamiEvent('funnel_cta_click', { entry: 'landing' })
    expect(umamiTrack).not.toHaveBeenCalled()
  })

  it('skips Umami loading when rsspal_no_track=1 cookie is present and ignores lookalike cookies', async () => {
    expect(hasNoTrackCookie('other_rsspal_no_track=1; rsspal_no_track=0')).toBe(false)
    expect(hasNoTrackCookie('foo=bar; rsspal_no_track=1; baz=qux')).toBe(true)

    document.cookie = `${NO_TRACK_COOKIE_NAME}=1; Path=/`
    mockTelemetryFetch({ umamiEnabled: true })

    trackUmamiEvent('funnel_public_view', { entry: 'share' })
    await initWebAnalytics()

    expect(document.querySelector('script[data-rsspal-umami="1"]')).toBeNull()
    const umamiTrack = vi.fn()
    window.umami = { track: umamiTrack }
    trackUmamiEvent('funnel_cta_click', { entry: 'share' })
    expect(umamiTrack).not.toHaveBeenCalled()
  })

  it('auto-persists umami.disabled and cookie and skips Umami when cached user is admin, while allowing normal users', async () => {
    localStorage.setItem('user', JSON.stringify({ id: 2, username: 'reader', is_admin: false }))
    mockTelemetryFetch({ umamiEnabled: true })

    await initWebAnalytics()
    expect(document.querySelector('script[data-rsspal-umami="1"]')).not.toBeNull()
    expect(localStorage.getItem(UMAMI_DISABLED_STORAGE_KEY)).toBeNull()
    expect(hasNoTrackCookie()).toBe(false)

    // Switch to cached admin user on a fresh boot.
    resetTelemetryForTest()
    localStorage.setItem('user', JSON.stringify({ id: 1, username: 'admin', is_admin: true }))
    mockTelemetryFetch({ umamiEnabled: true })

    await initWebAnalytics()
    expect(document.querySelector('script[data-rsspal-umami="1"]')).toBeNull()
    expect(localStorage.getItem(UMAMI_DISABLED_STORAGE_KEY)).toBe('1')
    expect(hasNoTrackCookie()).toBe(true)
  })

  it('tears down already-loaded Umami script and window.umami when admin status is confirmed mid-session', async () => {
    mockTelemetryFetch({ umamiEnabled: true })
    await initWebAnalytics()

    const script = document.querySelector('script[data-rsspal-umami="1"]')
    expect(script).not.toBeNull()
    const umamiTrack = vi.fn()
    window.umami = { track: umamiTrack }

    // Non-admin confirmation must not disable Umami.
    syncAdminUmamiExclusion({ is_admin: false })
    expect(document.querySelector('script[data-rsspal-umami="1"]')).not.toBeNull()
    expect(window.umami).toBeDefined()

    // Admin confirmation persists markers and removes script + window.umami.
    syncAdminUmamiExclusion({ is_admin: true })
    expect(localStorage.getItem(UMAMI_DISABLED_STORAGE_KEY)).toBe('1')
    expect(hasNoTrackCookie()).toBe(true)
    expect(document.querySelector('script[data-rsspal-umami="1"]')).toBeNull()
    expect(window.umami).toBeUndefined()

    window.umami = { track: umamiTrack }
    trackUmamiEvent('funnel_first_read', { entry: 'landing' })
    expect(umamiTrack).not.toHaveBeenCalled()
  })

  it('aborts Umami injection if admin exclusion triggers while telemetry-config fetch is in flight', async () => {
    let resolveFetch!: (value: unknown) => void
    globalThis.fetch = vi.fn().mockImplementation(
      () =>
        new Promise(resolve => {
          resolveFetch = resolve
        }),
    ) as unknown as typeof fetch

    const init = initWebAnalytics()
    disableUmamiForAdmin()
    resolveFetch({
      ok: true,
      json: async () => ({
        umami: {
          enabled: true,
          website_id: '550e8400-e29b-41d4-a716-446655440000',
          script_url: '/u/s.js',
          host_url: '/u',
        },
        rum: { enabled: false },
      }),
    })
    await init

    expect(document.querySelector('script[data-rsspal-umami="1"]')).toBeNull()
  })

  it('builds cross-subdomain Secure cookie attributes on *.morefreeze.top HTTPS and degrades safely on localhost/HTTP', () => {
    const prodMain = buildNoTrackCookie({ hostname: 'rss.morefreeze.top', protocol: 'https:' })
    expect(prodMain).toContain('rsspal_no_track=1')
    expect(prodMain).toContain('Domain=.morefreeze.top')
    expect(prodMain).toContain('Path=/')
    expect(prodMain).toContain('Max-Age=31536000')
    expect(prodMain).toContain('SameSite=Lax')
    expect(prodMain).toContain('Secure')

    const prodShort = buildNoTrackCookie({ hostname: 'R.MOREFREEZE.TOP.', protocol: 'https:' })
    expect(prodShort).toContain('Domain=.morefreeze.top')
    expect(prodShort).toContain('Secure')

    const localHttp = buildNoTrackCookie({ hostname: 'localhost', protocol: 'http:' })
    expect(localHttp).toContain('rsspal_no_track=1')
    expect(localHttp).toContain('Path=/')
    expect(localHttp).toContain('Max-Age=31536000')
    expect(localHttp).toContain('SameSite=Lax')
    expect(localHttp).not.toContain('Domain=')
    expect(localHttp).not.toContain('Secure')

    const nonHttpsProd = buildNoTrackCookie({ hostname: 'rss.morefreeze.top', protocol: 'http:' })
    expect(nonHttpsProd).not.toContain('Domain=')
    expect(nonHttpsProd).not.toContain('Secure')

    const lookalikeHost = buildNoTrackCookie({ hostname: 'evilmorefreeze.top', protocol: 'https:' })
    expect(lookalikeHost).not.toContain('Domain=.morefreeze.top')
    expect(lookalikeHost).toContain('Secure')
  })

  it('keeps admin Umami exclusion markers after logout', async () => {
    localStorage.setItem('token', 'admin-jwt')
    localStorage.setItem('user', JSON.stringify({ id: 1, username: 'admin', is_admin: true }))
    disableUmamiForAdmin()

    await logout()

    expect(localStorage.getItem('token')).toBeNull()
    expect(localStorage.getItem('user')).toBeNull()
    expect(localStorage.getItem(UMAMI_DISABLED_STORAGE_KEY)).toBe('1')
    expect(hasNoTrackCookie()).toBe(true)
  })

  it('persists Umami exclusion markers and tears down script when persistAccountSession saves an admin session', async () => {
    mockTelemetryFetch({ umamiEnabled: true })
    await initWebAnalytics()
    expect(document.querySelector('script[data-rsspal-umami="1"]')).not.toBeNull()
    window.umami = { track: vi.fn() }

    persistAccountSession({
      token: 'admin-jwt',
      user: { id: 1, username: 'admin', is_admin: true },
    })

    expect(localStorage.getItem(UMAMI_DISABLED_STORAGE_KEY)).toBe('1')
    expect(hasNoTrackCookie()).toBe(true)
    expect(document.querySelector('script[data-rsspal-umami="1"]')).toBeNull()
    expect(window.umami).toBeUndefined()
  })
})
