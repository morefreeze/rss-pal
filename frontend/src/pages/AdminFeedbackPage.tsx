import { useEffect, useRef, useState, type FormEvent } from 'react'
import { deleteAdminFeedback, feedbackCategoryLabels, feedbackStatusLabels, getAdminFeedback, listAdminFeedback, updateAdminFeedback, type AdminFeedbackDTO, type AdminFeedbackFilters, type FeedbackCounts, type FeedbackStatus } from '../api/feedback'
import FeedbackAttachmentImage from '../components/FeedbackAttachmentImage'
import './AdminFeedbackPage.css'

function errorMessage(error: unknown, fallback: string): string {
  const response = (error as { response?: { status?: number; data?: { error?: string } } })?.response
  if (response?.status === 403) return '权限不足，仅管理员可操作用户反馈'
  return response?.data?.error || fallback
}

function safePageURL(raw: string): string | null {
  // Backslashes and controls can normalize into protocol-relative navigation in browsers.
  if (!raw || /[\\\u0000-\u0020\u007f]/.test(raw)) return null
  if (raw.startsWith('/') && !raw.startsWith('//')) return raw
  if (!/^https?:\/\//i.test(raw)) return null
  try {
    const url = new URL(raw)
    return url.hostname && !url.username && !url.password ? raw : null
  } catch { return null }
}

export default function AdminFeedbackPage({ user }: { user?: { is_admin: boolean } | null }) {
  const isAdmin = user?.is_admin === true
  const [filters, setFilters] = useState<AdminFeedbackFilters>({ status: '', category: '', source: 'all', q: '', limit: 20, offset: 0 })
  const [search, setSearch] = useState('')
  const [revision, setRevision] = useState(0)
  const [items, setItems] = useState<AdminFeedbackDTO[]>([])
  const [total, setTotal] = useState(0)
  const [counts, setCounts] = useState<FeedbackCounts | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [selectedId, setSelectedId] = useState<number | null>(null)
  const [detail, setDetail] = useState<AdminFeedbackDTO | null>(null)
  const [detailLoading, setDetailLoading] = useState(false)
  const [detailError, setDetailError] = useState('')
  const [detailRevision, setDetailRevision] = useState(0)
  const [busy, setBusy] = useState(false)
  const locked = useRef(false)
  const mounted = useRef(false)
  const [status, setStatus] = useState<FeedbackStatus>('open')
  const [reply, setReply] = useState('')
  const [note, setNote] = useState('')
  useEffect(() => { mounted.current = true; return () => { mounted.current = false } }, [])

  useEffect(() => {
    if (!isAdmin) return
    let active = true
    setLoading(true); setError('')
    listAdminFeedback(filters).then(result => {
      if (!active) return
      // Deleting the only record on a trailing page returns to the preceding page.
      if (result.items.length === 0 && (filters.offset || 0) > 0) {
        setFilters(current => ({ ...current, offset: Math.max(0, (current.offset || 0) - 20) }))
        return
      }
      setItems(result.items); setTotal(result.total); setCounts(result.counts)
    }).catch(cause => { if (active) { setItems([]); setError(errorMessage(cause, '加载反馈失败，请稍后重试')) } })
      .finally(() => { if (active) setLoading(false) })
    return () => { active = false }
  }, [isAdmin, filters, revision])

  useEffect(() => {
    setDetail(null); setDetailError('')
    if (!isAdmin || selectedId === null) return
    let active = true
    setDetailLoading(true)
    getAdminFeedback(selectedId).then(result => {
      if (!active) return
      setDetail(result); setStatus(result.status); setReply(result.admin_reply); setNote(result.admin_note)
    }).catch(cause => { if (active) setDetailError(errorMessage(cause, '加载反馈详情失败，请重试')) })
      .finally(() => { if (active) setDetailLoading(false) })
    return () => { active = false }
  }, [isAdmin, selectedId, detailRevision])

  const applyFilter = (patch: AdminFeedbackFilters) => {
    setFilters(current => ({ ...current, ...patch, offset: 0 }))
    setNotice('')
  }
  const save = async (event: FormEvent) => {
    event.preventDefault()
    if (!detail || locked.current) return
    if ([...reply.trim()].length > 5000 || [...note.trim()].length > 5000) { setDetailError('回复和备注最多各 5000 个字符'); return }
    locked.current = true; setBusy(true); setDetailError(''); setNotice('')
    try {
      const updated = await updateAdminFeedback(detail.id, { status, admin_reply: reply, admin_note: note })
      if (!mounted.current) return
      setDetail(updated); setStatus(updated.status); setReply(updated.admin_reply); setNote(updated.admin_note)
      setNotice('反馈已更新'); setRevision(value => value + 1)
    } catch (cause) { if (mounted.current) setDetailError(errorMessage(cause, '保存失败，请稍后重试')) }
    finally { locked.current = false; if (mounted.current) setBusy(false) }
  }
  const remove = async () => {
    if (!detail || locked.current || !window.confirm(`确认删除反馈 #${detail.id}？截图也将被删除，此操作不可恢复。`)) return
    locked.current = true; setBusy(true); setDetailError(''); setNotice('')
    try {
      await deleteAdminFeedback(detail.id)
      if (!mounted.current) return
      setSelectedId(null); setDetail(null); setNotice('反馈已删除'); setRevision(value => value + 1)
    } catch (cause) { if (mounted.current) setDetailError(errorMessage(cause, '删除失败，请稍后重试')) }
    finally { locked.current = false; if (mounted.current) setBusy(false) }
  }

  if (!isAdmin) return <div className="card">仅管理员可访问用户反馈</div>
  const pageURL = detail ? safePageURL(detail.page_url) : null
  const offset = filters.offset || 0
  return <div className="feedback-admin">
    <h2>用户反馈</h2>
    <p className="text-muted">查看问题、建议和截图，回复用户并记录处理进展。</p>
    <div className="feedback-kpis" aria-label="全局反馈统计">
      {(['total', 'open', 'in_progress', 'resolved', 'closed'] as const).map(key => <button type="button" className="card" key={key} aria-label={`${key === 'total' ? '全部' : feedbackStatusLabels[key]} ${counts ? counts[key] : '—'}`} aria-pressed={(filters.status || 'total') === key} disabled={busy} onClick={() => applyFilter({ status: key === 'total' ? '' : key })}>
        <span>{key === 'total' ? '全部' : feedbackStatusLabels[key]}</span><strong>{counts ? counts[key] : '—'}</strong>
      </button>)}
    </div>
    <form className="feedback-filters" onSubmit={event => { event.preventDefault(); applyFilter({ q: [...search.trim()].slice(0, 100).join('') }) }}>
      <select aria-label="反馈状态筛选" value={filters.status} disabled={busy} onChange={event => applyFilter({ status: event.target.value as AdminFeedbackFilters['status'] })}><option value="">全部状态</option>{Object.entries(feedbackStatusLabels).map(([value, label]) => <option value={value} key={value}>{label}</option>)}</select>
      <select aria-label="反馈类型筛选" value={filters.category} disabled={busy} onChange={event => applyFilter({ category: event.target.value as AdminFeedbackFilters['category'] })}><option value="">全部类型</option>{Object.entries(feedbackCategoryLabels).map(([value, label]) => <option value={value} key={value}>{label}</option>)}</select>
      <select aria-label="反馈来源筛选" value={filters.source} disabled={busy} onChange={event => applyFilter({ source: event.target.value as AdminFeedbackFilters['source'] })}><option value="all">全部来源</option><option value="user">登录用户</option><option value="anonymous">匿名访客</option></select>
      <input aria-label="搜索反馈" value={search} onChange={event => setSearch(event.target.value)} placeholder="标题、内容、联系方式或 #编号" />
      <button type="submit" className="btn-primary" disabled={busy}>搜索</button>
      <button type="button" className="btn-ghost" disabled={busy || loading} onClick={() => setRevision(value => value + 1)}>刷新</button>
    </form>
    {error && <p className="feedback-error" role="alert">{error}</p>}
    {notice && <p className="feedback-admin-notice" role="status">{notice}</p>}
    <div className="feedback-admin-workspace">
      <section className="feedback-admin-list" aria-label="反馈列表">
        {loading ? <p role="status">正在加载反馈…</p> : <>
          {!error && items.length === 0 && <p className="card">没有符合条件的反馈</p>}
          {items.map(item => <button type="button" className="card feedback-list-item" key={item.id} disabled={busy} aria-pressed={selectedId === item.id} onClick={() => { setSelectedId(item.id); setNotice('') }}>
            <strong>#{item.id} {item.title || '未填写标题'}</strong>
            <span className="feedback-meta"><span className={`feedback-badge feedback-status-${item.status}`}>{feedbackStatusLabels[item.status]}</span><span className="feedback-badge">{feedbackCategoryLabels[item.category]}</span></span>
            <span className="feedback-list-excerpt">{item.content}</span>
            <span className="text-muted text-sm">{item.user_id === null ? '匿名访客' : item.nickname || item.username} · {new Date(item.created_at).toLocaleString('zh-CN')}</span>
          </button>)}
        </>}
        <div className="feedback-pagination"><button className="btn-ghost" disabled={busy || loading || offset === 0} onClick={() => setFilters(current => ({ ...current, offset: Math.max(0, offset - 20) }))}>上一页</button><span className="text-muted">第 {Math.floor(offset / 20) + 1} 页 · 共 {total} 条</span><button className="btn-ghost" disabled={busy || loading || offset + 20 >= total} onClick={() => setFilters(current => ({ ...current, offset: offset + 20 }))}>下一页</button></div>
      </section>
      <div className="feedback-inspector">
        {selectedId === null && <p className="card text-muted">选择一条反馈查看详情</p>}
        {selectedId !== null && detailLoading && <p role="status">正在加载反馈详情…</p>}
        {detailError && <p className="feedback-error" role="alert">{detailError}</p>}
        {selectedId !== null && !detail && !detailLoading && <button className="btn-ghost" onClick={() => setDetailRevision(value => value + 1)}>重试加载详情</button>}
        {detail && <section className="card feedback-detail" aria-label={`反馈详情 #${detail.id}`}>
          <h3>#{detail.id} {detail.title || '未填写标题'}</h3>
          <div className="feedback-meta"><span className="feedback-badge">{feedbackCategoryLabels[detail.category]}</span><span className="text-muted">{new Date(detail.created_at).toLocaleString('zh-CN')}</span></div>
          <dl><dt>提交人</dt><dd>{detail.user_id === null ? '匿名访客（或账号已删除）' : `${detail.nickname || detail.username} (@${detail.username}，用户 #${detail.user_id})`}</dd><dt>联系方式</dt><dd>{detail.contact || '未提供'}</dd><dt>所在页面</dt><dd>{pageURL ? <a href={pageURL} target="_blank" rel="noopener noreferrer">{detail.page_url}</a> : detail.page_url || '未提供'}</dd></dl>
          <p className="feedback-content">{detail.content}</p>
          <details><summary>客户端环境信息</summary><pre>{JSON.stringify(detail.client_context, null, 2)}</pre></details>
          <div className="feedback-images">{detail.attachments.map(attachment => <FeedbackAttachmentImage key={attachment.id} feedbackId={detail.id} attachment={attachment} admin />)}</div>
          <form onSubmit={save}><fieldset disabled={busy} className="feedback-fields">
            <label>处理状态<select value={status} onChange={event => setStatus(event.target.value as FeedbackStatus)}>{Object.entries(feedbackStatusLabels).map(([value, label]) => <option key={value} value={value}>{label}</option>)}</select></label>
            <label>管理员回复（登录用户可见）<textarea rows={5} value={reply} onChange={event => setReply(event.target.value)} /></label>
            {detail.user_id === null && <p className="text-muted text-sm">匿名访客无法在线查看回复，请通过其留下的联系方式沟通。</p>}
            <label>内部备注（仅管理员可见）<textarea rows={4} value={note} onChange={event => setNote(event.target.value)} /></label>
            <p className="text-muted text-sm">回复和备注最多各 5000 个字符。</p>
            <div className="feedback-actions"><button type="button" className="btn-ghost feedback-delete" onClick={() => void remove()}>删除反馈</button><button type="submit" className="btn-primary">{busy ? '处理中…' : '保存修改'}</button></div>
          </fieldset></form>
        </section>}
      </div>
    </div>
  </div>
}
