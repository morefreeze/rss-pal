import { emitFunnel } from '../utils/funnel'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { landingSamples } from '../data/landingSamples'
import './LandingPage.css'

export default function LandingPage() {
  const [sampleIndex, setSampleIndex] = useState(0)
  const [view, setView] = useState<'summary' | 'original'>('summary')
  const sample = landingSamples[sampleIndex]

  return (
    <div className="landing-page">
      <header className="landing-topbar landing-container">
        <Link className="landing-brand" to="/" aria-label="RSS Pal 首页"><img src="/favicon.svg" width="32" height="32" alt="" />RSS Pal</Link>
        <nav aria-label="首页导航">
          <a href="#samples">体验样例</a><Link to="/packs">精选合集</Link><a href="/status">服务状态</a><a href="/privacy.html">隐私政策</a>
        </nav>
        <div className="landing-account"><Link to="/login">登录</Link><Link className="landing-button" to="/register" onClick={() => emitFunnel('cta_click', 'landing')}>免费开始使用</Link></div>
      </header>

      <main className="landing-container">
        <section className="landing-hero" aria-labelledby="landing-title">
          <p className="landing-eyebrow">你选择信息源，我们整理阅读的起点。</p>
          <h1 id="landing-title">把你关心的长文，<br />变成每天 <span>30 秒</span><br className="landing-mobile-break" />看完的中文要点</h1>
          <p className="landing-intro">订阅 RSS、抓取全文，用忠实原文的 AI 中文摘要快速了解重点。<br />在干净的三栏阅读台里深入阅读、留下网摘，让好内容回到你手中。</p>
          <div className="landing-hero-actions"><Link className="landing-button" to="/register" onClick={() => emitFunnel('cta_click', 'landing')}>免费开始使用 <span aria-hidden="true">↗</span></Link><a className="landing-button landing-button-secondary" href="#samples">先看真实样例 <span aria-hidden="true">↓</span></a></div>
          <p className="landing-quiet">无需邀请码 · 邮箱 / GitHub / Google / QQ 即可开始</p>
          <p className="landing-quiet">没有广告，也没有算法信息流。 <Link to="/login">已有账号？登录</Link></p>
        </section>

        <section id="samples" className="landing-samples" aria-labelledby="samples-title">
          <div className="landing-section-heading"><div><p className="landing-eyebrow">先读一篇，再决定</p><h2 id="samples-title">好内容，跨过语言和时间的门槛。</h2></div><span className="landing-sample-badge">无需登录 · 即刻体验</span></div>
          <p className="landing-sample-note">以下为真实文章的精选展示样例，中文要点经整理核对，非实时生成。可切换原文摘录对照。</p>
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

        <p className="landing-quiet"><Link to="/packs">浏览精选订阅合集 →</Link></p>

        <section className="landing-how" aria-labelledby="how-title"><p className="landing-eyebrow">少一点整理，多一点阅读</p><h2 id="how-title">三步，搭好你的阅读台。</h2><ol>
          <li><span>01</span><h3>从你关心的来源开始</h3><p>选择信息源，或粘贴 RSS / 网页链接。</p></li>
          <li><span>02</span><h3>让长文先有个重点</h3><p>自动抓取全文，生成中文要点，帮你决定要不要深入读。</p></li>
          <li><span>03</span><h3>读进去，也留下来</h3><p>干净阅读、摘录想法，再一键分享给朋友。</p></li>
        </ol></section>
      </main>
      <footer className="landing-footer landing-container"><span className="landing-brand"><img src="/favicon.svg" width="24" height="24" alt="" />RSS Pal</span><p>把注意力，留给值得读的内容。</p><nav aria-label="页脚导航"><Link to="/packs">精选合集</Link><a href="/privacy.html">隐私政策</a><a href="/status">服务状态</a><Link to="/login">登录</Link><Link to="/register" onClick={() => emitFunnel('cta_click', 'landing')}>注册</Link></nav></footer>
    </div>
  )
}
