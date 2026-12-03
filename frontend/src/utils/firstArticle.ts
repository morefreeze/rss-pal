import { fetchFeedNow, getArticles } from '../api/client'

export async function within<T>(promise: Promise<T>, milliseconds: number): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined
  try {
    return await Promise.race([promise, new Promise<never>((_, reject) => {
      timer = setTimeout(() => reject(new Error('First article wait expired')), milliseconds)
    })])
  } finally { clearTimeout(timer) }
}

// Stop holding onboarding after a slow fetch. The server's scheduled worker
// continues fetching; a late response never redirects someone mid-navigation.
export async function fetchFirstArticle(feedId: number) {
  try { await within(fetchFeedNow(feedId), 12000) } catch { /* Try articles already available. */ }
  try { return (await within(getArticles({ feed_id: feedId, limit: 1 }), 4000))?.[0] }
  catch { return undefined }
}
