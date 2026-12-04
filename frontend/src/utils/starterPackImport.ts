import { addFeed, fetchFeedNow, getArticles, getFeeds, type ArticleListItem, type Feed } from '../api/client'
import type { StarterPack } from '../data/starterPacks'
import { markCurrentUserActivated } from './activationState'
import { within } from './firstArticle'
import { emitFunnelOnce } from './funnel'
import { progressAccountId } from './progressSaveQueue'

export interface PackImportResult {
  added: number
  skipped: number
  failed: number
  cancelled: boolean
  firstArticle?: ArticleListItem
}

// Serialize imports per account, including different packs and remounted callers.
// Every new import re-reads the server state; no local success flag hides failures.
const imports = new Map<number, Promise<PackImportResult>>()

export function normalizeFeedURL(raw: string): string {
  try {
    const url = new URL(raw.trim())
    url.hash = ''
    url.pathname = url.pathname.replace(/\/+$/, '') || '/'
    return url.href
  } catch { return raw.trim() }
}

export function packImportSummary(pack: StarterPack, result: PackImportResult): string {
  if (result.skipped === pack.feeds.length) return '这组来源你已全部订阅'
  const summary = `已订阅「${pack.title}」中的 ${result.added} 个来源，跳过 ${result.skipped} 个已订阅来源`
  return result.failed ? `${summary}；${result.failed} 个来源暂未成功，请重试。` : summary
}

export function importStarterPack(pack: StarterPack, options: { isActive?: () => boolean; onProgress?: (done: number) => void } = {}): Promise<PackImportResult> {
  const owner = progressAccountId()
  const active = () => owner !== null && progressAccountId() === owner && (options.isActive?.() ?? true)
  const run = async (): Promise<PackImportResult> => {
    const result: PackImportResult = { added: 0, skipped: 0, failed: 0, cancelled: false }
    const stop = () => { result.cancelled = true; return result }
    if (!active()) return stop()
    const existing = await within(getFeeds(), 15000) || []
    if (!active()) return stop()
    const known = new Map(existing.map(feed => [normalizeFeedURL(feed.url), feed]))
    const created: Feed[] = []
    for (const source of pack.feeds) {
      if (!active()) return stop()
      const key = normalizeFeedURL(source.url)
      if (known.has(key)) result.skipped++
      else {
        try {
          const feed = await within(addFeed(source.url), 15000)
          if (!active()) return stop()
          known.set(key, feed)
          created.push(feed)
          result.added++
          if (!existing.length) {
            emitFunnelOnce('first_subscribe')
            markCurrentUserActivated()
          }
        } catch {
          if (!active()) return stop()
          // A concurrent tab may already have subscribed, or a timed-out POST
          // may have committed. Reconcile before reporting a source as failed.
          try {
            const current = await within(getFeeds(), 5000) || []
            if (!active()) return stop()
            const found = current.find(feed => normalizeFeedURL(feed.url) === key)
            if (found) { known.set(key, found); result.skipped++ }
            else result.failed++
          } catch { if (!active()) return stop(); result.failed++ }
        }
      }
      options.onProgress?.(result.added + result.skipped + result.failed)
    }
    if (!active()) return stop()
    window.dispatchEvent(new Event('subscriptions-changed'))
    const first = created[0] ?? pack.feeds.map(feed => known.get(normalizeFeedURL(feed.url))).find(Boolean)
    if (first) {
      try { await within(fetchFeedNow(first.id), 12000) } catch { /* Read previously fetched articles too. */ }
      if (!active()) return stop()
      try {
        const articles = await within(getArticles({ feed_id: first.id, limit: 1 }), 4000)
        if (!active()) return stop()
        if (created.length) result.firstArticle = articles?.[0]
      } catch { /* The scheduled fetch still runs; show the import summary. */ }
    }
    if (!active()) return stop()
    return result
  }
  const previous = owner === null ? undefined : imports.get(owner)
  const job = (previous ?? Promise.resolve()).catch(() => {}).then(run)
  if (owner !== null) {
    imports.set(owner, job)
    void job.finally(() => { if (imports.get(owner) === job) imports.delete(owner) }).catch(() => {})
  }
  return job
}
