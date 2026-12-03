import { progressAccountId } from './progressSaveQueue'

export const USER_ACTIVATED_EVENT = 'rsspal:user-activated'
export function hasUserActivated(userId: number): boolean {
  try { return localStorage.getItem(`rsspal:activated:${userId}`) === '1' } catch { return false }
}
export function markUserActivated(userId: number) {
  if (hasUserActivated(userId)) return
  try { localStorage.setItem(`rsspal:activated:${userId}`, '1') } catch { /* activation still works for this visit */ }
  window.dispatchEvent(new CustomEvent(USER_ACTIVATED_EVENT, { detail: { userId } }))
}
export function markCurrentUserActivated() {
  const id = progressAccountId()
  if (id !== null) markUserActivated(id)
}
