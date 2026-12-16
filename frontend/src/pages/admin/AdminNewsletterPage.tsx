import { useEffect, useRef, useState, type ReactNode } from 'react'
import {
  newsletter as api,
  type Issue,
  type Summary,
  type Item,
  type Pool,
  type Subscribers,
  type FileData,
  type Section,
} from '../../api/newsletter'
import { IssueBody } from '../NewsletterIssuePage'
import './AdminNewsletterPage.css'
const sections = {
  deep_dive: '深度精讲',
  ai: 'AI 前沿',
  tech: '科技与工程',
  reading: '阅读与思考',
  tools: '开源与工具速览',
}
const filters = {
  days: ['时间范围', { '7': '7 天', '14': '14 天', '30': '30 天' }],
  sort: [
    '排序',
    {
      combined: '综合推荐',
      community: '社区热度 HN',
      ai: 'AI 精选分',
      subscribers: '全站订阅数',
      recent: '最新发布',
    },
  ],
  section: ['板块', { all: '全部板块', ...sections }],
  source_origin: ['来源', { all: '全部来源', rss: '全站 RSS', explore: '公共目录', manual: '手动补录' }],
  status: [
    '状态',
    {
      active: '活跃候选',
      pending: '待处理',
      all: '全部状态',
      shortlisted: '已入围',
      deferred: '延后',
      skipped: '已跳过',
      published: '已发布',
    },
  ],
} as const
function Options({ list }: { list?: Section[] }) {
  return (
    <>
      {(list || Object.entries(sections).map(([key, title]) => ({ key, title }))).map((s) => (
        <option key={s.key} value={s.key}>
          {s.title}
        </option>
      ))}
    </>
  )
}
function download({ content, filename, content_type }: FileData) {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([content], { type: content_type }))
  a.download = filename
  document.body.appendChild(a)
  try {
    a.click()
  } finally {
    a.remove()
    setTimeout(() => URL.revokeObjectURL(a.href), 1000)
  }
}
function Modal({ children, close }: { children: ReactNode; close: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = ref.current
    if (dialog && !dialog.open) dialog.showModal()
  }, [])
  return (
    <dialog ref={ref} onCancel={close}>
      <button className="secondary" onClick={close}>
        关闭
      </button>
      {children}
    </dialog>
  )
}
const formats = {
  preview: '排版预览',
  markdown: 'Markdown',
  html: '邮件 HTML',
  wechat: '微信公众号 HTML',
  social: '社媒摘要',
}
function Preview({ issue }: { issue: Issue }) {
  const [format, choose] = useState('preview'),
    [file, set] = useState<FileData>(),
    [message, tell] = useState('')
  useEffect(() => {
    let live = true
    set(undefined)
    tell('')
    if (format !== 'preview')
      api
        .export(issue.id, format)
        .then((r) => live && set(r.data))
        .catch(() => live && tell('导出失败'))
    return () => {
      live = false
    }
  }, [issue.id, format])
  return (
    <>
      <div className="nw-row">
        {Object.entries(formats).map(([k, v]) => (
          <button key={k} className={format === k ? '' : 'secondary'} onClick={() => choose(k)}>
            {v}
          </button>
        ))}
      </div>
      {format === 'preview' ? (
        <IssueBody issue={issue} />
      ) : file ? (
        <>
          <button
            onClick={async () => {
              try {
                await navigator.clipboard.writeText(file.content)
                tell('已复制')
              } catch {
                tell('请手动复制')
              }
            }}
          >
            一键复制
          </button>{' '}
          <button onClick={() => download(file)}>下载文件</button>
          <pre>{file.content}</pre>
        </>
      ) : (
        !message && '正在导出…'
      )}
      <p role="status">{message}</p>
    </>
  )
}
function SectionEditor({ issue, change }: { issue: Issue; change: (sections: Section[]) => void }) {
  const { sections, items } = issue
  function apply(next: Section[]) {
    change(next.map((section, sort_order) => ({ ...section, sort_order })))
  }
  function add() {
    let n = 1
    while (sections.some((s) => s.key === 'custom_' + n)) n++
    apply([...sections, { key: 'custom_' + n, title: '', description: '', sort_order: sections.length }])
  }
  return (
    <details className="nw-sections">
      <summary>编辑板块（{sections.length}）</summary>
      {sections.map((s, index) => {
        const used = items?.some((item) => item.section_key === s.key)
        function move(delta: number) {
          const next = [...sections]
          next.splice(index, 1)
          next.splice(index + delta, 0, s)
          apply(next)
        }
        return (
          <div key={s.key}>
            <label>
              板块标题 {index + 1}
              <input
                required
                pattern=".*\S.*"
                value={s.title}
                onChange={(e) => apply(sections.map((row) => (row === s ? { ...s, title: e.target.value } : row)))}
              />
            </label>
            <label>
              板块简介 {index + 1}
              <textarea
                value={s.description || ''}
                onChange={(e) =>
                  apply(sections.map((row) => (row === s ? { ...s, description: e.target.value } : row)))
                }
              />
            </label>
            <div className="nw-row">
              <button className="secondary" type="button" disabled={!index} onClick={() => move(-1)}>
                上移板块
              </button>
              <button
                className="secondary"
                type="button"
                disabled={index === sections.length - 1}
                onClick={() => move(1)}
              >
                下移板块
              </button>
              <button
                className="secondary"
                type="button"
                disabled={used || sections.length === 1}
                onClick={() => apply(sections.filter((row) => row !== s))}
              >
                删除板块
              </button>
              <small>{used ? '请先移走条目再删除' : sections.length === 1 ? '至少保留一个板块' : ''}</small>
            </div>
          </div>
        )
      })}
      <button type="button" className="secondary" onClick={add}>
        新增板块
      </button>
      <small> 点击「保存本期」后生效</small>
    </details>
  )
}
function ItemForm({
  changed,
  item,
  list,
  save,
  move,
  drop,
  index,
  count,
}: {
  changed: () => void
  item: Item
  list: Section[]
  save: (item: Item) => void
  move: (delta: number) => void
  drop: () => void
  index: number
  count: number
}) {
  return (
    <form
      onChange={changed}
      onSubmit={(e) => {
        e.preventDefault()
        const d = new FormData(e.currentTarget)
        const get = (key: string) => String(d.get(key))
        save({
          ...item,
          title: get('title'),
          summary: get('summary'),
          editor_comment: get('editor_comment'),
          section_key: get('section_key'),
          tags: get('tags')
            .split(/[,，]/)
            .map((t) => t.trim())
            .filter(Boolean),
        })
      }}
    >
      <input required aria-label="条目标题" name="title" defaultValue={item.title} />
      <textarea aria-label="导读摘要" placeholder="导读摘要" name="summary" defaultValue={item.summary} />
      <textarea
        aria-label="编辑点评"
        placeholder="编辑点评"
        name="editor_comment"
        defaultValue={item.editor_comment}
      />
      <input aria-label="标签" placeholder="标签，逗号分隔" name="tags" defaultValue={item.tags?.join(', ')} />
      <div className="nw-row">
        <select aria-label="所属板块" name="section_key" defaultValue={item.section_key}>
          <Options list={list} />
        </select>
        <button>保存条目</button>
        {[-1, 1].map((n) => (
          <button
            className="secondary"
            type="button"
            key={n}
            disabled={index + n < 0 || index + n >= count}
            onClick={() => move(n)}
          >
            {n < 0 ? '上移' : '下移'}
          </button>
        ))}
        <button className="secondary" type="button" onClick={drop}>
          移除
        </button>
      </div>
    </form>
  )
}
export default function AdminNewsletterPage() {
  const [issues, list] = useState<Summary[]>([]),
    [issue, set] = useState<Issue>(),
    [subs, count] = useState<Subscribers>(),
    [pool, fill] = useState<Pool>()
  const [query, filter] = useState<Record<string, string>>({
    days: '7',
    sort: 'combined',
    section: 'all',
    source_origin: 'all',
    status: 'active',
    q: '',
  })
  const [community, toggle] = useState(false),
    [offset, page] = useState(0),
    [revision, refresh] = useState(0)
  const [busy, lock] = useState(''),
    [msg, tell] = useState(''),
    [modal, open] = useState(''),
    [editing, tab] = useState(false),
    [titles, suggest] = useState<string[]>([]),
    [metadataDirty, mark] = useState(false),
    [pendingItems, pending] = useState<number[]>([]),
    [poolError, setPoolError] = useState(false)
  const dirty = metadataDirty || pendingItems.length > 0
  const id = issue?.id,
    published = issue?.status === 'published',
    stats = pool?.stats
  const [savedKeys, saveKeys] = useState<string[]>([])
  function ready(key: string) {
    if (savedKeys.includes(key)) return true
    tell('请先保存本期，再向新增板块添加文章')
    return false
  }
  function select(i: Issue) {
    saveKeys(i.sections.map((s) => s.key))
    set(i)
    mark(false)
    suggest([])
    page(0)
  }
  function edit(fields: Partial<Issue>) {
    if (issue) {
      set({ ...issue, ...fields })
      mark(true)
    }
  }
  async function run(job: () => Promise<unknown>, label = '处理中…') {
    lock(label)
    tell('')
    try {
      await job()
      refresh((v) => v + 1)
    } catch (e) {
      tell((e as { response?: { data?: { error?: string } } }).response?.data?.error || '操作失败，请重试')
    } finally {
      lock('')
    }
  }
  useEffect(() => {
    let live = true
    api
      .subscribers()
      .then((r) => live && count(r.data))
      .catch(() => live && tell('订阅者加载失败'))
    lock('加载中…')
    api
      .list()
      .then(async (r) => {
        if (!live) return
        const all = r.data.issues || []
        list(all)
        if (all.length) {
          const r = await api.get(all[0].id)
          if (live) select(r.data.issue)
        }
      })
      .catch(() => live && tell('期次加载失败'))
      .finally(() => live && lock(''))
    return () => {
      live = false
    }
  }, [])
  useEffect(() => {
    let live = true
    setPoolError(false)
    fill(undefined)
    const timer = setTimeout(
      () =>
        api
          .pool({ ...query, issue_id: id, min_community: community, offset, limit: 50 })
          .then((r) => live && fill(r.data))
          .catch(() => live && setPoolError(true)),
      200,
    )
    return () => {
      live = false
      clearTimeout(timer)
    }
  }, [query, id, community, offset, revision])
  function updateItems(job: Promise<unknown>, savedId?: number) {
    return run(async () => {
      await job
      if (id) {
        const { data } = await api.get(id)
        set((old) => old && { ...old, items: data.issue.items })
      }
      if (savedId) pending((old) => old.filter((id) => id !== savedId))
      tell('已更新')
    })
  }
  function adopt(i: Issue) {
    select(i)
    list((old) => [i, ...old.filter((a) => a.id !== i.id)])
  }
  return (
    <div className="nw">
      <h1>周刊工作台</h1>
      <div role="status">{busy || msg}</div>
      <fieldset disabled={!!busy}>
        <div className="nw-row">
          <select
            aria-label="选择期次"
            disabled={dirty}
            value={id || ''}
            onChange={(e) => {
              const n = Number(e.target.value)
              run(async () => select((await api.get(n)).data.issue))
            }}
          >
            {!id && <option value="">选择期次</option>}
            {issues.map((i) => (
              <option key={i.id} value={i.id}>
                #{i.issue_number} {i.title} · {i.status === 'published' ? '已发布' : '草稿'}
              </option>
            ))}
          </select>
          <button
            disabled={dirty}
            onClick={() =>
              run(async () => {
                adopt((await api.create()).data.issue)
                tab(true)
              })
            }
          >
            新建一期
          </button>
          {issue && (
            <>
              <b>{published ? '已发布' : '草稿'}</b>
              <button className="secondary" disabled={dirty} onClick={() => open('preview')}>
                预览与导出
              </button>
              <button
                disabled={dirty}
                onClick={() => {
                  if (confirm(published ? '撤回公开周刊？' : '确认公开发布本期？'))
                    run(async () => adopt((await api.publish(issue.id, published)).data.issue))
                }}
              >
                {published ? '撤回草稿' : '发布本期'}
              </button>
              {issue.status === 'draft' && (
                <button
                  className="secondary"
                  onClick={() => {
                    if (!confirm('确认删除草稿《' + issue.title + '》及全部条目？此操作无法撤销。')) return
                    run(async () => {
                      await api.remove(issue.id)
                      const rest = issues.filter((i) => i.id !== issue.id)
                      list(rest)
                      set(undefined)
                      pending([])
                      mark(false)
                      page(0)
                      if (rest.length) select((await api.get(rest[0].id)).data.issue)
                      tell('草稿已删除')
                    })
                  }}
                >
                  删除草稿
                </button>
              )}
            </>
          )}
          <button className="secondary" onClick={() => open('subs')}>
            订阅者 ({subs?.active_count ?? '—'})
          </button>
        </div>
        {dirty && (
          <p>
            请先保存{metadataDirty && '本期信息'}
            {pendingItems.length > 0 && '（' + pendingItems.length + ' 个条目待保存）'}，再切换、预览或发布。
          </p>
        )}
        <div className="nw-tabs">
          <button aria-pressed={!editing} onClick={() => tab(false)}>
            选题池
          </button>
          <button aria-pressed={editing} onClick={() => tab(true)}>
            本期编排
          </button>
        </div>
        <div className="nw-grid" data-edit={editing}>
          <section>
            <h2>选题池</h2>
            {stats && (
              <p>
                候选 {stats.total_candidates} · 有互动 {stats.with_community_signals} · AI 已评分 {stats.ai_scored}{' '}
                · 已入围 {stats.shortlisted}
              </p>
            )}
            <div className="nw-row">
              {Object.entries(filters).map(([k, [name, options]]) => (
                <select
                  key={k}
                  aria-label={name}
                  value={query[k]}
                  onChange={(e) => {
                    filter({ ...query, [k]: e.target.value })
                    page(0)
                  }}
                >
                  {Object.entries(options).map(([v, t]) => (
                    <option key={v} value={v}>
                      {t}
                    </option>
                  ))}
                </select>
              ))}
              <input
                type="search"
                placeholder="搜索关键词"
                value={query.q}
                onChange={(e) => {
                  filter({ ...query, q: e.target.value })
                  page(0)
                }}
              />
              <label>
                <input
                  type="checkbox"
                  checked={community}
                  onChange={(e) => {
                    toggle(e.target.checked)
                    page(0)
                  }}
                />{' '}
                仅看有社区互动
              </label>
              <button
                onClick={() =>
                  run(async () => {
                    const { data } = await api.score(+query.days)
                    tell('已评分 ' + data.scored + '，失败 ' + data.failed)
                  }, 'AI 评分中…')
                }
              >
                AI 批量初筛评分（Top 10）
              </button>
            </div>
            <details>
              <summary>＋ 手动添加链接</summary>
              <form
                onSubmit={(e) => {
                  e.preventDefault()
                  const form = e.currentTarget,
                    d = new FormData(form)
                  if (d.has('join') && !ready(String(d.get('section_key')))) return
                  updateItems(
                    api
                      .manual({
                        url: String(d.get('url')),
                        title: String(d.get('title')),
                        source_name: String(d.get('source_name')),
                        summary: String(d.get('summary')),
                        section_key: String(d.get('section_key')),
                        issue_id: d.has('join') ? id || 0 : 0,
                      })
                      .then(() => form.reset()),
                  )
                }}
              >
                <input type="url" pattern="https?://.+" required name="url" placeholder="https://" />
                <input name="title" placeholder="标题（可选）" />
                <input name="source_name" placeholder="来源（可选）" />
                <textarea name="summary" placeholder="摘要（可选）" />
                <select aria-label="补录板块" name="section_key">
                  <Options list={issue?.sections} />
                </select>
                <label>
                  <input name="join" type="checkbox" disabled={!id} /> 直接加入本期
                </label>
                <button>添加链接</button>
              </form>
            </details>
            {poolError ? (
              <button onClick={() => refresh((v) => v + 1)}>选题池加载失败，点击重试</button>
            ) : !pool ? (
              '正在加载候选…'
            ) : !pool.candidates?.length ? (
              '暂无匹配的候选'
            ) : (
              pool.candidates.map((c) => {
                const d = c.ai_dimensions,
                  hint = c.ai_section || c.suggested_section || 'ai',
                  section =
                    issue?.sections.find((s) => s.key === hint)?.title || sections[hint as keyof typeof sections]
                return (
                  <form
                    key={c.url}
                    onSubmit={(e) => {
                      e.preventDefault()
                      const key = String(new FormData(e.currentTarget).get('section'))
                      if (id && ready(key)) updateItems(api.add(id, c, key))
                    }}
                  >
                    <h3>
                      <a
                        href={/^https?:\/\//i.test(c.url) ? c.url : undefined}
                        target="_blank"
                        rel="noopener noreferrer"
                      >
                        {c.title || c.url} ↗
                      </a>
                    </h3>
                    <small>
                      {c.source_name} · {c.published_at?.slice(0, 10)} ·{' '}
                      {c.source_origin === 'manual' ? '手动' : c.source_origin === 'explore' ? 'Explore' : 'RSS'}
                    </small>
                    <b>
                      HN {c.community_score}　点赞 {c.like_count} · 收藏 {c.save_count} · 独立读者 {c.reader_count}{' '}
                      · 订阅 {c.subscriber_count}
                    </b>
                    {c.ai_score != null && (
                      <>
                        <b>
                          AI {c.ai_score} 分　
                          {d && (
                            <>
                              深度 {d.depth} · 实用 {d.practicality} · 创新 {d.novelty} · 相关 {d.relevance}
                            </>
                          )}
                          　建议 {section}
                        </b>
                        <p>{c.ai_reason}</p>
                      </>
                    )}
                    <p>{c.ai_summary || c.summary}</p>
                    <div className="nw-row">
                      <select key={id + '-' + hint} name="section" aria-label="加入板块" defaultValue={hint}>
                        <Options list={issue?.sections} />
                      </select>
                      <button disabled={!id || c.in_issue}>{c.in_issue ? '已入选' : '加入本期'}</button>
                      {Object.entries({ deferred: '延后', skipped: '跳过', pending: '恢复待处理' }).map(
                        ([status, t]) => (
                          <button
                            className="secondary"
                            key={status}
                            type="button"
                            onClick={() => run(() => api.state(c, status))}
                          >
                            {t}
                          </button>
                        ),
                      )}
                    </div>
                  </form>
                )
              })
            )}
            {pool && pool.total > 50 && (
              <>
                <button disabled={!offset} onClick={() => page(offset - 50)}>
                  上一页
                </button>{' '}
                <button disabled={offset + 50 >= pool.total} onClick={() => page(offset + 50)}>
                  下一页
                </button>
              </>
            )}
          </section>
          <section>
            <h2>本期编排 · {issue?.items?.length || 0} 篇</h2>
            {!issue ? (
              '新建一期，开始选择文章。'
            ) : (
              <>
                <form
                  onSubmit={(e) => {
                    e.preventDefault()
                    run(async () => {
                      adopt((await api.save(issue)).data.issue)
                      tell('本期已保存')
                    })
                  }}
                >
                  {(['title', 'subtitle', 'slug', 'period_start', 'period_end'] as const).map((key, n) => (
                    <label key={key}>
                      {['标题', '副标题', 'Slug', '周期开始', '周期结束'][n]}
                      <input
                        type={n > 2 ? 'date' : 'text'}
                        required={n !== 1}
                        value={n > 2 ? issue[key].slice(0, 10) : issue[key]}
                        onChange={(e) =>
                          edit({
                            [key]:
                              e.target.value +
                              (n > 2 && e.target.value ? issue[key].slice(10) || 'T00:00:00Z' : ''),
                          })
                        }
                      />
                    </label>
                  ))}
                  <label>
                    卷首语 · Markdown
                    <textarea
                      rows={7}
                      value={issue.editorial}
                      onChange={(e) => edit({ editorial: e.target.value })}
                    />
                  </label>
                  <button
                    type="button"
                    className="secondary"
                    onClick={() =>
                      run(async () => {
                        const { data } = await api.generate(issue.id)
                        suggest(data.title_suggestions)
                        edit({ editorial: data.editorial })
                      }, '正在生成卷首语…')
                    }
                  >
                    AI 生成卷首语与标题建议
                  </button>
                  {titles?.map((t) => (
                    <button key={t} type="button" className="secondary" onClick={() => edit({ title: t })}>
                      {t}
                    </button>
                  ))}
                  <SectionEditor issue={issue} change={(sections) => edit({ sections })} />
                  <button>保存本期</button>
                </form>
                {issue.sections.map((s) => {
                  const entries = (issue.items || [])
                    .filter((a) => a.section_key === s.key)
                    .sort((a, b) => a.sort_order - b.sort_order)
                  return (
                    <details open={!!entries.length} key={s.key}>
                      <summary>
                        {s.title} · {entries.length}
                      </summary>
                      {entries.map((a, n) => (
                        <ItemForm
                          key={a.id}
                          item={a}
                          changed={() => pending((old) => (old.includes(a.id) ? old : [...old, a.id]))}
                          list={issue.sections}
                          index={n}
                          count={entries.length}
                          save={(item) => ready(item.section_key) && updateItems(api.update(issue.id, item), a.id)}
                          drop={() => {
                            if (confirm('确认移除这篇文章？')) updateItems(api.drop(issue.id, a.id), a.id)
                          }}
                          move={(delta) => {
                            const sorted = [...entries]
                            sorted.splice(n, 1)
                            sorted.splice(n + delta, 0, a)
                            updateItems(
                              api.reorder(
                                issue.id,
                                issue.sections.flatMap((group) =>
                                  group.key === s.key
                                    ? sorted
                                    : issue.items
                                        .filter((i) => i.section_key === group.key)
                                        .sort((a, b) => a.sort_order - b.sort_order),
                                ),
                              ),
                            )
                          }}
                        />
                      ))}
                    </details>
                  )
                })}
              </>
            )}
          </section>
        </div>
      </fieldset>
      {modal && (
        <Modal close={() => open('')}>
          {modal === 'preview' && issue ? (
            <Preview issue={issue} />
          ) : (
            <>
              <h2>活跃订阅者</h2>
              <button
                onClick={() =>
                  run(async () =>
                    download({
                      content: (await api.csv()).data,
                      filename: 'subscribers.csv',
                      content_type: 'text/csv',
                    }),
                  )
                }
              >
                导出 CSV
              </button>
              <p>{busy || msg}</p>
              {subs?.subscribers?.map((s) => (
                <p key={s.email}>
                  {s.email} · {s.subscribed_at.slice(0, 10)}
                </p>
              ))}
            </>
          )}
        </Modal>
      )}
    </div>
  )
}
