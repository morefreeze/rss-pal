import { emitFunnelOnce } from '../utils/funnel'
import { useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { addFeed, importFeedBatch, type FeedImportResult } from '../api/client'
import { starterPacks } from '../data/starterPacks'
import { progressAccountId } from '../utils/progressSaveQueue'
import { markCurrentUserActivated } from '../utils/activationState'
import { fetchFirstArticle, within } from '../utils/firstArticle'
import './ZeroFeedOnboarding.css'

export default function ZeroFeedOnboarding({ onComplete }: { onComplete?: () => void }) {
  const navigate = useNavigate()
  const location = useLocation()
  const visit = useRef(location.key)
  visit.current = location.key
  const [pack, setPack] = useState(starterPacks[0])
  const [selected, setSelected] = useState(() => starterPacks[0].feeds.map(feed => feed.url))
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ added: number; failed: number } | null>(null)
  const mounted = useRef(true)
  const submitted = useRef(false)
  const completed = useRef(false)
  useEffect(() => { mounted.current = true; return () => { mounted.current = false } }, [])
  const confirm = async () => {
    if (submitted.current || !selected.length) return
    submitted.current = true
    setBusy(true)
    setResult(null)
    const startVisit = visit.current
    const owner = progressAccountId()
    let added = 0, failed = 0, opened = false
    const created = new Set<string>()
    let responses: FeedImportResult[] = []
    try {
      responses = selected.length === 1
        ? [{ status: 'success', feed: await within(addFeed(selected[0], 'rss'), 15000) }]
        : await within(importFeedBatch(selected.map(url => ({ url }))), 15000)
    } catch { /* Preserve the selected feeds for retry. */ }
    await Promise.all(selected.map(async (url, index) => {
      const response = responses[index]
      if (response?.status === 'duplicate') { created.add(url); return }
      const feed = response?.feed
      if (response?.status !== 'success' || !feed) { failed++; return }
      try {
        added++
        created.add(url)
        if (progressAccountId() !== owner) return
        emitFunnelOnce('first_subscribe')
        markCurrentUserActivated()
        const article = await fetchFirstArticle(feed.id)
        if (article && !opened && mounted.current && visit.current === startVisit && progressAccountId() === owner) {
          opened = true
          completed.current = true
          window.dispatchEvent(new Event('subscriptions-changed'))
          navigate(`/articles/${article.id}`, { state: { from: '/articles' } })
        }
      } catch { failed++ }
    }))
    // Refresh after navigation, but retain the fallback card until its explicit
    // list link is used. A refresh here would unmount the zero-feed card.
    if (opened) window.dispatchEvent(new Event('subscriptions-changed'))
    if (!mounted.current) return
    setSelected(current => current.filter(url => !created.has(url)))
    setResult({ added, failed })
    setBusy(false)
    submitted.current = false
  }
  const complete = () => {
    if (completed.current) return
    completed.current = true
    window.dispatchEvent(new Event('subscriptions-changed'))
    onComplete?.()
  }
  return <section className="zero-feed-onboarding card" aria-label="开始订阅">
    <p className="starter-eyebrow">你的第一组订阅</p>
    <h2>选一组你关心的来源，60 秒开始第一篇阅读</h2>
    <p className="text-muted text-sm">勾选后点击确认订阅，系统会立刻抓取并打开第一篇文章，所有订阅仅属于你个人。</p>
    {!result?.added && <>
      <div className="starter-packs" role="group" aria-label="选择来源包">
        {starterPacks.map(item => <button key={item.id} type="button" className="secondary" aria-pressed={pack.id === item.id} disabled={busy} onClick={() => { setPack(item); setSelected(item.feeds.map(feed => feed.url)); setResult(null) }}>{item.title}</button>)}
      </div>
      <fieldset disabled={busy} className="starter-feed-options"><legend>选择要订阅的来源</legend>
        {pack.feeds.map(feed => <label key={feed.url} className="starter-feed-option">
          <input type="checkbox" checked={selected.includes(feed.url)} onChange={event => setSelected(current => event.target.checked ? [...current, feed.url] : current.filter(url => url !== feed.url))} />
          <span><strong>{feed.title}</strong><small>{feed.description}</small></span>
        </label>)}
      </fieldset>
      <button className="starter-confirm" type="button" disabled={busy || !selected.length} onClick={() => void confirm()}>确认订阅所选来源 ({selected.length})</button>
    </>}
    {busy && <p role="status">正在添加并抓取所选来源…</p>}
    {result && <div className="starter-result" role="status">
      <strong>{result.added ? `已为你添加 ${result.added} 个订阅，正在后台抓取首篇文章…` : '暂未确认添加成功，请稍后重试或查看订阅管理。'}</strong>
      {result.failed > 0 && <p>{result.failed} 个来源添加失败或响应超时，可前往订阅管理查看并重试。</p>}
      <Link to="/articles" onClick={complete}>查看文章列表</Link>
      <Link to="/feeds" onClick={complete}>去订阅管理添加其他源</Link>
    </div>}
    <div className="starter-secondary"><Link to="/feeds" onClick={complete}>手动输入 RSS / 网页链接</Link><Link to="/feeds#opml" onClick={complete}>导入 OPML</Link></div>
  </section>
}
