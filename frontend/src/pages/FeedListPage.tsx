import { emitFunnelOnce } from '../utils/funnel'
import { progressAccountId } from '../utils/progressSaveQueue'
import { markCurrentUserActivated } from '../utils/activationState'
import { within } from '../utils/firstArticle'
import SourceDirectory from '../components/SourceDirectory'
import { parsePublicationDate } from '../utils/publicationDate'
import OPMLTransfer from '../components/OPMLTransfer'
import UiIcon from '../components/UiIcon'
import { buildFeedFilterPath, rememberFeedFilter } from '../utils/feedFilterLink'
import { useState, useEffect, useRef } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import { getFeeds, getArticles, addFeed, deleteFeed, fetchFeedNow, previewFeed, toggleFeedActive, createOneoffLinkSet, capturePDFURL, getMyBookmarkletToken, Feed, FeedPreview } from '../api/client'
import { listFeedCatalog, type PublicCatalogItem } from '../api/feedCatalog'
import { getSourceDirectory, type FullSourceDirectory } from '../api/sourceDirectory'
import { toast } from '../utils/toast'
import { parseAuthIntent } from '../utils/authIntent'
import { hackerNewsItemURL } from '../utils/hackerNews'
import { feedTypeLabel } from '../utils/feedTypeLabel'
import { findStarterPack, type StarterPack } from '../data/starterPacks'
import { importStarterPack, packImportSummary } from '../utils/starterPackImport'

// isPDFURL returns true when the user-supplied URL looks like a PDF.
// Detection is intentionally URL-only (no HEAD probe) — the backend
// validates the content type after fetching.
function isPDFURL(u: string): boolean {
  const cleaned = u.trim().split('?')[0].split('#')[0].toLowerCase()
  return cleaned.endsWith('.pdf')
}

export default function FeedListPage() {
  const [catalog, setCatalog] = useState<PublicCatalogItem[]>([])
  const [catalogLoading, setCatalogLoading] = useState(true)
  const [catalogError, setCatalogError] = useState(false)
  const loadCatalog = async () => {
    setCatalogLoading(true); setCatalogError(false)
    try { setCatalog(await listFeedCatalog() || []) }
    catch { setCatalogError(true) }
    finally { setCatalogLoading(false) }
  }
  useEffect(() => { void loadCatalog() }, [])
  const [directory, setDirectory] = useState<FullSourceDirectory>()
  const [directoryLoading, setDirectoryLoading] = useState(true)
  const [directoryError, setDirectoryError] = useState(false)
  const directoryRequest = useRef<AbortController | null>(null)
  const loadDirectory = async () => {
    directoryRequest.current?.abort()
    const controller = new AbortController()
    directoryRequest.current = controller
    setDirectoryLoading(true)
    setDirectoryError(false)
    try {
      const data = await getSourceDirectory(controller.signal)
      if (!controller.signal.aborted) setDirectory(data || undefined)
    } catch {
      if (!controller.signal.aborted) setDirectoryError(true)
    } finally {
      if (!controller.signal.aborted) setDirectoryLoading(false)
    }
  }
  useEffect(() => {
    void loadDirectory()
    return () => directoryRequest.current?.abort()
  }, [])
  const navigate = useNavigate()
  const location = useLocation()
  const [directoryExpanded, setDirectoryExpanded] = useState(() => {
    try { return localStorage.getItem('rsspal:source-directory:expanded') !== 'false' } catch { return true }
  })
  const directorySection = useRef<HTMLElement>(null)
  const [scrollToDirectory, setScrollToDirectory] = useState(false)
  useEffect(() => {
    try { localStorage.setItem('rsspal:source-directory:expanded', String(directoryExpanded)) } catch {}
  }, [directoryExpanded])
  useEffect(() => {
    if (!scrollToDirectory || !directoryExpanded) return
    directorySection.current?.scrollIntoView?.({ block: 'start', behavior: 'smooth' })
    setScrollToDirectory(false)
  }, [directoryExpanded, scrollToDirectory])
  const showDirectory = () => {
    setDirectoryExpanded(true)
    setScrollToDirectory(true)
  }
  const [feeds, setFeeds] = useState<Feed[]>([])
  const [newUrl, setNewUrl] = useState('')
  const [loading, setLoading] = useState(true)
  const [fetchingId, setFetchingId] = useState<number | null>(null)
  const [previewing, setPreviewing] = useState(false)
  const [previewStatus, setPreviewStatus] = useState('')
  const [preview, setPreview] = useState<FeedPreview | null>(null)
  const [previewError, setPreviewError] = useState('')
  const [adding, setAdding] = useState(false)
  const [addSuccess, setAddSuccess] = useState('')
  const [firstSubscription, setFirstSubscription] = useState(false)
  const visit = useRef(location.key)
  visit.current = location.key
  const [capturedHNArticleID, setCapturedHNArticleID] = useState<number | null>(null)
  const previewTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const consumedSubscribeIntents = useRef(new Set<string>())
  const previewGeneration = useRef(0)
  const previewAbortController = useRef<AbortController | null>(null)
  const mounted = useRef(true)
  const [packRequest, setPackRequest] = useState<{ pack: StarterPack; target: string }>()
  const startedPack = useRef<typeof packRequest>()
  const [packStatus, setPackStatus] = useState('')
  const [packActions, setPackActions] = useState<{ retry: string; read: string }>()
  const currentURL = useRef('')
  currentURL.current = location.pathname + location.search + location.hash

  useEffect(() => {
    const params = new URLSearchParams(location.search)
    if (!params.has('pack')) return
    const intent = parseAuthIntent(`?intent=pack&${params.toString()}`)
    params.delete('pack')
    const target = location.pathname + (params.size ? `?${params}` : '') + location.hash
    navigate(target, { replace: true })
    const pack = intent.kind === 'pack' ? findStarterPack(intent.pack) : undefined
    if (pack) setPackRequest({ pack, target })
    else setPackStatus('未找到这个订阅合集，请浏览精选合集重新选择。')
  }, [location.pathname, location.search, location.hash, navigate])

  useEffect(() => {
    if (!packRequest || startedPack.current === packRequest || currentURL.current !== packRequest.target) return
    startedPack.current = packRequest
    const owner = progressAccountId()
    const startVisit = visit.current
    const active = () => mounted.current && progressAccountId() === owner && visit.current === startVisit
    setPackActions(undefined)
    setPackStatus(`正在订阅「${packRequest.pack.title}」并准备首篇文章…`)
    void importStarterPack(packRequest.pack, { isActive: active }).then(async result => {
      if (!active() || result.cancelled) return
      setPackStatus(packImportSummary(packRequest.pack, result))
      if (result.failed === 0 && result.firstArticle) {
        navigate(`/articles/${result.firstArticle.id}`, { state: { from: '/articles' } })
      } else {
        if (result.failed > 0) setPackActions({
          retry: `/packs/${packRequest.pack.id}`,
          read: result.firstArticle ? `/articles/${result.firstArticle.id}` : '/articles',
        })
        try {
          const latest = await getFeeds()
          if (active()) setFeeds(latest || [])
        } catch { /* Keep the confirmed import summary if the list refresh fails. */ }
      }
    }).catch(() => { if (active()) setPackStatus('暂时无法完成合集订阅，请前往精选合集重试；已添加的来源会自动跳过。') })
  }, [packRequest, location.key, navigate])

  useEffect(() => { loadFeeds() }, [])
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      if (previewTimer.current) {
        clearTimeout(previewTimer.current)
        previewTimer.current = null
      }
      const controller = previewAbortController.current
      // React StrictMode immediately re-runs effects after its development-only
      // cleanup. Deferring the abort lets that remount retain the single intent
      // request, while a real unmount still cancels it before another task runs.
      queueMicrotask(() => {
        if (!mounted.current && previewAbortController.current === controller) {
          controller?.abort()
          previewAbortController.current = null
        }
      })
    }
  }, [])

  const loadFeeds = async () => {
    try {
      const data = await getFeeds()
      setFeeds(data || [])
      window.dispatchEvent(new Event('subscriptions-changed'))
    } finally {
      setLoading(false)
    }
  }

  const normalizeURL = (raw: string) => {
    const trimmed = raw.trim()
    if (trimmed && !/^https?:\/\//i.test(trimmed)) {
      return 'https://' + trimmed
    }
    return trimmed
  }

  const doPreview = async (url: string) => {
    const normalized = normalizeURL(url)
    if (!normalized) return
    previewAbortController.current?.abort()
    const controller = new AbortController()
    previewAbortController.current = controller
    const generation = ++previewGeneration.current
    setNewUrl(normalized)
    setPreviewing(true)
    setPreviewStatus('获取中...')
    setPreview(null)
    setPreviewError('')
    // After 4s show "probing RSS" hint so user knows it's still working
    if (previewTimer.current) clearTimeout(previewTimer.current)
    const timer = setTimeout(() => {
      if (mounted.current && !controller.signal.aborted && generation === previewGeneration.current) {
        setPreviewStatus('正在探测 RSS 地址...')
      }
    }, 4000)
    previewTimer.current = timer
    try {
      const result = await previewFeed(normalized, controller.signal)
      if (mounted.current && !controller.signal.aborted && generation === previewGeneration.current) setPreview(result)
    } catch (err: any) {
      const cancelled = controller.signal.aborted || err?.code === 'ERR_CANCELED' || err?.name === 'CanceledError'
      if (!cancelled && mounted.current && generation === previewGeneration.current) {
        setPreviewError(err?.response?.data?.error || '无法获取该地址的内容，请检查 URL 是否正确')
      }
    } finally {
      if (generation === previewGeneration.current) {
        if (previewTimer.current === timer) {
          clearTimeout(timer)
          previewTimer.current = null
        }
        if (previewAbortController.current === controller) {
          previewAbortController.current = null
        }
        if (mounted.current) {
          setPreviewing(false)
          setPreviewStatus('')
        }
      }
    }
  }

  useEffect(() => {
    const params = new URLSearchParams(location.search)
    const hasSubscriptionParams = params.has('add') || params.has('source')
    if (!hasSubscriptionParams) return

    const validAdd = params.getAll('add').length === 1 && params.get('add') === '1'
    const parsed = validAdd
      ? parseAuthIntent(`${location.search}&intent=subscribe`)
      : parseAuthIntent('')

    if (parsed.kind === 'subscribe') {
      const key = `${location.pathname}${location.search}`
      if (!consumedSubscribeIntents.current.has(key)) {
        consumedSubscribeIntents.current.add(key)
        void doPreview(parsed.source)
      }
    } else if (previewAbortController.current) {
      // An invalid replacement intent must not leave the previous request able
      // to update this screen after the malicious query is cleaned.
      ++previewGeneration.current
      previewAbortController.current.abort()
      previewAbortController.current = null
      if (previewTimer.current) {
        clearTimeout(previewTimer.current)
        previewTimer.current = null
      }
      if (mounted.current) {
        setPreviewing(false)
        setPreviewStatus('')
      }
    }
    // The intent is single-use. Removing it immediately also means a refresh
    // cannot repeat a backend preview request.
    navigate('/feeds', { replace: true })
    // doPreview intentionally is not a dependency: ordinary state changes and
    // manual previews must never replay the URL-carried intent.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [location.pathname, location.search, navigate])

  const handleSubmitPDF = async (rawUrl: string) => {
    const actualUrl = normalizeURL(rawUrl)
    if (!actualUrl) return
    setAdding(true)
    setAddSuccess('')
    try {
      const token = await getMyBookmarkletToken()
      const res = await capturePDFURL(actualUrl, token)
      if (res.status === 'processing') {
        toast.info(`⏳ 已入库，OCR 处理中（article ${res.article_id}）`)
      } else {
        toast.success(`✅ ${res.message}`)
      }
      setNewUrl('')
      setPreview(null)
      setPreviewError('')
    } catch (e: any) {
      toast.error(`❌ ${e?.response?.data?.error || e?.message || '抓取失败'}`)
    } finally {
      setAdding(false)
    }
  }

  const handlePreview = async (e: React.FormEvent) => {
    e.preventDefault()
    const hnURL = hackerNewsItemURL(newUrl)
    if (hnURL) {
      setAdding(true)
      setAddSuccess('')
      try {
        const result = await createOneoffLinkSet(hnURL, false)
        setAddSuccess('已保存 HN 帖子及讨论')
        setCapturedHNArticleID(result.parent_article_id)
        setNewUrl('')
        setPreview(null)
        setPreviewError('')
      } catch (err: any) {
        toast.error(err?.response?.data?.error || 'HN 帖子抓取失败，请重试')
      } finally { setAdding(false) }
      return
    }
    // PDF URLs skip the RSS-preview round-trip and go straight to the
    // bookmarklet PDF-capture pipeline (server fetches + extracts).
    if (isPDFURL(newUrl)) {
      await handleSubmitPDF(newUrl)
      return
    }
    doPreview(newUrl)
  }

  const handleConfirmAdd = async () => {
    if (!preview || adding) return
    const wasEmpty = feeds.length === 0
    const startVisit = visit.current
    const owner = progressAccountId()
    setFirstSubscription(wasEmpty)
    setAdding(true)
    setAddSuccess('')
    try {
      const actualUrl = preview.actual_url || newUrl.trim()
      const feed = await addFeed(actualUrl, preview.feed_type)
      if (progressAccountId() !== owner) return
      if (wasEmpty) emitFunnelOnce('first_subscribe')
      markCurrentUserActivated()
      setNewUrl('')
      setPreview(null)
      await loadFeeds().catch(() => {})
      // Auto-fetch after adding
      try {
        const result = await within(fetchFeedNow(feed.id), 12000)
        await loadFeeds().catch(() => {})
        setAddSuccess(`已添加「${result.feed_title || feed.url}」，抓取到 ${result.new_articles} 篇新文章${result.pending_articles ? '，其余文章将在后台继续获取' : ''}`)
      } catch {
        setAddSuccess('订阅已添加，后台将自动抓取文章')
      }
      if (wasEmpty) {
        const first = await within(getArticles({ feed_id: feed.id, limit: 1 }), 4000).then(rows => rows?.[0]).catch(() => undefined)
        if (first && mounted.current && visit.current === startVisit && progressAccountId() === owner) {
          toast.success('订阅成功，正在打开第一篇文章…')
          navigate(`/articles/${first.id}`, { state: { from: '/articles' } })
          return
        }
      }
      if (!wasEmpty) setTimeout(() => { if (mounted.current) setAddSuccess('') }, 5000)
    } catch (err: any) {
      toast.error(err?.response?.data?.error || '添加失败，请重试')
    } finally {
      setAdding(false)
    }
  }

  const handleCancelPreview = () => {
    setPreview(null)
    setPreviewError('')
  }

  const handleToggleActive = async (feed: Feed) => {
    try {
      await toggleFeedActive(feed.id, !feed.is_active, feed.title || feed.url)
      setFeeds(prev => prev.map(f => f.id === feed.id ? { ...f, is_active: !f.is_active } : f))
    } catch {
      toast.error('操作失败')
    }
  }

  const handleDelete = async (id: number) => {
    if (!confirm('确定删除此订阅？')) return
    try {
      await deleteFeed(id)
      loadFeeds()
    } catch {
      toast.error('删除失败')
    }
  }

  const handleFetch = async (id: number) => {
    setFetchingId(id)
    try {
      const result = await fetchFeedNow(id)
      await loadFeeds()
      toast.success(`${result.feed_title || '订阅源'}：已获取 ${result.new_articles} 篇新文章${result.pending_articles ? '，其余文章将在后台继续获取' : ''}`)
    } catch (err: any) {
      toast.error('抓取失败：' + (err?.response?.data?.error || err?.message || '未知错误'))
    } finally {
      setFetchingId(null)
    }
  }

  const handleCopyURL = async (url: string) => {
    try {
      if (!navigator.clipboard?.writeText) throw new Error('clipboard unavailable')
      await navigator.clipboard.writeText(url)
      toast.success('订阅地址已复制')
    } catch {
      toast.error('复制失败，请手动复制订阅地址')
    }
  }

  const handleCardClick = (feed: Feed) => {
    rememberFeedFilter(feed.id)
    navigate(buildFeedFilterPath(feed.id, '', feed.feed_type))
  }

  const formatDate = (dateStr: string | null) => {
    if (!dateStr) return '从未'
    return new Date(dateStr).toLocaleDateString('zh-CN', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
  }

  if (loading) return <div className="card">Loading...</div>

  return (
    <div>
      <div style={{ marginBottom: 12 }}>
        <Link to="/feeds/health">健康度面板 →</Link>
      </div>
      <div className="mb-2">
        <h2>订阅管理</h2>
      </div>
      {packStatus && <div className="card mb-2" role="status"><p>{packStatus}</p><Link to={packActions?.read ?? '/articles'}>进入阅读台 →</Link>{' · '}{packActions ? <Link to={packActions.retry}>重试这个合集</Link> : <Link to="/packs">浏览精选合集</Link>}</div>}

      {feeds.length === 0 && <p className="text-sm mb-2">从下方添加订阅，或 <a href="#source-directory-title" onClick={event => { event.preventDefault(); showDirectory() }}>浏览精选推荐</a>。所有订阅仅属于你个人。</p>}

      <div className="text-sm text-muted mb-2" aria-label="订阅可见范围" hidden={feeds.length === 0}>
        <p className="text-sm text-muted mt-1">每个人的订阅独立管理，暂停、恢复和删除只影响自己，管理员也一样。</p>
        <p className="text-sm text-muted mt-1">热门推荐对所有人开放，但不会自动加入订阅。点击预览后，需要确认订阅才会加入你的列表。</p>
      </div>

      {addSuccess && (
        <div style={{ background: '#f0fdf4', border: '1px solid #bbf7d0', borderRadius: 6, padding: '10px 14px', marginBottom: 12, color: '#166534', fontSize: 14 }}>
          ✓ {addSuccess}
          {firstSubscription && <p className="mt-1"><Link to="/articles">查看文章列表 →</Link></p>}
        </div>
      )}

      {/* Add feed: 2-step preview flow */}
      <div className="card mb-2">
        <h3 className="mb-2">添加订阅</h3>
        <p className="text-muted text-sm mb-2">支持 RSS/Atom 地址，也可直接输入任意博客或新闻网站 URL，系统自动提取文章列表，预览确认后再订阅</p>

        <form onSubmit={handlePreview} className="flex gap-2 mb-2">
          <input
            type="text"
            id="feed-source-url"
            placeholder="输入 RSS 地址、网站 URL、HN 帖子或 PDF 链接"
            value={newUrl}
            onChange={e => { setNewUrl(e.target.value); setPreview(null); setPreviewError('') }}
            style={{ flex: 1 }}
            disabled={previewing || adding}
          />
          <button type="submit" disabled={previewing || adding || !newUrl.trim()}>
            {hackerNewsItemURL(newUrl)
              ? (adding ? '抓取中...' : '抓取 HN 帖子')
              : isPDFURL(newUrl)
              ? (adding ? '抓取中...' : '抓取 PDF')
              : (previewing ? previewStatus || '获取中...' : '预览')}
          </button>
        </form>

        {hackerNewsItemURL(newUrl) && <p className="text-muted text-sm">提交后保存为单篇网摘，包含帖子正文及热门讨论。</p>}
        {capturedHNArticleID && <Link to={`/articles/${capturedHNArticleID}`}>查看帖子</Link>}

        {/* PDF detection hint — shown instead of preview/error for .pdf URLs */}
        {isPDFURL(newUrl) && !adding && (
          <div
            style={{
              border: '1px solid #fde68a',
              background: '#fffbeb',
              borderRadius: 6,
              padding: '8px 12px',
              fontSize: 14,
              color: '#92400e',
              marginBottom: 8,
            }}
          >
            📄 检测到 PDF 链接 — 提交后将抓取为单篇网摘（无需预览）
          </div>
        )}

        {/* Preview error */}
        {previewError && (
          <div style={{ color: '#dc2626', fontSize: 14, marginBottom: 8 }}>{previewError}</div>
        )}

        {/* Preview result */}
        {preview && (
          <div style={{ border: '1px solid var(--border)', borderRadius: 6, padding: 12 }}>
            <div className="flex-between mb-2">
              <div>
                <div className="text-bold">{preview.feed_title || '未命名订阅源'}</div>
                <div className="text-muted text-sm">
                  {preview.feed_type === 'html' ? '🌐 网页抓取模式' : '📡 RSS/Atom 订阅'}
                  {preview.actual_url !== newUrl.trim() && (
                    <span style={{ marginLeft: 6 }}>· 已自动发现 RSS 地址</span>
                  )}
                  · {(preview.items ?? []).length} 篇文章
                </div>
              </div>
              <div className="flex gap-1">
                <button onClick={handleConfirmAdd} disabled={adding}>
                  {adding ? '添加中...' : '确认订阅'}
                </button>
                <button className="secondary" onClick={handleCancelPreview}>取消</button>
              </div>
            </div>

            {/* Discovery panel: shown when discovered_rss_url differs from pasted URL */}
            {preview.discovered_rss_url && preview.discovered_rss_url !== newUrl.trim() && (
              <div
                className="rounded-md p-3 mb-3 text-sm"
                style={{
                  border: '1px solid var(--accent)',
                  background: 'var(--accent-subtle, rgba(0,128,255,0.05))',
                }}
              >
                <div className="mb-2">
                  发现这个站点的 RSS：
                  <code
                    className="px-1 py-0.5 rounded ml-1 text-xs"
                    style={{ background: 'var(--bg-elevated)' }}
                  >
                    {preview.discovered_rss_url}
                  </code>
                </div>
                <div className="flex gap-2 flex-wrap">
                  <button
                    type="button"
                    className="px-3 py-1 rounded text-xs"
                    style={{ background: 'var(--accent)', color: 'var(--accent-fg, white)' }}
                    onClick={async () => {
                      const discoveredUrl = preview.discovered_rss_url!
                      setNewUrl(discoveredUrl)
                      await doPreview(discoveredUrl)
                    }}
                  >
                    订阅整个 newsletter
                  </button>
                  <button
                    type="button"
                    className="px-3 py-1 rounded text-xs"
                    style={{ background: 'var(--bg-elevated)', color: 'var(--fg)', border: '1px solid var(--border)' }}
                    onClick={async () => {
                      try {
                        const result = await createOneoffLinkSet(newUrl.trim(), false)
                        navigate(`/articles/${result.parent_article_id}`)
                      } catch (err) {
                        console.warn('save one-off failed', err)
                        toast.error('保存失败，请重试')
                      }
                    }}
                  >
                    只抓取这一期 newsletter
                  </button>
                </div>
              </div>
            )}

            <div>
              {(preview.items ?? []).length === 0 ? (
                <div className="text-muted text-sm">
                  未找到文章。可能原因：该页面使用 JavaScript 动态加载内容，或此地址不是文章列表页。
                  <br />建议尝试该网站的 RSS 直接地址（通常在页脚或设置中可找到）。
                </div>
              ) : (
                (preview.items ?? []).map((item, i) => {
                  const published = parsePublicationDate(item.published_at)
                  return (
                    <div key={i} style={{ padding: '5px 0', borderBottom: i < (preview.items ?? []).length - 1 ? '1px solid var(--border)' : 'none' }}>
                      <a href={item.url} target="_blank" rel="noopener noreferrer" className="text-sm" style={{ color: 'var(--link)' }}>
                        {item.title}
                      </a>
                      {published && (
                        <span className="text-muted text-sm" style={{ marginLeft: 8 }}>
                          {published.toLocaleDateString('zh-CN')}
                        </span>
                      )}
                    </div>
                  )
                })
              )}
            </div>
          </div>
        )}

      </div>

      <section ref={directorySection} className="card mb-2" aria-labelledby="source-directory-title">
        <div className="flex-between">
          <h3 id="source-directory-title">推荐源分类目录</h3>
          <button type="button" className="btn-ghost btn-sm" aria-expanded={directoryExpanded} aria-controls="popular-feeds-groups" onClick={() => setDirectoryExpanded(value => !value)}>
            <UiIcon name={directoryExpanded ? 'chevronUp' : 'chevronDown'} size={14} />{directoryExpanded ? '收起' : '展开'}
          </button>
        </div>
        <div id="popular-feeds-groups" hidden={!directoryExpanded}>
          <p className="text-sm text-muted mt-1">按 Folo 的 17 个分类浏览完整平台与订阅项，也可查看精选推荐。</p>
          {catalogLoading && <p role="status">正在加载推荐…</p>}
          {catalogError && <div role="alert">推荐目录加载失败 <button type="button" className="secondary" onClick={() => void loadCatalog()}>重试加载推荐</button></div>}
          {!catalogLoading && !catalogError && catalog.length === 0 && <p className="text-muted">暂无已上架的推荐</p>}
          <SourceDirectory items={catalog} directory={directory} directoryLoading={directoryLoading} directoryError={directoryError} onReloadDirectory={() => void loadDirectory()} onPreview={url => {
            void doPreview(url)
            document.getElementById('feed-source-url')?.scrollIntoView?.({ block: 'center', behavior: 'smooth' })
          }} />
        </div>
      </section>

      {/* Existing feeds list */}
      {feeds.length === 0 ? (
        <div className="card">
          <p className="text-muted">你还没有订阅。可以从推荐源分类目录中选择，也可以在上方输入订阅地址。</p>
          <button type="button" className="secondary mt-1" onClick={showDirectory}>查看推荐目录</button>
        </div>
      ) : (
        feeds.map(feed => (
          <div
            key={feed.id}
            className="card card-clickable"
            onClick={() => handleCardClick(feed)}
          >
            <div className="flex-between">
              <div className="feed-source-summary" style={{ flex: 1, minWidth: 0 }}>
                <Link
                  to={buildFeedFilterPath(feed.id, '', feed.feed_type)}
                  onClick={(e) => {
                    e.stopPropagation()
                    rememberFeedFilter(feed.id)
                  }}
                  style={{ display: 'block', color: 'inherit', textDecoration: 'none' }}
                >
                  <div className="text-bold" style={!feed.is_active ? { color: 'var(--fg-muted)' } : {}}>
                    {feed.title?.trim() || feed.url}
                    {feed.feed_type && feed.feed_type !== 'rss' && (
                      <span className="text-sm" style={{ marginLeft: 6, padding: '1px 6px', background: 'var(--surface-hover)', borderRadius: 4, color: 'var(--fg-muted)' }}>{feedTypeLabel(feed.feed_type)}</span>
                    )}
                    {!feed.is_active && (
                      <span className="text-sm" style={{ marginLeft: 6, padding: '1px 6px', background: 'var(--surface-hover)', borderRadius: 4, color: 'var(--fg-muted)' }}>已暂停</span>
                    )}
                  </div>
                </Link>
                <div className="feed-source-address">
                  <span className="text-muted text-sm">{feed.url}</span>
                  <button
                    type="button"
                    className="secondary feed-source-copy"
                    aria-label={`复制订阅地址：${feed.title?.trim() || feed.url}`}
                    onClick={(e) => { e.stopPropagation(); void handleCopyURL(feed.url) }}
                  >复制地址</button>
                </div>
                <div className="text-muted text-sm mt-1">
                  个人订阅 · 仅自己可见 · {feed.article_count} 篇
                  {feed.unread_count > 0 && <span style={{ color: 'var(--accent)', fontWeight: 500 }}> · {feed.unread_count} 未读</span>}
                  {' '}· 上次成功检查：{formatDate(feed.last_fetched_at)}
                </div>
              </div>
              <div className="flex gap-1">
                {feed.is_active ? (
                  <button
                    className="secondary"
                    disabled={fetchingId === feed.id}
                    onClick={(e) => { e.stopPropagation(); handleFetch(feed.id) }}
                  >
                    {fetchingId === feed.id ? '抓取中...' : '刷新'}
                  </button>
                ) : null}
                <button
                  className="secondary"
                  onClick={(e) => { e.stopPropagation(); handleToggleActive(feed) }}
                  style={!feed.is_active ? { color: '#92400e', background: '#fef9c3' } : {}}
                >
                  {feed.is_active ? '暂停' : '继续'}
                </button>
                <button
                  className="secondary"
                  onClick={(e) => { e.stopPropagation(); handleDelete(feed.id) }}
                >删除</button>
              </div>
            </div>
            {feed.fetch_error && <div className="text-sm" role="status" style={{ color: 'var(--fg-muted)', marginTop: 8, overflowWrap: 'anywhere' }}>
              {feed.fetch_error}
              {feed.next_attempt_at && ` · 下次重试：${formatDate(feed.next_attempt_at)}`}
            </div>}
          </div>
        ))
      )}
      <details id="opml" className="card mb-2" open={location.hash === '#opml'}>
        <summary>导入 / 导出 OPML</summary>
        <OPMLTransfer onImported={loadFeeds} />
      </details>
    </div>
  )
}
