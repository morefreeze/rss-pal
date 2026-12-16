import { useState, useEffect } from 'react'
import { Link } from 'react-router-dom'
import { newsletter, type Summary } from '../api/newsletter'
import './NewsletterPublic.css'
export const issuePath = (slug: string) => '/newsletter/' + encodeURIComponent(slug)
export function Period({ issue: i }: { issue: Summary }) {
  return (
    <small>
      第 {i.issue_number} 期　{i.period_start.slice(0, 10)} — {i.period_end.slice(0, 10)}
    </small>
  )
}
export function Masthead() {
  return (
    <nav>
      <Link to="/">RSS Pal</Link>
      <Link to="/newsletter">科技周刊</Link>
      <Link to="/register">免费注册</Link>
    </nav>
  )
}
export function Subscribe() {
  const [busy, setBusy] = useState(false),
    [message, setMessage] = useState('')
  return (
    <aside>
      <h2>每周精选，送到邮箱</h2>
      <form
        onSubmit={async (e) => {
          e.preventDefault()
          const form = e.currentTarget
          setBusy(true)
          try {
            const { data } = await newsletter.subscribe(String(new FormData(form).get('email')).trim())
            setMessage(data.message)
            if (data.ok) form.reset()
          } catch {
            setMessage('订阅失败，请检查邮箱地址或稍后再试。')
          } finally {
            setBusy(false)
          }
        }}
      >
        <input
          type="email"
          name="email"
          required
          maxLength={320}
          aria-label="邮箱地址"
          placeholder="你的邮箱地址"
          onInvalid={() => setMessage('请输入有效的邮箱地址')}
        />
        <button disabled={busy}>{busy ? '提交中…' : '邮箱订阅'}</button>
        <a href="/newsletter/rss.xml">RSS 订阅 ↗</a>
      </form>
      <div role="status">{message}</div>
    </aside>
  )
}
export default function NewsletterArchivePage() {
  const [issues, set] = useState<Summary[]>(),
    [error, fail] = useState(false)
  useEffect(() => {
    let alive = true
    newsletter
      .archive()
      .then((r) => alive && set(r.data.issues || []))
      .catch(() => alive && fail(true))
    return () => {
      alive = false
    }
  }, [])
  return (
    <main className="weekly">
      <Masthead />
      <header>
        <small>AI　/　科技　/　阅读</small>
        <h1>RSS Pal 科技周刊</h1>
      </header>
      <Subscribe />
      {!issues
        ? error
          ? '归档加载失败，请刷新重试。'
          : '正在加载…'
        : !issues.length
          ? '第一期正在编排中。'
          : issues.map((i, index) => (
              <section key={i.slug}>
                {index < 2 && <h2>{index ? '往期归档' : '最新一期'}</h2>}
                <Link className={index ? '' : 'weekly-feature'} to={issuePath(i.slug)}>
                  <Period issue={i} />
                  <h3>{i.title} ↗</h3>
                  <p>{i.subtitle}</p>
                </Link>
              </section>
            ))}
    </main>
  )
}
