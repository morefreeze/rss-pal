import { useEffect, useState, type FormEvent } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import FeedbackModal from '../components/FeedbackModal'
import axios from 'axios'
import SummaryMarkdown from '../components/SummaryMarkdown'
import { landingSamples } from '../data/landingSamples'
import { authPath, safePublicSourceURL } from '../utils/authIntent'
import { emitFunnel } from '../utils/funnel'
import { savePendingTryArticle } from '../utils/tryArticleHandoff'
import './LandingPage.css'

interface PublicTrySummaryResult {
  url: string
  title: string
  source_host: string
  summary_brief: string
  summary_detailed: string
  word_count: number
  reading_minutes: number
  cached: boolean
}

const TRY_PRESETS = [
  { label: 'Lil’Log · LLM Agents', url: 'https://lilianweng.github.io/posts/2023-06-23-agent/' },
  { label: 'Paul Graham · How to Read', url: 'https://paulgraham.com/read.html' },
  { label: 'Simon Willison · LLMs in 2024', url: 'https://simonwillison.net/2024/Dec/31/llms-in-2024/' },
]

export default function LandingPage() {
  const location = useLocation()
  const navigate = useNavigate()
  const [feedbackOpen, setFeedbackOpen] = useState(() => new URLSearchParams(location.search).get('feedback') === '1')
  useEffect(() => {
    if (new URLSearchParams(location.search).get('feedback') === '1') setFeedbackOpen(true)
  }, [location.search])
  const closeFeedback = () => {
    setFeedbackOpen(false)
    const params = new URLSearchParams(location.search)
    if (params.has('feedback')) {
      params.delete('feedback')
      const search = params.toString()
      const destination = `${location.pathname}${search ? `?${search}` : ''}${location.hash}`
      window.history.replaceState(window.history.state, '', destination)
      navigate(destination, { replace: true })
    }
  }
  const [sampleIndex, setSampleIndex] = useState(0)
  const [view, setView] = useState<'summary' | 'original'>('summary')
  const [tryURL, setTryURL] = useState('')
  const [tryLoading, setTryLoading] = useState(false)
  const [tryError, setTryError] = useState('')
  const [tryLimitHit, setTryLimitHit] = useState(false)
  const [tryResult, setTryResult] = useState<PublicTrySummaryResult | null>(null)
  const sample = landingSamples[sampleIndex]

  const runTrySummary = async (rawURL: string) => {
    const trimmed = rawURL.trim()
    const normalized = /^https?:\/\//i.test(trimmed) ? trimmed : `https://${trimmed}`
    if (!safePublicSourceURL(normalized)) {
      setTryError('请输入公开可访问的文章链接（如 https://...）')
      setTryLimitHit(false)
      return
    }
    setTryURL(normalized)
    setTryLoading(true)
    setTryError('')
    setTryLimitHit(false)
    try {
      const response = await axios.post<PublicTrySummaryResult>('/api/public/try-summary', { url: normalized }, { timeout: 55000 })
      savePendingTryArticle(response.data.url || normalized)
      setTryResult(response.data)
    } catch (cause: unknown) {
      const err = cause as { response?: { status?: number; data?: { error?: string; code?: string } } }
      const status = err?.response?.status
      const message = err?.response?.data?.error
      setTryLimitHit(status === 429 && (err?.response?.data?.code === 'ip_daily_limit' || err?.response?.data?.code === 'global_daily_limit'))
      setTryError(message || '暂时无法抓取或提炼这篇链接，请稍后重试或换一篇公开文章。')
    } finally {
      setTryLoading(false)
    }
  }

  const handleTrySubmit = (event: FormEvent) => {
    event.preventDefault()
    if (tryLoading) return
    void runTrySummary(tryURL)
  }

  const captureTryPath = tryResult
    ? authPath('register', { kind: 'capture', returnTo: '/capture', source: tryResult.url })
    : '/register'
  const subscribeTryPath = tryResult
    ? authPath('register', { kind: 'subscribe', returnTo: '/feeds', source: tryResult.url })
    : '/register'

  return (
    <div className="landing-page">
      <header className="landing-topbar landing-container">
        <Link className="landing-brand" to="/" aria-label="RSS Pal 首页"><img src="/favicon.svg" width="32" height="32" alt="" />RSS Pal</Link>
        <nav aria-label="首页导航">
          <a href="#try-now">粘贴试读</a><a href="#samples">体验样例</a><Link to="/packs">精选合集</Link><a href="/status">服务状态</a><a href="/privacy.html">隐私政策</a>
        </nav>
        <div className="landing-account"><Link to="/login">登录</Link><Link className="landing-button" to="/register" onClick={() => emitFunnel('cta_click', 'landing')}>免费开始使用</Link></div>
      </header>

      <main className="landing-container">
        <section className="landing-hero" aria-labelledby="landing-title">
          <p className="landing-eyebrow">你选择信息源，我们整理阅读的起点。</p>
          <h1 id="landing-title">把你关心的长文，<br />变成每天 <span>30 秒</span><br className="landing-mobile-break" />看完的中文要点</h1>
          <p className="landing-intro">订阅 RSS、抓取全文，用忠实原文的 AI 中文摘要快速了解重点。<br />在干净的三栏阅读台里深入阅读、留下网摘，让好内容回到你手中。</p>
          <div className="landing-hero-actions"><Link className="landing-button" to="/register" onClick={() => emitFunnel('cta_click', 'landing')}>免费开始使用 <span aria-hidden="true">↗</span></Link><Link className="landing-button landing-button-secondary" to="/packs">浏览 6 组精选源 &amp; OPML <span aria-hidden="true">→</span></Link></div>
          <p className="landing-quiet">无需邀请码 · 邮箱 / GitHub / Google / QQ 即可开始</p>
          <p className="landing-quiet">没有广告，也没有算法信息流。 <Link to="/login">已有账号？登录</Link></p>
        </section>

        <section id="try-now" className="landing-try" aria-labelledby="try-title">
          <div className="landing-try-card">
            <div className="landing-try-header">
              <div>
                <p className="landing-eyebrow">免登录实时体验</p>
                <h2 id="try-title">贴一篇任意英文或中文长文，30 秒先看忠实要点</h2>
              </div>
              <span className="landing-sample-badge">免注册 · 每日 3 次实时试读</span>
            </div>
            <form className="landing-try-form" onSubmit={handleTrySubmit}>
              <label className="landing-sr-only" htmlFor="landing-try-input">输入文章链接</label>
              <input
                id="landing-try-input"
                type="url"
                inputMode="url"
                placeholder="粘贴任意公开博客或技术长文链接，例如 https://paulgraham.com/read.html"
                value={tryURL}
                onChange={e => setTryURL(e.target.value)}
                disabled={tryLoading}
                required
              />
              <button type="submit" className="landing-button" disabled={tryLoading}>
                {tryLoading ? '正在抓取并提炼…' : '立即生成中文要点'}
              </button>
            </form>
            <div className="landing-try-presets" aria-label="快捷试读样例">
              <span>不想找链接？点一篇直接试：</span>
              {TRY_PRESETS.map(preset => (
                <button
                  key={preset.url}
                  type="button"
                  disabled={tryLoading}
                  onClick={() => void runTrySummary(preset.url)}
                >
                  {preset.label} ↗
                </button>
              ))}
            </div>
            {tryError && (
              <div className="landing-try-error" role="alert">
                <p>{tryError}</p>
                {tryLimitHit && (
                  <Link className="landing-button" to="/register" onClick={() => emitFunnel('cta_click', 'landing')}>
                    免费注册继续使用 →
                  </Link>
                )}
              </div>
            )}
            {tryResult && (
              <div className="landing-try-result" aria-live="polite">
                <div className="landing-try-result-meta">
                  <span>{tryResult.source_host} · 原文约 {tryResult.reading_minutes} 分钟</span>
                  <span className="landing-sample-badge">{tryResult.cached ? '命中缓存 · 秒出' : '刚刚实时提炼'}</span>
                </div>
                <h3>{tryResult.title}</h3>
                <div className="landing-try-markdown markdown-body">
                  {tryResult.summary_brief && <SummaryMarkdown source={tryResult.summary_brief} externalLinksNewTab />}
                  {tryResult.summary_brief && tryResult.summary_detailed && <hr />}
                  {tryResult.summary_detailed && <SummaryMarkdown source={tryResult.summary_detailed} externalLinksNewTab />}
                </div>
                <div className="landing-try-cta">
                  <div>
                    <strong>喜欢这种先看要点、再决定精读的节奏？</strong>
                    <p>免费注册后自动把这篇文章和这份 AI 要点存进你的阅读台，随时继续精读。</p>
                  </div>
                  <div className="landing-try-cta-actions">
                    <Link className="landing-button" to={captureTryPath} onClick={() => emitFunnel('cta_click', 'landing')}>
                      免费注册并保存这篇到阅读台 →
                    </Link>
                    <Link className="landing-source-link" to={subscribeTryPath} onClick={() => emitFunnel('cta_click', 'landing')}>
                      订阅此站点
                    </Link>
                    <a className="landing-source-link" href={tryResult.url} target="_blank" rel="noopener noreferrer">
                      阅读原文 ↗
                    </a>
                  </div>
                </div>
              </div>
            )}
          </div>
        </section>

        <section id="samples" className="landing-samples" aria-labelledby="samples-title">
          <div className="landing-section-heading"><div><p className="landing-eyebrow">先读一篇，再决定</p><h2 id="samples-title">好内容，跨过语言和时间的门槛。</h2></div><span className="landing-sample-badge">无需登录 · 即刻体验</span></div>
          <p className="landing-sample-note">以下为真实文章的精选展示样例，中文要点经整理核对，可切换原文摘录对照。</p>
          <div className="landing-reader">
            <div className="landing-sample-list" role="group" aria-label="选择样例文章">
              <p className="landing-list-label">精选阅读 <span>03</span></p>
              {landingSamples.map((article, index) => <button key={article.id} type="button" aria-pressed={index === sampleIndex} aria-controls="landing-preview" onClick={() => setSampleIndex(index)}><span className="landing-category">{article.category}</span><strong>{article.title}</strong><span className="landing-source">{article.source} <span aria-hidden="true">↗</span></span></button>)}
            </div>
            <article className="landing-preview" id="landing-preview" aria-label="样例预览">
              <div className="landing-view-switch" role="group" aria-label="阅读视图"><button type="button" aria-pressed={view === 'summary'} onClick={() => setView('summary')}>AI 中文要点</button><button type="button" aria-pressed={view === 'original'} onClick={() => setView('original')}>原文对照</button></div>
              <div className="landing-preview-content" aria-live="polite" aria-atomic="true">
                <p className="landing-article-meta">{sample.source} · <time dateTime={sample.publishedAt}>{sample.dateLabel}</time></p>
                <h3>{sample.title}</h3>
                {view === 'summary' ? <>
                  <section className="landing-conclusion"><h4>核心结论</h4><p>{sample.conclusion}</p></section>
                  <h4>关键要点</h4><ul>{sample.points.map(point => <li key={point}>{point}</li>)}</ul>
                  <div className="landing-audience"><h4>适合谁读</h4><p>{sample.audience}</p></div>
                </> : <div className="landing-original"><p lang="en">{sample.originalTitle}</p><h4>原文摘录</h4><blockquote lang="en">{sample.excerpt}</blockquote><p>{sample.excerptNote}</p><p className="landing-sample-note">仅展示短摘录，阅读全文请前往作者网站。中文要点概括的是整篇文章。</p></div>}
                <a className="landing-source-link" href={sample.url} target="_blank" rel="noopener noreferrer">阅读完整原文 <span aria-hidden="true">↗</span></a>
              </div>
            </article>
          </div>
          <div className="landing-conversion"><p>想要把你关注的博客和信息源也这样自动整理？</p><Link className="landing-button" to="/register" onClick={() => emitFunnel('cta_click', 'landing')}>免费注册并添加来源 <span aria-hidden="true">→</span></Link></div>
        </section>

        <p className="landing-quiet"><Link to="/packs">浏览 6 组精选订阅合集（含免费 OPML 导出）→</Link></p>

        <section className="landing-how" aria-labelledby="how-title"><p className="landing-eyebrow">少一点整理，多一点阅读</p><h2 id="how-title">三步，搭好你的阅读台。</h2><ol>
          <li><span>01</span><h3>从你关心的来源开始</h3><p>选择 6 组官方精选源，或粘贴 RSS / 网页链接。</p></li>
          <li><span>02</span><h3>让长文先有个重点</h3><p>自动抓取全文，生成中文要点，帮你决定要不要深入读。</p></li>
          <li><span>03</span><h3>读进去，也留下来</h3><p>干净阅读、摘录想法，再一键分享给朋友或随时 OPML 导出。</p></li>
        </ol></section>
      </main>
      <footer className="landing-footer landing-container"><span className="landing-brand"><img src="/favicon.svg" width="24" height="24" alt="" />RSS Pal</span><p>把注意力，留给值得读的内容。</p><nav aria-label="页脚导航"><button type="button" className="btn-ghost" onClick={() => setFeedbackOpen(true)}>意见反馈</button><Link to="/newsletter">科技周刊</Link><Link to="/packs">精选合集</Link><a href="/privacy.html">隐私政策</a><a href="/status">服务状态</a><Link to="/login">登录</Link><Link to="/register" onClick={() => emitFunnel('cta_click', 'landing')}>注册</Link></nav></footer>
      <FeedbackModal open={feedbackOpen} onClose={closeFeedback} />
    </div>
  )
}
