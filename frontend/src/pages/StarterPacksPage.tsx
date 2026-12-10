import { useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate, useParams } from 'react-router-dom'
import { isLoggedIn } from '../api/client'
import { buildPacksOPML, findStarterPack, starterPacks, type StarterPack } from '../data/starterPacks'
import { authPath } from '../utils/authIntent'
import { emitFunnel } from '../utils/funnel'
import { progressAccountId } from '../utils/progressSaveQueue'
import { importStarterPack, packImportSummary, type PackImportResult } from '../utils/starterPackImport'
import './LandingPage.css'
import './StarterPacksPage.css'

function PackSubscribe({ pack, detail = false }: { pack: StarterPack; detail?: boolean }) {
  const navigate = useNavigate()
  const location = useLocation()
  const visit = useRef(location.key)
  visit.current = location.key
  const mounted = useRef(true)
  const submitted = useRef(false)
  const runRef = useRef(0)
  const [busy, setBusy] = useState(false)
  const [done, setDone] = useState(0)
  const [result, setResult] = useState<PackImportResult>()
  const [error, setError] = useState('')
  useEffect(() => { mounted.current = true; return () => { mounted.current = false } }, [])
  const subscribe = async () => {
    if (submitted.current) return
    emitFunnel('cta_click', 'landing')
    if (!isLoggedIn()) {
      navigate(authPath('register', { kind: 'pack', returnTo: '/feeds', pack: pack.id }))
      return
    }
    submitted.current = true
    const thisRun = ++runRef.current
    setBusy(true); setResult(undefined); setError(''); setDone(0)
    const owner = progressAccountId(), startVisit = visit.current
    const active = () => mounted.current && runRef.current === thisRun && visit.current === startVisit && progressAccountId() === owner
    try {
      const next = await importStarterPack(pack, { isActive: active, onProgress: value => { if (active()) setDone(value) } })
      if (active() && !next.cancelled) setResult(next)
    } catch { if (active()) setError('暂时无法读取订阅，请稍后重试。') }
    finally {
      if (runRef.current === thisRun) {
        submitted.current = false
        // A same-route visit retains this component but expires result writes.
        // The settled job must still release its loading state for retry.
        if (mounted.current) { setBusy(false); setDone(0) }
      }
    }
  }
  return <div className="pack-subscribe">
    <button type="button" className="landing-button" disabled={busy} onClick={() => void subscribe()}>
      {busy ? `正在订阅… ${done}/${pack.feeds.length}` : detail ? `一键订阅这组源（${pack.feeds.length} 个来源）` : '一键订阅这组源'}
    </button>
    <div role="status" aria-live="polite">
      {busy && <p>正在添加来源并准备首篇文章…</p>}
      {error && <p>{error}</p>}
      {result && <><p>{packImportSummary(pack, result)}</p><Link to={result.firstArticle ? `/articles/${result.firstArticle.id}` : '/articles'}>进入阅读台 →</Link></>}
    </div>
  </div>
}

function FeedList({ pack, detail = false }: { pack: StarterPack; detail?: boolean }) {
  return <ul className="pack-feeds">{pack.feeds.map((feed, index) => <li key={feed.url}>
    {detail && <span className="pack-feed-number" aria-hidden="true">0{index + 1}</span>}
    <div><strong>{feed.title}</strong><p>{feed.description}</p>{detail && <a href={feed.url} target="_blank" rel="noopener noreferrer">{new URL(feed.url).hostname} <span aria-hidden="true">↗</span><span className="pack-sr-only"> — {feed.title} RSS 地址</span></a>}</div>
  </li>)}</ul>
}

export default function StarterPacksPage() {
  const params = useParams()
  const slug = params.slug ?? params['*']
  const pack = findStarterPack(slug)
  const loggedIn = isLoggedIn()
  const [copyStatus, setCopyStatus] = useState('')
  const totalFeeds = starterPacks.reduce((sum, item) => sum + item.feeds.length, 0)
  useEffect(() => { setCopyStatus('') }, [slug])
  const copyLink = async () => {
    try {
      await navigator.clipboard.writeText(`https://rss.morefreeze.top/packs/${pack!.id}`)
      setCopyStatus('合集链接已复制')
    } catch { setCopyStatus('复制失败，请复制浏览器地址栏中的链接。') }
  }
  const downloadOPML = (packsToExport: StarterPack[], filename: string, title: string) => {
    const xml = buildPacksOPML(packsToExport, title)
    const blob = new Blob([xml], { type: 'text/x-opml;charset=utf-8' })
    const href = URL.createObjectURL(blob)
    const anchor = document.createElement('a')
    anchor.href = href
    anchor.download = filename
    document.body.appendChild(anchor)
    anchor.click()
    anchor.remove()
    window.setTimeout(() => URL.revokeObjectURL(href), 1000)
    setCopyStatus(`已导出 ${filename}（标准 OPML 2.0，可用于任意 RSS 阅读器）`)
  }
  return <div className="landing-page packs-page">
    <header className="landing-topbar landing-container">
      <Link className="landing-brand" to={loggedIn ? '/articles' : '/'} aria-label="RSS Pal 首页"><img src="/favicon.svg" width="32" height="32" alt="" />RSS Pal</Link>
      <nav aria-label="合集导航"><Link to="/packs">精选订阅合集</Link></nav>
      <div className="landing-account">{loggedIn ? <Link to="/articles">返回阅读台 →</Link> : <><Link to={pack ? authPath('login', { kind: 'pack', pack: pack.id, returnTo: '/feeds' }) : '/login'}>登录</Link><Link className="landing-button" to={pack ? authPath('register', { kind: 'pack', pack: pack.id, returnTo: '/feeds' }) : '/register'} onClick={() => emitFunnel('cta_click', 'landing')}>免费开始</Link></>}</div>
    </header>
    <main className="landing-container">
      {slug && !pack ? <section className="pack-not-found"><p className="landing-eyebrow">换一个阅读起点</p><h1>未找到这个订阅合集</h1><p>链接可能已失效，来看看我们的官方精选合集。</p><div className="pack-actions"><Link className="landing-button" to="/packs">浏览精选合集</Link><Link to="/">返回首页</Link></div></section> : pack ? <>
        <section className="pack-detail-heading"><Link className="pack-back" to="/packs">← 全部精选合集</Link><p className="landing-eyebrow">{pack.category} · 官方精选</p><h1>{pack.title}</h1><p className="pack-tagline">{pack.tagline}</p><p className="pack-description">{pack.description}</p><p className="pack-audience">适合：{pack.audience}</p></section>
        <div className="pack-detail-grid"><section className="pack-detail-sources" aria-label="合集来源"><h2>{pack.feeds.length} 个精选源</h2><FeedList pack={pack} detail /></section>
          <aside className="pack-detail-action"><p className="landing-eyebrow">从这一组开始阅读</p><h2>好内容，一次订阅。</h2><p>订阅后自动更新，AI 中文摘要帮你先看重点。已订阅的来源会自动跳过。</p><PackSubscribe key={pack.id} pack={pack} detail /><button type="button" className="pack-copy" onClick={() => downloadOPML([pack], `rss-pal-${pack.id}.opml`, `RSS Pal · ${pack.title}`)}>免登录下载本组 OPML</button><button type="button" className="pack-copy" onClick={() => void copyLink()}>复制合集链接</button><p role="status" className="pack-copy-status">{copyStatus}</p></aside></div>
        <section className="pack-related"><h2>其他精选合集</h2><div>{starterPacks.filter(item => item.id !== pack.id).map(item => <Link key={item.id} to={`/packs/${item.id}`}><span>{item.category}</span><strong>{item.title} →</strong><p>{item.tagline}</p></Link>)}</div></section>
      </> : <>
        <section className="packs-heading"><p className="landing-eyebrow">官方精选 · {starterPacks.length} 组共 {totalFeeds} 个验证可用一手源</p><h1>选一组好来源，<br />开始安静地阅读。</h1><p>全部为标准 RSS / Atom 一手源，搭配忠实原文的 AI 中文要点。<br />支持免登录直接导出标准 OPML 带走，或一键订阅到你的个人阅读台。</p><div className="packs-heading-actions"><button type="button" className="landing-button landing-button-secondary" onClick={() => downloadOPML(starterPacks, 'rss-pal-curated-feeds.opml', 'RSS Pal 官方精选订阅合集（24 源）')}>免登录导出全部 {totalFeeds} 源 OPML ↓</button><Link className="landing-button landing-button-secondary" to="/#try-now">粘贴任意文章先试 30 秒要点 →</Link></div><p role="status" className="pack-copy-status">{copyStatus}</p></section>
        <section className="packs-grid" aria-label="官方订阅合集">{starterPacks.map((item, index) => <article className="pack-card" key={item.id}><div className="pack-card-label"><span>{item.category}</span><span aria-hidden="true">0{index + 1}</span></div><h2>{item.title}</h2><p className="pack-tagline">{item.tagline}</p><p className="pack-audience">适合：{item.audience}</p><FeedList pack={item} /><Link className="pack-detail-link" to={`/packs/${item.id}`}>查看详情与 OPML <span aria-hidden="true">→</span></Link><PackSubscribe pack={item} /></article>)}</section>
        <p className="packs-note">{starterPacks.length} 组共 {totalFeeds} 个标准 RSS / Atom 来源 · 均已通过抓取验证 · 支持随时 OPML 导出零锁定</p>
      </>}
    </main>
    <footer className="landing-footer landing-container"><Link className="landing-brand" to="/">RSS Pal</Link><p>把注意力，留给值得读的内容。</p><nav aria-label="页脚导航"><Link to="/packs">精选合集</Link><a href="/privacy.html">隐私政策</a></nav></footer>
  </div>
}
