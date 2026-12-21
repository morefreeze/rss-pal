// Per-article "keep the TOC collapsed" preference.
//
// Deliberately browser-local rather than a server column: it is a per-device
// reading habit, it needs no RLS surface, and a reader who hides the TOC on a
// phone probably still wants it on a wide screen. Keys are swept on logout by
// clearAllTOCCollapsed() so one account's choices never leak to the next.
const KEY_PREFIX = 'rsspal:toc-collapsed:'

export function tocCollapseKey(articleId: number): string {
  return `${KEY_PREFIX}${articleId}`
}

export function loadTOCCollapsed(articleId: number): boolean {
  if (!articleId) return false
  try {
    return localStorage.getItem(tocCollapseKey(articleId)) === '1'
  } catch {
    return false
  }
}

export function saveTOCCollapsed(articleId: number, collapsed: boolean): void {
  if (!articleId) return
  try {
    if (collapsed) localStorage.setItem(tocCollapseKey(articleId), '1')
    else localStorage.removeItem(tocCollapseKey(articleId))
  } catch {
    // Private mode / quota: the preference is a nicety, never a blocker.
  }
}

export function clearAllTOCCollapsed(): void {
  try {
    const keys: string[] = []
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i)
      if (key && key.startsWith(KEY_PREFIX)) keys.push(key)
    }
    keys.forEach(key => localStorage.removeItem(key))
  } catch {
    // ignore
  }
}
