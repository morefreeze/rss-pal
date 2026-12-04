import { useEffect, useRef, useState } from 'react'
import { addFeed, getClipFeedSuggestion, type ClipFeedSuggestion } from '../api/client'
import { progressAccountId } from '../utils/progressSaveQueue'
import UiIcon from './UiIcon'
import './ClipFeedBanner.css'

export default function ClipFeedBanner({ articleId }: { articleId: number }) {
  const account = progressAccountId()
  return <ArticleFeedBanner key={`${account}:${articleId}`} articleId={articleId} account={account} />
}
function ArticleFeedBanner({ articleId, account }: { articleId: number; account: number | null }) {
  const storageKey = `rsspal:clip-feed-dismissed:${account}:${articleId}`
  const [dismissed, setDismissed] = useState(() => {
    try { return sessionStorage.getItem(storageKey) === '1' } catch { return false }
  })
  const [suggestion, setSuggestion] = useState<ClipFeedSuggestion | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const active = useRef(false)
  const subscribing = useRef(false)
  useEffect(() => {
    active.current = true
    const controller = new AbortController()
    if (!dismissed && account !== null) {
      void (async () => {
        try {
          const result = await getClipFeedSuggestion(articleId, controller.signal)
          if (!controller.signal.aborted && progressAccountId() === account) setSuggestion(result.suggestion)
        } catch { /* Discovery is optional; reading never depends on it. */ }
      })()
    }
    return () => { active.current = false; controller.abort() }
  }, [articleId, account, dismissed])
  const dismiss = () => {
    try { sessionStorage.setItem(storageKey, '1') } catch { /* memory fallback */ }
    setDismissed(true)
  }
  const subscribe = async () => {
    if (!suggestion || subscribing.current || progressAccountId() !== account) return
    subscribing.current = true
    setBusy(true)
    setError('')
    try {
      await addFeed(suggestion.url, 'rss', false, suggestion.title)
      if (active.current && progressAccountId() === account) dismiss()
    } catch (err) {
      if (!active.current || progressAccountId() !== account) return
      if ((err as { response?: { status?: number } }).response?.status === 409) dismiss()
      else setError('订阅失败，请稍后重试。')
    } finally {
      subscribing.current = false
      if (active.current) setBusy(false)
    }
  }
  if (dismissed || !suggestion) return null
  return (
    <section className="clip-feed-banner" aria-label="发现可订阅来源">
      <UiIcon name="rss" />
      <div className="clip-feed-banner-copy">
        <strong>订阅「{suggestion.title || suggestion.scope}」的新文章</strong>
        <span>{suggestion.scope}</span>
        {error && <span role="alert">{error}</span>}
      </div>
      <button type="button" onClick={() => void subscribe()} disabled={busy}>{busy ? '订阅中…' : '一键订阅'}</button>
      <button type="button" className="clip-feed-banner-close secondary" onClick={dismiss} aria-label="关闭订阅提醒"><UiIcon name="close" /></button>
    </section>
  )
}
