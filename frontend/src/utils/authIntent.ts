import { findStarterPack } from '../data/starterPacks'

export type AuthIntent = (
  | { kind: 'use'; returnTo: '/articles' }
  | { kind: 'subscribe'; returnTo: '/feeds'; source: string }
  | { kind: 'capture'; returnTo: '/capture'; source: string }
  | { kind: 'pack'; returnTo: '/feeds'; pack: string }
) & { shareRef?: string }

const USE_INTENT: AuthIntent = { kind: 'use', returnTo: '/articles' }
const MAX_URL_LENGTH = 2048

function isIPLiteral(hostname: string): boolean {
  const host = hostname.replace(/^\[|\]$/g, '')
  return /^\d+\.\d+\.\d+\.\d+$/.test(host) || host.includes(':')
}

function isNonPublicHostname(hostname: string): boolean {
  const host = hostname.toLowerCase().replace(/^\[|\]$/g, '').replace(/\.+$/, '')
  if (host === 'localhost' || host.endsWith('.localhost')) return true

  if (/^\d+\.\d+\.\d+\.\d+$/.test(host)) {
    const octets = host.split('.').map(Number)
    if (octets.some(octet => octet < 0 || octet > 255)) return true
    const [a, b, c] = octets
    return a === 0
      || a === 10
      || a === 127
      || (a === 100 && b >= 64 && b <= 127)
      || (a === 169 && b === 254)
      || (a === 172 && b >= 16 && b <= 31)
      || (a === 192 && b === 0)
      || (a === 192 && b === 88 && c === 99)
      || (a === 192 && b === 168)
      || (a === 198 && (b === 18 || b === 19))
      || (a === 198 && b === 51 && c === 100)
      || (a === 203 && b === 0 && c === 113)
      || a >= 224
  }

  if (host.includes(':')) {
    if (host === '::' || host === '::1' || host.startsWith('::ffff:')) return true
    const first = Number.parseInt(host.split(':', 1)[0] || '0', 16)
    return (first & 0xfe00) === 0xfc00
      || (first & 0xffc0) === 0xfe80
      || (first & 0xff00) === 0xff00
      || host.startsWith('2001:db8:')
  }

  return false
}

/**
 * Returns the trimmed source only when it is safe to fetch as a public URL.
 * Keeping the caller's URL spelling (rather than URL.href) also makes encoding
 * predictable: authSearch is the only layer which percent-encodes it.
 */
export function safePublicSourceURL(rawURL?: string): string | null {
  const value = rawURL?.trim()
  if (!value || value.length > MAX_URL_LENGTH || value.startsWith('//')) return null

  let parsed: URL
  try {
    parsed = new URL(value)
  } catch {
    return null
  }

  if (!['http:', 'https:'].includes(parsed.protocol)) return null
  if (parsed.username || parsed.password) return null
  if (isNonPublicHostname(parsed.hostname) || isIPLiteral(parsed.hostname)) return null
  return value
}

function subscribePostAuthURL(source: string): string {
  return `/feeds?add=1&source=${encodeURIComponent(source)}`
}

function parseNavigationIntent(search: string): AuthIntent {
  // URLSearchParams deliberately tolerates broken percent escapes. Authentication
  // intent parsing must fail closed instead, so malformed input cannot be
  // normalized into a different fetch target.
  try {
    decodeURIComponent(search.replace(/\+/g, ' '))
  } catch {
    return USE_INTENT
  }

  const params = new URLSearchParams(search.startsWith('?') ? search.slice(1) : search)
  const kind = params.get('intent')
  if (params.getAll('intent').length !== 1 || (kind !== 'subscribe' && kind !== 'capture' && kind !== 'pack')) {
    return USE_INTENT
  }
  if (kind === 'pack') {
    const packs = params.getAll('pack')
    return packs.length === 1 && findStarterPack(packs[0])
      ? { kind, returnTo: '/feeds', pack: packs[0] } : USE_INTENT
  }
  const sources = params.getAll('source')
  if (sources.length !== 1) return USE_INTENT

  const source = safePublicSourceURL(sources[0])
  if (!source || (kind === 'subscribe' && subscribePostAuthURL(source).length > MAX_URL_LENGTH)) return USE_INTENT
  return kind === 'capture'
    ? { kind, returnTo: '/capture', source }
    : { kind, returnTo: '/feeds', source }
}

// Shape validation here is only for navigation; the server verifies signature
// and current share status before authorizing registration.
export function validShareRef(value?: string): string | undefined {
  if (!value || value.length > 256) return undefined
  return /^(s:[A-Za-z0-9]{12}|t:(?:[A-Za-z0-9]{8}|v1_[a-fA-F0-9]{32}_[A-Za-z0-9_-]{43}))$/.test(value) ? value : undefined
}

export function parseAuthIntent(search: string): AuthIntent {
  const intent = parseNavigationIntent(search)
  try { decodeURIComponent(search.replace(/\+/g, ' ')) } catch { return intent }
  const refs = new URLSearchParams(search).getAll('share')
  const shareRef = refs.length === 1 ? validShareRef(refs[0]) : undefined
  return shareRef ? { ...intent, shareRef } : intent
}

export function authSearch(intent: AuthIntent): string {
  const base = intent.kind === 'use' ? '?intent=use' : intent.kind === 'pack'
    ? `?intent=pack&pack=${encodeURIComponent(intent.pack)}` : `?intent=${intent.kind}&source=${encodeURIComponent(intent.source)}`
  const shareRef = validShareRef(intent.shareRef)
  return shareRef ? `${base}&share=${encodeURIComponent(shareRef)}` : base
}

export function postAuthURL(intent: AuthIntent): string {
  if (intent.kind === 'pack') return `/feeds?pack=${encodeURIComponent(intent.pack)}`
  if (intent.kind === 'capture') return `/capture?url=${encodeURIComponent(intent.source)}`
  return intent.kind === 'subscribe' ? subscribePostAuthURL(intent.source) : '/articles'
}

/** Keep both authentication entry points on the same normalized intent contract. */
export function authPath(page: 'login' | 'register', intent: AuthIntent): string {
  return `/${page}${authSearch(parseAuthIntent(authSearch(intent)))}`
}
