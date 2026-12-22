import { isTrafficCollectionExcluded, trackUmamiEvent } from './telemetry'

export type FunnelEntry = 'landing' | 'share' | 'direct' | 'other'
export type FunnelStep = 'public_view' | 'cta_click' | 'register_success' | 'first_subscribe' | 'first_read' | 'd1_return'

const visitorKey = 'rsspal.traffic.visitor'
const entryKey = 'rsspal.funnel.entry'
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const enabled = () => !!window.crypto?.randomUUID
const isLandingPage = (path: string) => path === '/' || /^\/packs(?:\/[^/]+)?\/?$/.test(path)

// Persist only the category, never the share reference, URL or account identity.
export function rememberFunnelEntry(pathname = window.location.pathname, search = window.location.search, hint?: FunnelEntry): FunnelEntry {
  if (!enabled()) return hint ?? 'direct'
  try {
    const saved = localStorage.getItem(entryKey)
    if (saved && ['landing', 'share', 'direct', 'other'].includes(saved)) return saved as FunnelEntry
    const share = window.location.hostname === 'r.morefreeze.top' || /^\/share\/[^/]+\/?$/.test(pathname)
      || (/^\/(register|login)\/?$/.test(pathname) && !!new URLSearchParams(search).get('share'))
    const entry = share ? 'share' : hint ?? (isLandingPage(pathname) ? 'landing' : 'direct')
    localStorage.setItem(entryKey, entry)
    return entry
  } catch { return hint ?? 'direct' }
}

export function emitFunnel(step: FunnelStep, entry?: FunnelEntry): boolean {
  if (!enabled() || isTrafficCollectionExcluded()) return false
  try {
    let visitor = localStorage.getItem(visitorKey)
    if (!visitor || !uuid.test(visitor)) {
      visitor = window.crypto.randomUUID()
      localStorage.setItem(visitorKey, visitor)
    }
    const attribution = rememberFunnelEntry(undefined, undefined, entry)
    void fetch(window.location.hostname === 'r.morefreeze.top' ? '/api/s/funnel' : '/api/traffic/funnel', {
      method: 'POST', credentials: 'omit', keepalive: true, referrerPolicy: 'no-referrer',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ event: window.crypto.randomUUID(), visitor, step, entry: attribution }),
    }).catch(() => {})
    trackUmamiEvent(`funnel_${step}`, { entry: attribution })
    return true
  } catch { return false }
}

export function emitFunnelOnce(step: 'first_subscribe') {
  if (!enabled()) return
  try {
    const key = `rsspal.funnel.${step}`
    if (!localStorage.getItem(key) && emitFunnel(step)) localStorage.setItem(key, '1')
  } catch { /* Storage and telemetry must never block the user's action. */ }
}

export function recordFunnelVisit(pathname: string, search: string, authenticated: boolean, now = Date.now()) {
  if (!enabled() || isTrafficCollectionExcluded()) return
  try {
    rememberFunnelEntry(pathname, search)
    if (!authenticated && (isLandingPage(pathname) || /^\/share\/[^/]+\/?$/.test(pathname))) emitFunnel('public_view')
    if (!authenticated) return
    const key = 'rsspal.funnel.first_read_at'
    const first = Number(localStorage.getItem(key))
    if (!first && /^\/articles\/\d+\/?$/.test(pathname)) {
      if (emitFunnel('first_read')) localStorage.setItem(key, String(now))
    } else if (first > 0 && now - first >= 20 * 60 * 60 * 1000) {
      const day = new Date(now).toISOString().slice(0, 10)
      if (localStorage.getItem('rsspal.funnel.d1_return_day') !== day && emitFunnel('d1_return')) {
        localStorage.setItem('rsspal.funnel.d1_return_day', day)
      }
    }
  } catch { /* Best effort, anonymous measurement. */ }
}
