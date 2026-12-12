import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  buildCrossOriginIgnoreRegex,
  initWebAnalytics,
  isSameOriginUrl,
  resetTelemetryForTest,
  sanitizeTelemetryUrl,
  trackUmamiEvent,
} from '../src/utils/telemetry'

describe('web analytics telemetry loader', () => {
  const originalFetch = globalThis.fetch

  beforeEach(() => {
    resetTelemetryForTest()
    Object.defineProperty(navigator, 'doNotTrack', {
      configurable: true,
      value: '0',
    })
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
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
})
