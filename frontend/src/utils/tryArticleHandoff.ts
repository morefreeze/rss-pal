import { safePublicSourceURL } from './authIntent'

const PENDING_TRY_KEY = 'rsspal:pending-try-article'
const PENDING_TRY_TTL_MS = 30 * 60 * 1000

interface PendingTryArticle {
  url: string
  savedAt: number
}

export function savePendingTryArticle(rawURL: string, now = Date.now()): boolean {
  const url = safePublicSourceURL(rawURL)
  if (!url) return false
  try {
    const payload: PendingTryArticle = { url, savedAt: now }
    sessionStorage.setItem(PENDING_TRY_KEY, JSON.stringify(payload))
    return true
  } catch {
    return false
  }
}

export function clearPendingTryArticle(): void {
  try {
    sessionStorage.removeItem(PENDING_TRY_KEY)
  } catch {
    // Ignore storage access errors in restricted browsing modes.
  }
}

export function readPendingTryArticle(now = Date.now()): string | null {
  try {
    const raw = sessionStorage.getItem(PENDING_TRY_KEY)
    if (!raw) return null
    const parsed = JSON.parse(raw) as Partial<PendingTryArticle> | null
    const url = safePublicSourceURL(parsed?.url)
    const savedAt = typeof parsed?.savedAt === 'number' ? parsed.savedAt : NaN
    if (!url || !Number.isFinite(savedAt) || now - savedAt < 0 || now - savedAt > PENDING_TRY_TTL_MS) {
      clearPendingTryArticle()
      return null
    }
    return url
  } catch {
    clearPendingTryArticle()
    return null
  }
}

export function matchesPendingTryArticle(rawURL: string | null | undefined, now = Date.now()): boolean {
  const target = safePublicSourceURL(rawURL ?? undefined)
  if (!target) return false
  return readPendingTryArticle(now) === target
}
