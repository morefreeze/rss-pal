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

function isTelemetryBlocked(): boolean {
  try {
    return typeof navigator !== 'undefined' && navigator.doNotTrack === '1'
  } catch {
    return false
  }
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
  if (isTelemetryBlocked() || umamiDisabled || !name) return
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
    !config.enabled ||
    !config.website_id ||
    !isSafeEndpoint(config.script_url) ||
    !isSafeEndpoint(config.host_url)
  ) {
    umamiDisabled = true
    pendingUmamiEvents = []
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
  script.dataset.doNotTrack = 'true'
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
  if (initPromise) return initPromise
  if (isTelemetryBlocked()) {
    umamiDisabled = true
    pendingUmamiEvents = []
    initPromise = Promise.resolve()
    return initPromise
  }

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
      if (data.umami) {
        loadUmamiScript(data.umami)
      } else {
        umamiDisabled = true
        pendingUmamiEvents = []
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
    document.querySelectorAll('script[data-rsspal-umami="1"]').forEach(el => el.remove())
  }
  if (typeof window !== 'undefined') {
    delete window.umami
  }
}
