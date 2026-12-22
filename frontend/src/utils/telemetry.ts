export interface UmamiClientConfig {
  enabled: boolean
  website_id?: string
  script_url?: string
  host_url?: string
  domains?: string
}

export interface RUMClientConfig {
  enabled: boolean
  id?: string
  host_url?: string
  env?: string
}

export interface TelemetryConfigResponse {
  umami?: UmamiClientConfig
  rum?: RUMClientConfig
}

type UmamiEventData = Record<string, string | number | boolean>

interface QueuedUmamiEvent {
  name: string
  data?: UmamiEventData
}

interface AegisConstructor {
  new (config: Record<string, unknown>): unknown
}

declare global {
  interface Window {
    umami?: {
      track?: (eventName: string, data?: UmamiEventData) => void
    }
  }
}

export const UMAMI_DISABLED_STORAGE_KEY = 'umami.disabled'
export const NO_TRACK_COOKIE_NAME = 'rsspal_no_track'
export const NO_TRACK_COOKIE_VALUE = '1'
const NO_TRACK_COOKIE_DOMAIN = '.morefreeze.top'
const NO_TRACK_COOKIE_MAX_AGE = 31536000

const MAX_QUEUED_EVENTS = 10
const SENSITIVE_PARAMS = new Set([
  'token',
  'code',
  'share',
  'share_ref',
  'key',
  'api_key',
  'apikey',
  'secret',
  'password',
  'ticket',
  'auth',
  'authorization',
])

let initPromise: Promise<void> | null = null
let umamiDisabled = false
let rumInitialized = false
let pendingUmamiEvents: QueuedUmamiEvent[] = []

export function buildNoTrackCookie(locationLike?: {
  hostname?: string
  protocol?: string
}): string {
  const loc = locationLike ?? (typeof window !== 'undefined' ? window.location : undefined)
  const hostname = (loc?.hostname ?? '').toLowerCase().replace(/\.$/, '')
  const isHttps = loc?.protocol === 'https:'
  const isMorefreezeHost = hostname === 'morefreeze.top' || hostname.endsWith('.morefreeze.top')

  const parts = [`${NO_TRACK_COOKIE_NAME}=${NO_TRACK_COOKIE_VALUE}`]
  if (isMorefreezeHost && isHttps) {
    parts.push(`Domain=${NO_TRACK_COOKIE_DOMAIN}`)
  }
  parts.push('Path=/', `Max-Age=${NO_TRACK_COOKIE_MAX_AGE}`, 'SameSite=Lax')
  if (isHttps) {
    parts.push('Secure')
  }
  return parts.join('; ')
}

export function hasNoTrackCookie(cookieHeader?: string): boolean {
  try {
    const raw = cookieHeader ?? (typeof document !== 'undefined' ? document.cookie : '')
    if (!raw) return false
    return raw.split(';').some(part => {
      const eqIndex = part.indexOf('=')
      if (eqIndex < 0) return false
      const name = part.slice(0, eqIndex).trim()
      const value = part.slice(eqIndex + 1).trim()
      return name === NO_TRACK_COOKIE_NAME && value === NO_TRACK_COOKIE_VALUE
    })
  } catch {
    return false
  }
}

function hasUmamiDisabledStorage(): boolean {
  try {
    if (typeof localStorage === 'undefined') return false
    const value = localStorage.getItem(UMAMI_DISABLED_STORAGE_KEY)
    return Boolean(value && value.trim())
  } catch {
    return false
  }
}

function isStoredAdminUser(): boolean {
  try {
    if (typeof localStorage === 'undefined') return false
    const raw = localStorage.getItem('user')
    if (!raw) return false
    const parsed = JSON.parse(raw) as { is_admin?: unknown } | null
    return parsed?.is_admin === true
  } catch {
    return false
  }
}

function persistAdminNoTrackMarkers(): void {
  // These markers only suppress frontend Umami analytics on admin devices and
  // are never used for authentication or authorization decisions.
  try {
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(UMAMI_DISABLED_STORAGE_KEY, '1')
    }
  } catch {
    // Storage may be blocked in restricted browser contexts.
  }
  try {
    if (typeof document !== 'undefined') {
      document.cookie = buildNoTrackCookie()
    }
  } catch {
    // Cookie writes must never interrupt user actions.
  }
}

function disableUmamiRuntime(): void {
  umamiDisabled = true
  pendingUmamiEvents = []
  if (typeof document !== 'undefined') {
    document.querySelectorAll('script[data-rsspal-umami="1"]').forEach(el => {
      const script = el as HTMLScriptElement
      script.onload = null
      script.onerror = null
      script.remove()
    })
  }
  if (typeof window !== 'undefined') {
    try {
      delete window.umami
    } catch {
      window.umami = undefined
    }
  }
}

export function disableUmamiForAdmin(): void {
  persistAdminNoTrackMarkers()
  disableUmamiRuntime()
}

export function syncAdminUmamiExclusion(user: { is_admin?: unknown } | null | undefined): void {
  if (user?.is_admin === true) {
    disableUmamiForAdmin()
  }
}

export function isUmamiExcluded(): boolean {
  return isTrafficCollectionExcluded()
}

/**
 * Headless / automation browsers (Playwright, Puppeteer, Selenium, `--headless`) report
 * `navigator.webdriver === true`. Acceptance probes and monitoring scripts must never
 * inflate either Umami or the self-hosted page-view / funnel tables.
 */
export function isAutomatedBrowser(): boolean {
  try {
    return typeof navigator !== 'undefined' && navigator.webdriver === true
  } catch {
    return false
  }
}

/**
 * Single gate shared by every analytics channel: Umami, Aegis and the first-party
 * `site_page_views` / `funnel_events` reporting paths. It covers administrator sessions,
 * explicit `umami.disabled` / `rsspal_no_track=1` opt-outs, and automation browsers.
 * Normal and incognito readers are never excluded.
 */
export function isTrafficCollectionExcluded(): boolean {
  if (isAutomatedBrowser()) return true
  if (isStoredAdminUser()) {
    persistAdminNoTrackMarkers()
    return true
  }
  return hasUmamiDisabledStorage() || hasNoTrackCookie()
}

function isSafeEndpoint(raw?: string): raw is string {
  if (!raw) return false
  const value = raw.trim()
  if (value.startsWith('/') && !value.startsWith('//')) return true
  try {
    const parsed = new URL(value)
    return parsed.protocol === 'https:' && Boolean(parsed.host)
  } catch {
    return false
  }
}

function isSafeHttpsUrl(raw?: string): raw is string {
  if (!raw) return false
  try {
    const parsed = new URL(raw.trim())
    return parsed.protocol === 'https:' && Boolean(parsed.host)
  } catch {
    return false
  }
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

export function buildCrossOriginIgnoreRegex(host: string): RegExp {
  return new RegExp(`^https?://(?!${escapeRegExp(host)}(?:/|$))`, 'i')
}

export function isSameOriginUrl(raw: unknown, currentOrigin: string): boolean {
  if (typeof raw !== 'string' || !raw.trim()) return true
  const value = raw.trim()
  if (value.startsWith('/') && !value.startsWith('//')) return true
  try {
    return new URL(value, currentOrigin).origin === currentOrigin
  } catch {
    return false
  }
}

export function sanitizeTelemetryUrl(raw: string, baseOrigin = 'https://rss.morefreeze.top'): string {
  try {
    const isRelative = raw.startsWith('/') && !raw.startsWith('//')
    const parsed = new URL(raw, baseOrigin)
    for (const key of Array.from(parsed.searchParams.keys())) {
      if (SENSITIVE_PARAMS.has(key.toLowerCase())) {
        parsed.searchParams.delete(key)
      }
    }
    if (isRelative) {
      return `${parsed.pathname}${parsed.search}${parsed.hash}`
    }
    return parsed.toString()
  } catch {
    return raw
  }
}

function sanitizeAegisPayload(payload: unknown, currentOrigin: string): unknown {
  if (!payload || typeof payload !== 'object') return payload
  const record = payload as Record<string, unknown>
  if (typeof record.url === 'string' && !isSameOriginUrl(record.url, currentOrigin)) {
    return false
  }
  if (typeof record.from === 'string') {
    record.from = sanitizeTelemetryUrl(record.from, currentOrigin)
  }
  if (typeof record.url === 'string') {
    record.url = sanitizeTelemetryUrl(record.url, currentOrigin)
  }
  return record
}

function flushPendingUmamiEvents() {
  if (umamiDisabled || isUmamiExcluded()) {
    disableUmamiRuntime()
    return
  }
  if (!pendingUmamiEvents.length) return
  const tracker = typeof window !== 'undefined' ? window.umami?.track : undefined
  if (typeof tracker !== 'function') return
  const queued = pendingUmamiEvents
  pendingUmamiEvents = []
  for (const item of queued) {
    try {
      tracker(item.name, item.data)
    } catch {
      // Telemetry must never interrupt user actions.
    }
  }
}

export function trackUmamiEvent(name: string, data?: UmamiEventData): void {
  if (!name) return
  if (umamiDisabled || isUmamiExcluded()) {
    disableUmamiRuntime()
    return
  }
  try {
    if (typeof window !== 'undefined' && typeof window.umami?.track === 'function') {
      window.umami.track(name, data)
      return
    }
    if (pendingUmamiEvents.length < MAX_QUEUED_EVENTS) {
      pendingUmamiEvents.push({ name, data })
    }
  } catch {
    // Telemetry must never interrupt user actions.
  }
}

function loadUmamiScript(config: UmamiClientConfig): void {
  if (
    umamiDisabled ||
    isUmamiExcluded() ||
    !config.enabled ||
    !config.website_id ||
    !isSafeEndpoint(config.script_url) ||
    !isSafeEndpoint(config.host_url)
  ) {
    disableUmamiRuntime()
    return
  }

  if (typeof document === 'undefined') return
  if (document.querySelector('script[data-rsspal-umami="1"]')) {
    flushPendingUmamiEvents()
    return
  }

  const script = document.createElement('script')
  script.defer = true
  script.src = config.script_url
  script.dataset.rsspalUmami = '1'
  script.dataset.websiteId = config.website_id
  script.dataset.hostUrl = config.host_url
  if (config.domains) {
    script.dataset.domains = config.domains
  }
  script.onload = () => flushPendingUmamiEvents()
  script.onerror = () => {
    pendingUmamiEvents = []
  }
  document.head.appendChild(script)
}

async function loadTencentRUM(
  config: RUMClientConfig,
  loader?: () => Promise<{ default: AegisConstructor }>,
): Promise<void> {
  if (rumInitialized || !config.enabled || !config.id || !isSafeHttpsUrl(config.host_url)) {
    return
  }
  rumInitialized = true
  try {
    const mod = loader ? await loader() : ((await import('aegis-web-sdk')) as unknown as { default: AegisConstructor })
    const AegisCtor = mod?.default
    if (typeof AegisCtor !== 'function') {
      rumInitialized = false
      return
    }
    const currentOrigin = window.location.origin
    const ignoreHackReg = buildCrossOriginIgnoreRegex(window.location.host)
    new AegisCtor({
      id: config.id,
      hostUrl: config.host_url,
      env: config.env || 'production',
      spa: true,
      reportApiSpeed: true,
      reportAssetSpeed: true,
      api: {
        apiDetail: false,
        reportRequest: false,
        ignoreHackReg,
      },
      beforeReport: (log: unknown) => sanitizeAegisPayload(log, currentOrigin),
      beforeReportSpeed: (speed: unknown) => sanitizeAegisPayload(speed, currentOrigin),
    })
  } catch {
    rumInitialized = false
  }
}

export function initWebAnalytics(options?: {
  loadAegis?: () => Promise<{ default: AegisConstructor }>
}): Promise<void> {
  if (isUmamiExcluded()) {
    disableUmamiRuntime()
  }
  if (initPromise) return initPromise

  initPromise = fetch('/api/public/telemetry-config', {
    method: 'GET',
    credentials: 'omit',
    referrerPolicy: 'no-referrer',
  })
    .then(async res => {
      if (!res.ok) {
        umamiDisabled = true
        pendingUmamiEvents = []
        return
      }
      const data = (await res.json()) as TelemetryConfigResponse
      if (data.umami && !umamiDisabled && !isUmamiExcluded()) {
        loadUmamiScript(data.umami)
      } else {
        disableUmamiRuntime()
      }
      if (data.rum) {
        await loadTencentRUM(data.rum, options?.loadAegis)
      }
    })
    .catch(() => {
      umamiDisabled = true
      pendingUmamiEvents = []
    })

  return initPromise
}

export function resetTelemetryForTest(): void {
  initPromise = null
  umamiDisabled = false
  rumInitialized = false
  pendingUmamiEvents = []
  if (typeof document !== 'undefined') {
    document.querySelectorAll('script[data-rsspal-umami="1"]').forEach(el => {
      const script = el as HTMLScriptElement
      script.onload = null
      script.onerror = null
      script.remove()
    })
    try {
      document.cookie = `${NO_TRACK_COOKIE_NAME}=; Path=/; Max-Age=0`
      document.cookie = `${NO_TRACK_COOKIE_NAME}=; Domain=${NO_TRACK_COOKIE_DOMAIN}; Path=/; Max-Age=0`
    } catch {
      // Ignore cookie reset errors in restricted environments.
    }
  }
  if (typeof localStorage !== 'undefined') {
    try {
      localStorage.removeItem(UMAMI_DISABLED_STORAGE_KEY)
    } catch {
      // Ignore storage reset errors in restricted environments.
    }
  }
  if (typeof window !== 'undefined') {
    delete window.umami
  }
}
