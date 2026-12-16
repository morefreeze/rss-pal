import { useEffect, useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import Markdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { newsletter, type Edition, type Issue } from '../api/newsletter'
import { Masthead, Subscribe, Period, issuePath } from './NewsletterArchivePage'
export function IssueBody({ issue: i }: { issue: Issue }) {
  const groups = i.sections
    .map((s) => ({
      ...s,
      entries: (i.items || []).filter((a) => a.section_key === s.key).sort((a, b) => a.sort_order - b.sort_order),
    }))
    .filter((s) => s.entries.length)
  return (
    <div className="weekly">
      <header>
        <Period issue={i} />
        <h1>{i.title}</h1>
        <p>{i.subtitle}</p>
      </header>
      {i.editorial && (
        <section>
          <h2>卷首语</h2>
          <Markdown remarkPlugins={[remarkGfm]} skipHtml>
            {i.editorial}
          </Markdown>
        </section>
      )}
      <nav>
        {groups.map((s) => (
          <a key={s.key} href={'#weekly-' + s.key}>
            {s.title}
          </a>
        ))}
      </nav>
      {groups.map((s) => (
        <section id={'weekly-' + s.key} key={s.key}>
          <h2>{s.title}</h2>
          <small>{s.description}</small>
          {s.entries.map((a) => (
            <article key={a.url}>
              <h3>
                <a
                  target="_blank"
                  rel="noopener noreferrer"
                  href={/^https?:\/\//i.test(a.url) ? a.url : undefined}
                >
                  {a.title} ↗
                </a>
              </h3>
              <small>
                {a.source_name}　{a.like_count > 0 && <span>{a.like_count} 人点赞　</span>}
                {a.save_count > 0 && <span>{a.save_count} 人收藏</span>}
              </small>
              <p>{a.summary}</p>
              {a.editor_comment && (
                <blockquote>
                  <strong>编辑点评　</strong>
                  {a.editor_comment}
                </blockquote>
              )}
            </article>
          ))}
        </section>
      ))}
    </div>
  )
}
function Reader({ slug }: { slug: string }) {
  const [data, set] = useState<Edition>(),
    [error, fail] = useState('')
  useEffect(() => {
    let live = true
    newsletter
      .read(slug)
      .then((r) => live && set(r.data))
      .catch((e) => live && fail(e.response?.status === 404 ? '本期不存在或尚未发布' : '加载失败，请刷新重试'))
    return () => {
      live = false
    }
  }, [slug])
  return (
    <main className="weekly">
      <Masthead />
      {data ? (
        <>
          <IssueBody issue={data.issue} />
          <nav>
            {data.prev_slug && <Link to={issuePath(data.prev_slug)}>← 上一期</Link>}
            <Link to="/newsletter">全部期次</Link>
            {data.next_slug && <Link to={issuePath(data.next_slug)}>下一期 →</Link>}
          </nav>
          <Subscribe />
        </>
      ) : (
        <section>
          {error || '正在加载…'}　<Link to="/newsletter">返回归档页</Link>
        </section>
      )}
    </main>
  )
}
export default function NewsletterIssuePage() {
  const { slug = '' } = useParams()
  return <Reader key={slug} slug={slug} />
}
