// Per-article "keep the TOC collapsed" preference.
//
// Deliberately browser-local rather than a server column: it is a per-device
// reading habit, it needs no RLS surface, and a reader who hides the TOC on a
// phone probably still wants it on a wide screen. Keys are swept on logout by
// clearAllTOCCollapsed() so one account's choices never leak to the next.
const KEY_PREFIX = 'rsspal:toc-collapsed:'

// A scope is an article id in the reader, or a caller-supplied string where no
// article id exists (the public share page keys its preference by share URL).
export type TOCCollapseScope = number | string

export function tocCollapseKey(scope: TOCCollapseScope): string {
  return `${KEY_PREFIX}${scope}`
}

export function loadTOCCollapsed(scope: TOCCollapseScope): boolean {
  if (!scope) return false
  try {
    return localStorage.getItem(tocCollapseKey(scope)) === '1'
  } catch {
    return false
  }
}

export function saveTOCCollapsed(scope: TOCCollapseScope, collapsed: boolean): void {
  if (!scope) return
  try {
    if (collapsed) localStorage.setItem(tocCollapseKey(scope), '1')
    else localStorage.removeItem(tocCollapseKey(scope))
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
