import { markCurrentUserActivated } from '../utils/activationState'
import UiIcon from '../components/UiIcon'
import ClipFeedBanner from '../components/ClipFeedBanner'
import { useReadingWorkspace } from '../workspace/ReadingWorkspaceContext'
import '../components/WorkspaceReader.css'
import { ArticleSearch, ExcludeArticleSearch, SearchText, useArticleSearchQuery } from '../components/ArticleSearch'
import { parsePublicationDate } from '../utils/publicationDate'
import { useState, useEffect, useLayoutEffect, useRef, useCallback, useMemo } from 'react'
import { useParams, useNavigate, useLocation } from 'react-router-dom'
import {
  fetchContent, likeArticle, dislikeArticle, saveArticle, unsaveArticle,
  recordReadDuration, updateProgress, resetProgress,
  getTemplates, generateSummaryStream, exportMarkdown, expandLinkSetChild,
  hideArticle, unhideArticle, batchFetchCandidates, cancelLinkFetch,
  Article, ReadingProgress, SummaryTemplate,
  type ArticleDetailResponse, type ArticleListItem, type ArticleSummaryHistoryItem,
} from '../api/client'
import {
  fetchArticleDetail,
  invalidateArticleDetail,
  peekArticleDetail,
  isArticleAccessDenied,
} from '../api/articleDetailCache'
import { ProgressSaveQueue, progressAccountId } from '../utils/progressSaveQueue'
import { toast } from '../utils/toast'
import { LinkSetChildren } from '../components/LinkSetChildren'
import { BatchFetchConfirmDialog, canDeleteLinkFetch } from '../components/BatchFetchConfirmDialog'
import { ReaderActionContext } from '../reader/ReaderActionContext'
import { createLinkSetActions } from '../reader/linkSetActions'
import type { ReaderActionContextValue } from '../reader/types'
import { normalizeHTTPURL } from '../utils/url'
import {
  buildFetchedURLSet,
} from '../utils/linkSetSelection'
import ReadingMeta from '../components/ReadingMeta'
import MarkdownArticle, { findStandaloneVideoAnchorID } from '../components/MarkdownArticle'
import SummaryMarkdown from '../components/SummaryMarkdown'
import { RegeneratingSummary } from '../components/RegeneratingSummary'
import { SummaryReveal } from '../utils/summaryReveal'
import { readLocalAIConfig } from '../lib/localAI'
import { latestSummaryHistory, summarySelectionOptions, summaryTemplateKey, type PendingSummaryVersion } from '../utils/summaryHistory'
import TweetCard from '../components/TweetCard'
import ReadingLayout from '../components/ReadingLayout'
import ReaderSettingsPanel from '../components/ReaderSettingsPanel'
import BackToTopButton from '../components/BackToTopButton'
import BackFab from '../components/BackFab'
import { ArticleDetailSkeleton } from '../components/ArticleDetailSkeleton'
import ArticleDetailPreview from '../components/ArticleDetailPreview'
import { useArticleCaptureDrafts } from '../hooks/useArticleCaptureDrafts'
import { useRecordReadingHistory } from '../hooks/useRecordReadingHistory'
import { useReaderSettings } from '../hooks/useReaderSettings'
import { useReadingChrome } from '../hooks/useReadingChrome'
import { useDocumentTitle } from '../hooks/useDocumentTitle'
import ArticlePlayerCard from '../components/ArticlePlayerCard'
import { parseStoredEmbedURL } from '../components/parseVideoPlaceholder'
import TagBar from '../components/TagBar'
import ArticleNote from '../components/ArticleNote'
import CollapsibleFab from '../components/CollapsibleFab'
import { CodeWrapContext } from '../components/CodeWrapContext'
import ArticleActionsMenu from '../components/ArticleActionsMenu'
import ArticleProgressBar from '../components/ArticleProgressBar'
import ArticleTOC from '../components/ArticleTOC'
import ShareDialog from '../components/ShareDialog'
import CopyPublicLinkButton from '../components/CopyPublicLinkButton'
import { readNavList, readNavContext, writeNav, fetchMoreIds } from '../utils/articleNav'
import ArticleSourceLink from '../components/ArticleSourceLink'
import ArticleProvenance from '../components/ArticleProvenance'
import { extractSearchFromPath } from '../utils/feedFilterLink'
import {
  computeViewportProgress,
  deriveHistoricalHighWater,
  deriveProgressDisplay,
  evaluateReadingProgress,
} from '../utils/readingProgress'

// isPDFClipArticle returns true for clipped PDF articles, driving the
// two-column reading layout. Anchored on the "## 第 N 页" page-section
// heading that ONLY pdfextract emits — robust signal that doesn't rely
// on the `is_clip` field (which the article-detail endpoint silently
// omits because the SELECT path doesn't pull is_clip from the DB).
function isPDFClipArticle(article: { content?: string }): boolean {
  if (!article.content) return false
  return /^## 第 \d+ 页/m.test(article.content)
}

type SummaryRegeneration = {
  articleId: number
  account: number | null
  abort: AbortController
  brief: SummaryReveal
  detailed: SummaryReveal
  previousSelection: string
  previousHeight: number
}

type ArticleLocationState = {
  from?: string
  articlePreview?: ArticleListItem
}

export default function ArticlePage() {
  const location = useLocation()
  const navigate = useNavigate()
  const { id } = useParams<{ id: string }>()
  const query = new URLSearchParams(location.search).get('q') || ''
  return <ArticleSearch query={query} articleKey={id || ''} onClose={() => {
    const params = new URLSearchParams(location.search)
    params.delete('q')
    navigate({ pathname: location.pathname, search: params.toString() }, { replace: true, state: location.state })
  }}><ArticlePageContent /></ArticleSearch>
}

function ArticlePageContent() {
  const workspace = useReadingWorkspace()
  const searchQuery = useArticleSearchQuery()
  const { id } = useParams<{ id: string }>()
  const navigate = useNavigate()
  const location = useLocation()
  const articleID = Number(id)
  const locationState = location.state as ArticleLocationState | null
  const articlePreview =
    locationState?.articlePreview?.id === articleID
      ? locationState.articlePreview
      : undefined
  const initialDetailRef = useRef<ArticleDetailResponse | undefined>(
    Number.isFinite(articleID) ? peekArticleDetail(articleID) : undefined,
  )
  const initialDetail = initialDetailRef.current
  const reader = useReaderSettings()
  const { toggle: toggleReadingChrome } = useReadingChrome(reader.mode === 'reading')
  const entryPath =
    workspace?.returnPath
    ?? locationState?.from
    ?? workspace?.listPath
    ?? (() => { try { return sessionStorage.getItem('articleEntryPath') } catch { return null } })()
    ?? '/articles'
  const entrySearch = extractSearchFromPath(entryPath)
  const handleBack = useCallback(() => navigate(entryPath), [navigate, entryPath])
  const handleSourceFilter = useCallback((_feedId: number, href: string) => {
    const target = new URL(href, window.location.origin)
    target.searchParams.delete('q')
    navigate(`${target.pathname}${target.search}`)
  }, [navigate])
  const [article, setArticle] = useState<Article | null>(() => initialDetail?.article ?? null)
  useEffect(() => { if (article?.id === articleID) markCurrentUserActivated() }, [article?.id, articleID])
  useRecordReadingHistory('article', article?.id === articleID ? articleID : undefined)
  const [progress, setProgress] = useState<ReadingProgress | null>(() => initialDetail?.progress ?? null)
  const [currentScrollPosition, setCurrentScrollPosition] = useState(
    () => Math.min(1, initialDetail?.progress?.scroll_position ?? 0),
  )
  const [loading, setLoading] = useState(() => !initialDetail)
  const [loadError, setLoadError] = useState('')
  const [refreshError, setRefreshError] = useState('')
  const loadGenerationRef = useRef(0)
  const savedNotesRef = useRef(new Map<number, { note: string }>())
  // A GET already in flight can contain the pre-edit note. Preserve a local
  // save that happened while it was pending, while still refreshing the body.
  const fetchDetailForPage = useCallback(async (articleId: number) => {
    const before = savedNotesRef.current.get(articleId)
    const data = await fetchArticleDetail(articleId)
    const after = savedNotesRef.current.get(articleId)
    return after && after !== before
      ? { ...data, article: { ...data.article, capture_note: after.note } }
      : data
  }, [])
  const articlePageTitle =
    article?.title
    ?? articlePreview?.title
    ?? (Number.isFinite(articleID) ? `文章 ${articleID}` : '文章详情')
  useDocumentTitle(articlePageTitle)

  // Prev/next nav. The list page snapshots visible article IDs into
  // sessionStorage; optionally it also stores a fetch context so we can
  // extend the snapshot on demand when the user hits Next at the end of a
  // paginated list that still has more articles server-side.
  const [navList, setNavList] = useState<number[]>(readNavList)
  const [navContext, setNavContext] = useState(readNavContext)
  useEffect(() => {
    setNavList(readNavList())
    setNavContext(readNavContext())
  }, [location.key])
  const [loadingNext, setLoadingNext] = useState(false)
  // Single in-flight extend fetch — shared by both the silent prefetch effect
  // and a click on Next, so a click during prefetch awaits the same request
  // instead of starting a second.
  const pendingExtendRef = useRef<Promise<number | null> | null>(null)
  const currentIdx = id ? navList.indexOf(Number(id)) : -1
  const prevId = currentIdx > 0 ? navList[currentIdx - 1] : null
  const directNextId = currentIdx >= 0 && currentIdx < navList.length - 1 ? navList[currentIdx + 1] : null
  const atEndOfList = currentIdx >= 0 && currentIdx === navList.length - 1
  // Next is available either directly from the snapshot or via on-demand
  // fetch when we're at the end of the snapshot but more pages exist.
  const hasNext = !!directNextId || (atEndOfList && !!navContext)

  const goToArticle = useCallback((nextArticleId: number) => {
    navigate(`/articles/${nextArticleId}${location.search}`, { replace: true, state: { from: entryPath } })
  }, [navigate, entryPath, location.search])

  // Fetch the next page, extend navList + persist, return the first new id.
  // Returns null when the server has nothing more (also drops the context so
  // future renders compute hasNext=false).
  const extendNavList = useCallback(async (): Promise<number | null> => {
    if (!navContext) return null
    const { ids, stillMore } = await fetchMoreIds(navContext)
    if (ids.length === 0) {
      writeNav(navList, null)
      setNavContext(null)
      return null
    }
    const extended = [...navList, ...ids]
    const nextCtx = stillMore
      ? { ...navContext, nextOffset: navContext.nextOffset + navContext.pageSize }
      : null
    writeNav(extended, nextCtx)
    setNavList(extended)
    setNavContext(nextCtx)
    return ids[0]
  }, [navContext, navList])

  // Background prefetch: when the user lands on the last article of the
  // snapshot and a fetch context exists, silently load the next page so
  // clicking Next is instant. Mirrors the list page's scroll prefetch.
  useEffect(() => {
    if (!atEndOfList || !navContext || pendingExtendRef.current) return
    const p = extendNavList().catch(() => null)
    pendingExtendRef.current = p
    p.finally(() => {
      if (pendingExtendRef.current === p) pendingExtendRef.current = null
    })
  }, [atEndOfList, navContext, extendNavList])

  const goNext = useCallback(async () => {
    if (directNextId) {
      goToArticle(directNextId)
      return
    }
    if (!atEndOfList) return
    setLoadingNext(true)
    try {
      // Reuse the in-flight prefetch if any; otherwise kick a fresh fetch.
      const firstNewId = await (pendingExtendRef.current ?? extendNavList())
      if (firstNewId != null) goToArticle(firstNewId)
    } catch {
      // Network failure: leave state alone so the user can retry.
    } finally {
      setLoadingNext(false)
    }
  }, [directNextId, atEndOfList, extendNavList, goToArticle])

  const goPrev = useCallback(() => {
    if (prevId) goToArticle(prevId)
  }, [prevId, goToArticle])
  const [fetchingContent, setFetchingContent] = useState(false)
  const [manualCaptureNeeded, setManualCaptureNeeded] = useState(false)
  const contentRequestRef = useRef<symbol | null>(null)
  const [liked, setLiked] = useState(() => (initialDetail?.signals?.like ?? 0) > 0)
  const [disliked, setDisliked] = useState(() => (initialDetail?.signals?.dislike ?? 0) > 0)
  const [saved, setSaved] = useState(() => (initialDetail?.signals?.save ?? 0) > 0)
  const contentRef = useRef<HTMLDivElement>(null)
  const summaryRef = useRef<HTMLDivElement>(null)
  const readStartTime = useRef<number>(Date.now())
  // Tracks which article id has already had its scroll position restored, so
  // later progress updates don't yank the user back to the saved position.
  const scrollRestoredForRef = useRef<number | null>(null)
  // High-water mark so scrolling up (e.g. to nav buttons) can't regress saved progress.
  const maxScrollRef = useRef<number>(
    Math.min(1, initialDetail?.progress?.scroll_position ?? 0),
  )
  // Progress (0..1) at which the AI summary card has just exited the viewport.
  // null while we can't measure (no summary content, layout not ready).
  const [aiMarkerPos, setAiMarkerPos] = useState<number | null>(null)

  // Template selector state
  const [templates, setTemplates] = useState<SummaryTemplate[]>([])

  // Streaming summary state
  const [streamingBrief, setStreamingBrief] = useState('')
  const [streamingDetailed, setStreamingDetailed] = useState('')
  const [streamPhase, setStreamPhase] = useState<'idle' | 'brief' | 'detailed'>('idle')
  const streamAbortRef = useRef<AbortController | null>(null)
  const regenerationRef = useRef<SummaryRegeneration | null>(null)
  const [regeneration, setRegeneration] = useState<SummaryRegeneration | null>(null)
  const liveRegeneration = regeneration?.articleId === articleID ? regeneration : null
  const [usesLocalAI, setUsesLocalAI] = useState(() => !!readLocalAIConfig())
  const [regenerationSaved, setRegenerationSaved] = useState(false)
  const summaryGenerationRef = useRef(0)
  const currentArticleIDRef = useRef(articleID)
  currentArticleIDRef.current = articleID
  const [summaryJob, setSummaryJob] = useState<ArticleDetailResponse['summary_job']>(initialDetail?.summary_job)
  const [historyAvailable, setHistoryAvailable] = useState(initialDetail?.summary_history !== undefined)
  const [summaryHistory, setSummaryHistory] = useState<ArticleSummaryHistoryItem[]>(initialDetail?.summary_history ?? [])
  const [summarySelection, setSummarySelection] = useState<{ articleId: number; value: string } | null>(null)
  const [pendingSummary, setPendingSummary] = useState<PendingSummaryVersion | null>(null)
  const currentHistory = summaryHistory.filter(item => item.article_id === articleID)
  const pendingVersion = pendingSummary?.articleId === articleID ? pendingSummary : null
  const latestHistory = latestSummaryHistory(currentHistory)
  const selectionValue = summarySelection?.articleId === articleID
    ? summarySelection.value : latestHistory ? `history:${latestHistory.id}` : 'default'
  const selectedHistory = currentHistory.find(item => `history:${item.id}` === selectionValue)
  const viewingPending = selectionValue === 'pending' && !!pendingVersion
  const selectingTemplate = selectionValue === 'default' || selectionValue.startsWith('template:')
  const selectedTemplateId = selectionValue.startsWith('template:') ? Number(selectionValue.slice(9)) : undefined
  const selectionOptions = summarySelectionOptions(currentHistory, templates, pendingVersion)
  const priorSavedSummary = liveRegeneration && viewingPending
    ? currentHistory.find(item => `history:${item.id}` === liveRegeneration.previousSelection)
    : undefined
  // The new animated preview is not a share/exportable version.
  const displayedSummary = selectedHistory ?? priorSavedSummary ?? (viewingPending && !liveRegeneration
    ? { summary_brief: streamingBrief, summary_detailed: streamingDetailed }
    : !historyAvailable ? article : undefined)
  const selectedSummaryId = (selectedHistory ?? priorSavedSummary)?.id
  const hasSavedSummary = currentHistory.length > 0 || (!historyAvailable && !!(article?.summary_brief || article?.summary_detailed))
  const generatingSummary = !!pendingVersion || streamPhase !== 'idle' || summaryJob?.state === 'running'
  const [summaryError, setSummaryError] = useState('')
  const [summaryDisclosure, setSummaryDisclosure] = useState<{ articleId: number; open: boolean } | null>(null)
  const summaryMustOpen = !!searchQuery || (article?.id === articleID && (streamPhase !== 'idle' || summaryJob?.state === 'running' || !!summaryError || summaryJob?.state === 'failed'))
  const summaryOpen = summaryMustOpen || (summaryDisclosure?.articleId === articleID ? summaryDisclosure.open : reader.summaryOpenByDefault)
  const toggleSummary = () => setSummaryDisclosure({ articleId: articleID, open: !summaryOpen })
  useEffect(() => {
    if (summaryMustOpen) setSummaryDisclosure({ articleId: articleID, open: true })
  }, [articleID, summaryMustOpen])
  const [detailedDisclosure, setDetailedDisclosure] = useState<number | null>(null)
  const detailedOpen = !!searchQuery || detailedDisclosure === articleID
  useEffect(() => { setDetailedDisclosure(null) }, [articleID])

  const [shareDialogOpen, setShareDialogOpen] = useState(false)

  // Bookmarklet state
  const [fromBookmarklet, setFromBookmarklet] = useState(() => Boolean(initialDetail?.from_bookmarklet))

  // Soft-delete state: true when the article is hidden for this user. Surface
  // is a banner that offers 恢复 — the article itself still renders normally.
  const [hidden, setHidden] = useState(() => Boolean(initialDetail?.hidden))

  // LinkSet children
  const [linkSetChildren, setLinkSetChildren] = useState<Article[] | null>(
    () => initialDetail?.children ?? null,
  )
  const [fetchedLinkURLs, setFetchedLinkURLs] = useState<string[]>(
    () => initialDetail?.fetched_link_urls
      ?? initialDetail?.children?.map((child) => child.url)
      ?? [],
  )

  const [fetchListOpen, setFetchListOpen] = useState(false)
  const linkFetchScope = useMemo(() => ({
    revision: 0,
    active: false,
    submitting: new Map<string, { url: string; title: string }>(),
    busyTasks: new Set<number>(),
  }), [articleID])
  const [submittingLinks, setSubmittingLinks] = useState<Array<{ url: string; title: string }>>([])
  const [busyTaskIDs, setBusyTaskIDs] = useState<ReadonlySet<number>>(new Set())
  const [fetchRefreshPending, setFetchRefreshPending] = useState(false)
  const closeFetchList = useCallback(() => setFetchListOpen(false), [])
  const openFetchList = useCallback(() => setFetchListOpen(true), [])

  const articleURL = article?.url
  const primaryVideo = useMemo(
    () => {
      if (!article?.media_url || !article.media_type) return undefined
      const video = parseStoredEmbedURL(article.media_url, article.media_type)
      return video ? { platform: video.platform, id: video.id } : undefined
    },
    [article?.media_type, article?.media_url],
  )
  const primaryVideoAnchorID = useMemo(
    () => article?.content && primaryVideo
      ? findStandaloneVideoAnchorID(article.content, primaryVideo)
      : undefined,
    [article?.content, primaryVideo],
  )
  const normalize = useCallback(
    (href: string) => normalizeHTTPURL(href, articleURL),
    [articleURL],
  )

  const detailFetchedURLSet = useMemo(
    () => buildFetchedURLSet(article?.id === Number(id) ? fetchedLinkURLs : [], articleURL),
    [article?.id, articleURL, fetchedLinkURLs, id],
  )
  const {
    draftLinks, fetchedURLSet, removeDrafts, enrichDrafts, markFetched,
    forgetFetched, reconcileFetched, error: draftError,
  } = useArticleCaptureDrafts(Number(id), detailFetchedURLSet)
  const draftURLSet = useMemo(
    () => new Set(draftLinks.map((draft) => draft.url)),
    [draftLinks],
  )

  useLayoutEffect(() => {
    linkFetchScope.active = true
    closeFetchList()
    setSubmittingLinks([])
    setBusyTaskIDs(new Set())
    setFetchRefreshPending(false)
    setFetchedLinkURLs([])
    return () => { linkFetchScope.active = false }
  }, [linkFetchScope, closeFetchList])

  useEffect(() => {
    if (draftError) toast.error(draftError)
  }, [draftError])

  const syncLinkFetches = useCallback((data: ArticleDetailResponse, reconcile = false) => {
    const urls = data.fetched_link_urls ?? data.children?.map(child => child.url) ?? []
    setLinkSetChildren(data.children ?? null)
    setFetchedLinkURLs(urls)
    if (reconcile) reconcileFetched(buildFetchedURLSet(urls, data.article.url))
  }, [reconcileFetched])

  const refreshLinkFetches = useCallback(async () => {
    const revision = linkFetchScope.revision
    const generation = loadGenerationRef.current
    const data = await fetchDetailForPage(articleID)
    if (!linkFetchScope.active || loadGenerationRef.current !== generation ||
      linkFetchScope.revision !== revision) return
    syncLinkFetches(data, true)
    setFetchRefreshPending(false)
  }, [articleID, fetchDetailForPage, linkFetchScope, syncLinkFetches])

  const handleDraftsFetched = useCallback((submittedURLs: string[], insertedCount: number) => {
    invalidateArticleDetail(articleID)
    if (!markFetched(submittedURLs) || !linkFetchScope.active) return
    linkFetchScope.revision++
    setFetchRefreshPending(true)
    toast.success(insertedCount > 0 ? `已提交 ${insertedCount} 个抓取任务` : '链接已在抓取列表中')
    void refreshLinkFetches().catch(() => {})
  }, [articleID, linkFetchScope, markFetched, refreshLinkFetches])

  const startLinkFetch = useCallback(async (links: Array<{ url: string; title: string }>) => {
    const candidates = links.filter(link => !linkFetchScope.submitting.has(link.url) && !fetchedURLSet.has(link.url))
    if (candidates.length === 0) return
    for (const link of candidates) linkFetchScope.submitting.set(link.url, link)
    setSubmittingLinks([...linkFetchScope.submitting.values()])
    try {
      for (let offset = 0; offset < candidates.length; offset += 100) {
        const batch = candidates.slice(offset, offset + 100)
        const result = await batchFetchCandidates(articleID, batch)
        handleDraftsFetched(batch.map(link => link.url), result.inserted)
      }
    } catch (error) {
      if (linkFetchScope.active) {
        const message = (error as { response?: { data?: { error?: string } } })?.response?.data?.error
        toast.error(message || '提交抓取失败，请重试')
      }
    } finally {
      for (const link of candidates) linkFetchScope.submitting.delete(link.url)
      if (linkFetchScope.active) setSubmittingLinks([...linkFetchScope.submitting.values()])
    }
  }, [articleID, fetchedURLSet, handleDraftsFetched, linkFetchScope])

  const updateLinkFetch = useCallback(async (task: Article, action: 'delete' | 'retry') => {
    if (linkFetchScope.busyTasks.has(task.id)) return
    linkFetchScope.busyTasks.add(task.id)
    setBusyTaskIDs(new Set(linkFetchScope.busyTasks))
    const remove = () => {
      const url = normalizeHTTPURL(task.url, articleURL)
      if (url) forgetFetched(url)
      setLinkSetChildren(current => current?.filter(child => child.id !== task.id) ?? null)
      setFetchedLinkURLs(current => current.filter(value => normalizeHTTPURL(value, articleURL) !== url))
    }
    try {
      if (action === 'delete') await cancelLinkFetch(articleID, task.id)
      else await expandLinkSetChild(task.id)
      invalidateArticleDetail(articleID)
      invalidateArticleDetail(task.id)
      if (!linkFetchScope.active) return
      if (action === 'delete') {
        remove()
        toast.success('抓取任务已删除')
      } else {
        setLinkSetChildren(current => current?.map(child => child.id === task.id
          ? { ...child, processing_state: 'processing' } : child) ?? null)
      }
    } catch (error) {
      if (!linkFetchScope.active) return
      const status = (error as { response?: { status?: number } })?.response?.status
      if (action === 'delete' && status === 404) {
        invalidateArticleDetail(task.id)
        remove()
      } else {
        toast.error(status === 409 ? '任务状态已变化，请查看列表' : action === 'delete' ? '删除抓取任务失败，请重试' : '重试抓取失败')
      }
    } finally {
      linkFetchScope.busyTasks.delete(task.id)
      if (linkFetchScope.active) {
        setBusyTaskIDs(new Set(linkFetchScope.busyTasks))
        linkFetchScope.revision++
        invalidateArticleDetail(articleID)
        setFetchRefreshPending(true)
        void refreshLinkFetches().catch(() => {})
      }
    }
  }, [articleID, articleURL, forgetFetched, linkFetchScope, refreshLinkFetches])

  const hasPendingLinkFetch = linkSetChildren?.some(task =>
    task.processing_state === 'processing' || task.processing_state === 'queued',
  ) ?? false
  useEffect(() => {
    if (!fetchRefreshPending && !hasPendingLinkFetch && !fetchListOpen) return
    const refresh = () => {
      if (!document.hidden) void refreshLinkFetches().catch(() => {})
    }
    const timer = window.setInterval(refresh, 4000)
    window.addEventListener('focus', refresh)
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', refresh)
    }
  }, [fetchRefreshPending, fetchListOpen, hasPendingLinkFetch, refreshLinkFetches])

  const activeLinkURLs = useMemo(() => buildFetchedURLSet([
    ...(linkSetChildren ?? []).filter(canDeleteLinkFetch).map(task => task.url),
    ...submittingLinks.map(link => link.url),
  ], articleURL), [articleURL, linkSetChildren, submittingLinks])

  const openReaderLink = useCallback((url: string) => {
    window.open(url, '_blank', 'noopener,noreferrer')
  }, [])

  const copyReaderLink = useCallback(async (url: string) => {
    try {
      if (!navigator.clipboard?.writeText) throw new Error('clipboard unavailable')
      await navigator.clipboard.writeText(url)
      toast.success('链接已复制')
    } catch {
      toast.error('复制失败，请手动复制链接')
    }
  }, [])

  const discoverReaderLink = useCallback((link: { url: string; title: string }) => {
    enrichDrafts([link])
  }, [enrichDrafts])

  const readerActionContext = useMemo<ReaderActionContextValue>(() => ({
    normalizeLink: normalize,
    getLinkState: (url) => fetchedURLSet.has(url) ? 'fetched' : draftURLSet.has(url) ? 'draft' : null,
    getActions: (target) => createLinkSetActions({
      target,
      draftURLs: draftURLSet,
      fetchedURLs: fetchedURLSet,
      activeURLs: activeLinkURLs,
      onAdd: startLinkFetch,
      onViewTasks: openFetchList,
      onRemove: removeDrafts,
      onOpen: openReaderLink,
      onCopy: copyReaderLink,
    }),
    onLinkDiscovered: discoverReaderLink,
  }), [
    activeLinkURLs,
    startLinkFetch,
    openFetchList,
    copyReaderLink,
    discoverReaderLink,
    draftURLSet,
    fetchedURLSet,
    normalize,
    openReaderLink,
    removeDrafts,
  ])

  const applyDetailResponse = useCallback((data: ArticleDetailResponse, applyLinks = true) => {
    setArticle(data.article)
    setSummaryHistory(data.summary_history ?? [])
    setHistoryAvailable(data.summary_history !== undefined)
    setSummaryJob(data.summary_job)
    setProgress(data.progress ?? null)
    // Clamp historical rows written before progress was bounded to 0..1.
    const savedScrollPosition = Math.min(1, data.progress?.scroll_position ?? 0)
    maxScrollRef.current = savedScrollPosition
    setCurrentScrollPosition(savedScrollPosition)
    setFromBookmarklet(Boolean(data.from_bookmarklet))
    setHidden(Boolean(data.hidden))
    if (applyLinks) syncLinkFetches(data)
    setLiked((data.signals?.like ?? 0) > 0)
    setDisliked((data.signals?.dislike ?? 0) > 0)
    setSaved((data.signals?.save ?? 0) > 0)
  }, [syncLinkFetches])

  const loadArticle = async () => {
    if (!Number.isFinite(articleID)) return

    const generation = ++loadGenerationRef.current
    const linkRevision = linkFetchScope.revision
    const isCurrent = () =>
      loadGenerationRef.current === generation && Number(id) === articleID
    const cached = peekArticleDetail(articleID)
    const hasVisibleDetail = cached?.article.id === articleID || article?.id === articleID

    setLoadError('')
    setRefreshError('')
    readStartTime.current = Date.now()

    if (cached) {
      applyDetailResponse(cached)
      setLoading(false)
    } else {
      setArticle(null)
      setProgress(null)
      setLoading(true)
    }

    try {
      const data = await fetchDetailForPage(articleID)
      if (!isCurrent()) return
      applyDetailResponse(data, linkFetchScope.revision === linkRevision)
    } catch (err: any) {
      if (!isCurrent()) return
      if (isArticleAccessDenied(err)) {
        invalidateArticleDetail(articleID)
        setArticle(null)
        setProgress(null)
        setLoadError('文章不存在或无权访问')
        return
      }
      if (hasVisibleDetail) {
        setRefreshError('更新失败，正在显示缓存内容')
        return
      }
      if (err?.response?.status === 404) {
        setLoadError('文章不存在或无权访问')
      } else {
        setLoadError('加载失败，请稍后重试')
      }
    } finally {
      if (isCurrent()) setLoading(false)
    }
  }

  // Reset before paint, including cached content and next/previous navigation.
  // Otherwise the list's window offset can become a new article's progress.
  useLayoutEffect(() => {
    setSummaryDisclosure(null)
    setSummarySelection(null)
    setPendingSummary(null)
    window.scrollTo({ top: 0, left: 0, behavior: 'instant' })
  }, [id])

  useEffect(() => {
    scrollRestoredForRef.current = null
    setCurrentScrollPosition(0)
    setFetchingContent(false)
    setManualCaptureNeeded(false)
    setStreamPhase('idle')
    setStreamingBrief('')
    setStreamingDetailed('')
    setRegeneration(null)
    setRegenerationSaved(false)
    setSummaryJob(undefined)
    setSummaryHistory([])
    setSummaryError('')
    void loadArticle()

    return () => {
      loadGenerationRef.current += 1
      contentRequestRef.current = null
      // Record read duration on unmount
      const duration = (Date.now() - readStartTime.current) / 1000
      if (id && duration > 5) {
        recordReadDuration(Number(id), duration)
      }
      summaryGenerationRef.current += 1
      streamAbortRef.current?.abort()
      streamAbortRef.current = null
      const pending = regenerationRef.current
      regenerationRef.current = null
      pending?.brief.discard()
      pending?.detailed.discard()
      if (pending && progressAccountId() === pending.account) invalidateArticleDetail(pending.articleId)
    }
  }, [id])

  // Restore scroll to the saved reading position. The previous version set
  // scrollRestoredForRef before actually scrolling, which silently no-op'd
  // when contentRef.current wasn't mounted yet (or scrollHeight was 0
  // because markdown was still being parsed). After that the effect would
  // refuse to retry because the ref said "already restored." This rewrite
  // only marks restoration complete after a SUCCESSFUL scroll, and re-runs
  // when the rendered content actually changes height. Also handles
  // late-loading images: re-measures every 200ms for up to 6s, taking the
  // first stable measurement that places the saved fraction within the
  // scrollable range.
  useEffect(() => {
    if (!article || article.id !== Number(id)) return
    if (searchQuery) { scrollRestoredForRef.current = article.id; return }
    if (scrollRestoredForRef.current === article.id) return
    const saved = progress?.scroll_position ?? 0
    // Skip only when: no saved position, OR user already explicitly
    // marked the article completed. The previous heuristic skipped when
    // saved > 0.9 too, but with the new bottom-scroll auto-complete
    // (handleScroll sets is_completed when scroll > 0.95) a saved
    // position close to 1 with is_completed=false means the user got
    // most of the way through but didn't finish — that's exactly the
    // case where they DO want to be restored.
    if (saved <= 0 || progress?.is_completed) {
      scrollRestoredForRef.current = article.id
      return
    }

    let cancelled = false
    let lastHeight = 0
    let stableCount = 0
    let attempts = 0
    const maxAttempts = 30 // 30 * 200ms = 6s

    const attempt = () => {
      if (cancelled) return
      // If the user has already started reading, stop trying to yank them
      // back to the saved position.
      if (window.scrollY > 50) {
        scrollRestoredForRef.current = article.id
        return
      }
      const root = contentRef.current
      const height = root?.scrollHeight ?? 0
      const max = height - window.innerHeight
      if (max <= 0) {
        attempts += 1
        if (attempts < maxAttempts) setTimeout(attempt, 200)
        return
      }
      // Wait for two consecutive equal-height samples (≈400ms of
      // layout stability) so we don't scroll mid-image-load. After
      // maxAttempts give up waiting and just scroll wherever we are.
      if (height === lastHeight) {
        stableCount += 1
      } else {
        lastHeight = height
        stableCount = 0
      }
      attempts += 1
      const stable = stableCount >= 1
      const lastChance = attempts >= maxAttempts
      if (!stable && !lastChance) {
        setTimeout(attempt, 200)
        return
      }
      window.scrollTo(0, max * saved)
      setCurrentScrollPosition(saved)
      scrollRestoredForRef.current = article.id
      toast.info(`已恢复上次阅读位置（${Math.round(saved * 100)}%）`)
    }

    requestAnimationFrame(attempt)

    return () => {
      cancelled = true
    }
    // Re-run on content change (markdown body length is the cheapest stable
    // proxy that catches both initial load and worker-triggered updates).
  }, [id, article?.id, progress?.scroll_position, article?.content?.length, searchQuery])

  // Auto-expand stub link_set children and poll until ready/failed
  useEffect(() => {
    if (!article) return
    const state = article.processing_state
    if (state !== 'stub' && state !== 'processing' && state !== 'queued') return

    let cancelled = false
    let intervalId: ReturnType<typeof setInterval> | null = null

    const startPolling = () => {
      intervalId = setInterval(async () => {
        if (cancelled) return
        try {
          const linkRevision = linkFetchScope.revision
          const data = await fetchDetailForPage(article.id)
          if (cancelled) return
          setSummaryHistory(data.summary_history ?? [])
          setHistoryAvailable(data.summary_history !== undefined)
          setSummaryJob(data.summary_job)
          if (data.article.processing_state === 'ready' || data.article.processing_state === 'failed') {
            setArticle(data.article)
            if (linkFetchScope.revision === linkRevision) syncLinkFetches(data)
            if (intervalId) clearInterval(intervalId)
          } else {
            setArticle(data.article)
          }
        } catch (e) {
          console.warn('article poll failed', e)
        }
      }, 4000)
    }

    if (state === 'stub') {
      invalidateArticleDetail(article.id)
      expandLinkSetChild(article.id)
        .then(() => { if (!cancelled) startPolling() })
        .catch((err) => console.warn('expand failed', err))
    } else {
      // state === 'processing' — already queued, just poll
      startPolling()
    }

    // Durable captures may wait for an owner budget to reset; keep polling
    // their detail page until completion instead of silently stopping at 5m.
    const safetyTimer = state === 'queued' ? null : setTimeout(() => {
      cancelled = true
      if (intervalId) clearInterval(intervalId)
    }, 5 * 60 * 1000)

    return () => {
      cancelled = true
      if (intervalId) clearInterval(intervalId)
      if (safetyTimer) clearTimeout(safetyTimer)
    }
  }, [article?.id, article?.processing_state])

  // Keyboard shortcuts
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return
      // Skip if focused in an input/textarea
      if (['INPUT', 'TEXTAREA', 'SELECT'].includes((e.target as HTMLElement)?.tagName)) return
      if (e.key === 'n' || e.key === 'j') {
        if (hasNext) goNext()
      } else if (e.key === 'p' || e.key === 'k') {
        goPrev()
      } else if (e.key === 'Escape' || e.key === 'Backspace') {
        handleBack()
      } else if (e.key === 'm') {
        if (article) {
          if (progress?.is_completed) handleMarkUnread()
          else handleMarkRead()
        }
      } else if (e.key === 'r') {
        reader.toggleMode()
      }
    }
    window.addEventListener('keydown', handler)
    return () => window.removeEventListener('keydown', handler)
  }, [hasNext, goNext, goPrev, article, progress, reader, handleBack])

  // Load templates on mount
  useEffect(() => {
    getTemplates().then(ts => setTemplates(ts || [])).catch(() => {})
  }, [])

  // Accumulates active (visible) seconds on this page for the stay-time gate.
  const activeReadSecondsRef = useRef(0)

  const progressQueueRef = useRef<ProgressSaveQueue<ReadingProgress> | null>(null)
  if (!progressQueueRef.current) {
    const owner = progressAccountId()
    progressQueueRef.current = new ProgressSaveQueue(
      async entry => {
        const result = await updateProgress(entry.articleId, entry.scrollPosition, entry.isCompleted)
        if (result.is_completed && owner !== null && progressAccountId() === owner) {
          window.dispatchEvent(new CustomEvent('article-read-changed', { detail: { id: entry.articleId, isRead: true } }))
          if (entry.isCompleted) window.dispatchEvent(new Event('refresh-unread'))
        }
        return result
      },
      () => owner !== null && progressAccountId() === owner,
      (savedArticleID, newProgress) => {
        invalidateArticleDetail(savedArticleID)
        if (currentArticleIDRef.current !== savedArticleID) return
        const highWaterPosition = deriveHistoricalHighWater(newProgress.scroll_position, maxScrollRef.current)
        maxScrollRef.current = highWaterPosition
        setProgress(previous => ({ ...newProgress, scroll_position: highWaterPosition,
          is_completed: Boolean(previous?.is_completed || newProgress.is_completed) }))
      },
      { ownerId: owner },
    )
  }
  const flushProgress = useCallback(() => progressQueueRef.current!.flush(), [])
  const scheduleProgressFlush = useCallback(() => progressQueueRef.current!.schedule(), [])

  useEffect(() => {
    progressQueueRef.current!.activate()
    const onVisibility = () => { void flushProgress() }
    const onHide = () => { void flushProgress() }
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('pagehide', onHide)
    window.addEventListener('online', onHide)
    window.addEventListener('pageshow', onHide)
    return () => {
      document.removeEventListener('visibilitychange', onVisibility)
      window.removeEventListener('pagehide', onHide)
      window.removeEventListener('online', onHide)
      window.removeEventListener('pageshow', onHide)
      progressQueueRef.current!.detach()
    }
  }, [flushProgress])
  useEffect(() => {
    activeReadSecondsRef.current = 0
    return () => { void flushProgress() }
  }, [id, flushProgress])

  // Counts active seconds and acts as the completion backstop. handleScroll
  // only re-evaluates is_completed on scroll events, so if the user reaches
  // the bottom before the time gate elapses, no later scroll event fires and
  // the article would stay forever-unread. This tick fills that hole.
  useEffect(() => {
    const tick = setInterval(() => {
      if (document.visibilityState !== 'visible') return
      activeReadSecondsRef.current += 1

      if (!article || progress?.is_completed) return
      if (maxScrollRef.current <= 0.9) return
      const readMin = article.reading_minutes || 1
      const minSeconds = Math.min(15, Math.floor(readMin * 30))
      if (activeReadSecondsRef.current < minSeconds) return

      const scrollPosition = Math.max(maxScrollRef.current, 0.9)
      setProgress(prev => prev
        ? { ...prev, scroll_position: scrollPosition, is_completed: true }
        : { id: 0, article_id: article.id, scroll_position: scrollPosition, last_read_at: new Date().toISOString(), is_completed: true })
      progressQueueRef.current!.enqueue({ articleId: article.id, scrollPosition, isCompleted: true })
      try {
        const read = JSON.parse(sessionStorage.getItem('readArticles') || '[]')
        if (!read.includes(article.id)) {
          read.push(article.id)
          sessionStorage.setItem('readArticles', JSON.stringify(read))
        }
      } catch {}
      flushProgress()
    }, 1000)
    return () => clearInterval(tick)
  }, [article, progress?.is_completed, flushProgress])

  const handleScroll = useCallback(() => {
    if (!article || !contentRef.current) return

    const scrollTop = window.scrollY
    const scrollPosition = computeViewportProgress(
      scrollTop,
      contentRef.current.scrollHeight,
      window.innerHeight,
    )
    const nextReadingProgress = evaluateReadingProgress({
      currentPosition: scrollPosition,
      savedHighWater: maxScrollRef.current,
      activeReadSeconds: activeReadSecondsRef.current,
      readingMinutes: article.reading_minutes,
    })
    setCurrentScrollPosition(nextReadingProgress.currentPosition)

    // Monotonic persistence: scrolling up moves only the current-position
    // layer; the saved high-water mark and backend row stay unchanged.
    if (!nextReadingProgress.shouldPersist) return
    maxScrollRef.current = nextReadingProgress.highWaterPosition

    // Two completion paths:
    //   1. Slow read: > 0.9 scroll AND past the time gate (default anti-spam)
    //   2. Bottom-scroll: > 0.95 explicitly mark complete (user clearly
    //      reached the end intentionally; don't punish fast readers /
    //      re-visits of familiar content)
    const isCompleted = nextReadingProgress.isCompleted
    const wasCompleted = progress?.is_completed

    setProgress(prev => prev
      ? { ...prev, scroll_position: nextReadingProgress.highWaterPosition, is_completed: isCompleted }
      : { id: 0, article_id: article.id, scroll_position: nextReadingProgress.highWaterPosition, last_read_at: new Date().toISOString(), is_completed: isCompleted })

    progressQueueRef.current!.enqueue({ articleId: article.id, scrollPosition: nextReadingProgress.highWaterPosition, isCompleted })

    if (isCompleted && !wasCompleted) {
      try {
        const read = JSON.parse(sessionStorage.getItem('readArticles') || '[]')
        if (!read.includes(article.id)) {
          read.push(article.id)
          sessionStorage.setItem('readArticles', JSON.stringify(read))
        }
      } catch {}
      flushProgress()
      return
    }

    scheduleProgressFlush()
  }, [article, progress, flushProgress, scheduleProgressFlush])

  useEffect(() => {
    window.addEventListener('scroll', handleScroll)
    return () => window.removeEventListener('scroll', handleScroll)
  }, [handleScroll])

  // Re-measure only the current viewport position when layout height changes.
  // The historical high-water mark must remain stable; it advances only when
  // the user actually scrolls beyond it.
  useEffect(() => {
    const el = contentRef.current
    if (!el) return
    let lastHeight = el.scrollHeight
    const ro = new ResizeObserver(() => {
      const newHeight = el.scrollHeight
      if (newHeight <= 0 || newHeight === lastHeight) return
      const vh = window.innerHeight
      setCurrentScrollPosition(computeViewportProgress(window.scrollY, newHeight, vh))
      lastHeight = newHeight
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [article?.id])

  // Measure where the AI summary card ends, expressed as a 0..1 fraction of
  // total scrollable height. This only drives the bulb marker; it does not
  // participate in reading-progress persistence or current-progress display.
  useEffect(() => {
    const hasSummary = !!(displayedSummary?.summary_brief || displayedSummary?.summary_detailed)
    if (!hasSummary || streamPhase !== 'idle') {
      setAiMarkerPos(null)
      return
    }
    const recompute = () => {
      const summary = summaryRef.current
      const content = contentRef.current
      if (!summary || !content) { setAiMarkerPos(null); return }
      const maxScroll = content.scrollHeight - window.innerHeight
      if (maxScroll <= 0) { setAiMarkerPos(null); return }
      const summaryBottom = summary.offsetTop + summary.offsetHeight
      const scrollAtPast = Math.max(0, summaryBottom - window.innerHeight)
      const pos = scrollAtPast / maxScroll
      setAiMarkerPos(pos > 0.01 && pos < 0.99 ? pos : null)
    }
    recompute()
    const t1 = setTimeout(recompute, 300)
    const t2 = setTimeout(recompute, 1200)
    window.addEventListener('resize', recompute)
    return () => {
      clearTimeout(t1)
      clearTimeout(t2)
      window.removeEventListener('resize', recompute)
    }
  }, [article?.id, displayedSummary?.summary_brief, displayedSummary?.summary_detailed, article?.content, streamPhase, summaryOpen, detailedOpen])

  useEffect(() => {
    const onVisibility = () => { if (document.hidden) flushProgress() }
    const onBeforeUnload = () => { flushProgress() }
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => {
      document.removeEventListener('visibilitychange', onVisibility)
      window.removeEventListener('beforeunload', onBeforeUnload)
      flushProgress()
    }
  }, [flushProgress])

  const finishRegeneration = useCallback((run: SummaryRegeneration) => {
    if (regenerationRef.current !== run) return false
    regenerationRef.current = null
    streamAbortRef.current = null
    setRegeneration(null)
    setRegenerationSaved(false)
    setPendingSummary(null)
    setStreamPhase('idle')
    return true
  }, [])

  const restoreRegeneration = useCallback((run: SummaryRegeneration, message = '') => {
    if (!finishRegeneration(run)) return
    run.abort.abort()
    run.brief.discard()
    run.detailed.discard()
    if (currentArticleIDRef.current !== run.articleId) return
    setSummarySelection(selection => selection?.value !== 'pending' ? selection : { articleId: run.articleId, value: run.previousSelection })
    setSummaryError(message)
  }, [finishRegeneration])

  useEffect(() => {
    const onAccountChange = (event: Event) => {
      if (event instanceof StorageEvent && event.key && event.key !== 'user' && event.key !== 'token') return
      setUsesLocalAI(!!readLocalAIConfig())
      const current = regenerationRef.current
      if (current && progressAccountId() !== current.account) restoreRegeneration(current)
    }
    window.addEventListener('storage', onAccountChange)
    window.addEventListener('local-ai-config-changed', onAccountChange)
    return () => {
      window.removeEventListener('storage', onAccountChange)
      window.removeEventListener('local-ai-config-changed', onAccountChange)
    }
  }, [restoreRegeneration])

  const handleRegenerateWithTemplate = async () => {
    if (!article || article.id !== articleID || generatingSummary || streamAbortRef.current) return
    const smooth = hasSavedSummary && !readLocalAIConfig()
    if (!selectingTemplate && (!smooth || !selectedHistory)) return
    if (smooth) {
      const templateId = selectingTemplate ? selectedTemplateId : selectedHistory?.template_id ?? undefined
      const templateKey = summaryTemplateKey(templateId)
      const baseVersion = Math.max(0, ...currentHistory.filter(item => item.template_key === templateKey).map(item => item.version))
      const previous = selectedHistory ?? latestSummaryHistory(currentHistory.filter(item => item.template_key === templateKey)) ?? latestHistory
      const run: SummaryRegeneration = {
        articleId: articleID, account: progressAccountId(), abort: new AbortController(),
        brief: new SummaryReveal(), detailed: new SummaryReveal(),
        previousSelection: previous ? `history:${previous.id}` : selectionValue,
        previousHeight: summaryRef.current?.getBoundingClientRect().height ?? 0,
      }
      const generation = ++summaryGenerationRef.current
      regenerationRef.current = run
      streamAbortRef.current = run.abort
      setRegeneration(run)
      setRegenerationSaved(false)
      setSummaryError('')
      setSummaryDisclosure({ articleId: articleID, open: true })
      setStreamPhase('brief')
      setPendingSummary({ articleId: articleID, templateKey, templateName: templates.find(template => template.id === templateId)?.name ?? (templateId ? selectedHistory?.template_name : undefined) ?? '默认模板', version: baseVersion + 1 })
      setSummarySelection({ articleId: articleID, value: 'pending' })
      const isCurrent = () => {
        if (regenerationRef.current !== run || currentArticleIDRef.current !== run.articleId || run.abort.signal.aborted) return false
        if (progressAccountId() === run.account) return true
        restoreRegeneration(run)
        return false
      }
      const updateMotion = () => { run.brief.updateMotion(); run.detailed.updateMotion() }
      const motionQuery = window.matchMedia?.('(prefers-reduced-motion: reduce)')
      document.addEventListener('visibilitychange', updateMotion)
      motionQuery?.addEventListener?.('change', updateMotion)
      let committed = false
      let committedID: number | undefined
      let finalBrief = ''
      let finalDetailed = ''
      let error = ''
      try {
        await generateSummaryStream(articleID, templateId, {
          onBriefDelta: text => { if (isCurrent()) run.brief.push(text) },
          onBriefPhaseDone: () => {
            if (!isCurrent()) return
            run.brief.finish(run.brief.getReceived())
            setStreamPhase('detailed')
          },
          onDetailedDelta: text => { if (isCurrent()) run.detailed.push(text) },
          onBriefDone: text => { finalBrief = text },
          onDetailedDone: text => { finalDetailed = text },
          onDone: historyId => {
            if (!isCurrent()) return
            committed = true
            committedID = historyId
            run.brief.finish(finalBrief || run.brief.getReceived())
            run.detailed.finish(finalDetailed || run.detailed.getReceived())
            setRegenerationSaved(true)
          },
          onError: message => {
            error = message
            if (isCurrent()) restoreRegeneration(run, message)
          },
        }, run.abort.signal, { forceVision: true, earlyBriefPhase: true })
      } catch {
        error = '总结连接中断，请重试'
      } finally {
        try {
          if (!committed && isCurrent()) restoreRegeneration(run, error || '总结连接中断，请重试')
          if (progressAccountId() === run.account && currentArticleIDRef.current === articleID && summaryGenerationRef.current === generation) {
            invalidateArticleDetail(articleID)
            const sameReader = () => progressAccountId() === run.account && currentArticleIDRef.current === articleID && summaryGenerationRef.current === generation
            let data = await fetchDetailForPage(articleID)
            // An abort can race the server's final commit. Refetch a still
            // settling job for a bounded period, without changing selection.
            for (let attempt = 0; !committed && data.summary_job?.state === 'running' && attempt < 3; attempt++) {
              await new Promise(resolve => window.setTimeout(resolve, 500 * (attempt + 1)))
              if (!sameReader()) return
              invalidateArticleDetail(articleID)
              data = await fetchDetailForPage(articleID)
            }
            if (!sameReader()) return
            const history = data.summary_history
            if (history !== undefined) setSummaryHistory(history)
            setHistoryAvailable(available => available || history !== undefined)
            // A canceled request may still be settling server-side. Don't let
            // the generic worker poll take over and change the restored view.
            const settledAfterDisconnect = !committed && data.summary_job?.state === 'done' && (
              (history ?? []).some(row => !currentHistory.some(old => old.id === row.id)) ||
              (!historyAvailable && !!data.article.summary_brief && data.article.summary_brief !== article.summary_brief)
            )
            if (committed || settledAfterDisconnect) {
              setSummaryJob(data.summary_job)
              setArticle(a => a?.id === articleID ? { ...a, summary_brief: data.article.summary_brief, summary_detailed: data.article.summary_detailed } : a)
            }
            if (settledAfterDisconnect) setSummaryError('')
            if (committed && regenerationRef.current === run) {
              // Let the committed stream drain visibly before replacing its preview.
              await Promise.all([run.brief.whenFinished(), run.detailed.whenFinished()])
              const saved = committedID ? history?.find(row => row.id === committedID)
                : latestSummaryHistory((history ?? []).filter(row => row.template_key === templateKey && row.version > baseVersion))
              if (!isCurrent() || !finishRegeneration(run)) return
              setSummarySelection({ articleId: articleID, value: saved ? `history:${saved.id}` : run.previousSelection })
              if (!saved) setSummaryError('总结已保存，历史版本暂未同步，请刷新查看。')
            }
          }
        } catch {
          if (committed && isCurrent()) restoreRegeneration(run, '总结已保存，历史版本暂未同步，请刷新查看。')
        } finally {
          document.removeEventListener('visibilitychange', updateMotion)
          motionQuery?.removeEventListener?.('change', updateMotion)
        }
      }
      return
    }
    setSummaryDisclosure({ articleId: articleID, open: true })
    const requestedID = article.id
    const generation = ++summaryGenerationRef.current
    const ctrl = new AbortController()
    streamAbortRef.current = ctrl
    const isCurrent = () => !ctrl.signal.aborted && currentArticleIDRef.current === requestedID && summaryGenerationRef.current === generation
    setStreamingBrief('')
    setStreamingDetailed('')
    setSummaryError('')
    setStreamPhase('brief')
    const templateKey = summaryTemplateKey(selectedTemplateId)
    const previousVersion = Math.max(0, ...currentHistory.filter(item => item.template_key === templateKey).map(item => item.version))
    setPendingSummary({
      articleId: requestedID, templateKey,
      templateName: templates.find(template => template.id === selectedTemplateId)?.name ?? '默认模板',
      version: previousVersion + 1,
    })
    setSummarySelection({ articleId: requestedID, value: 'pending' })
    let completed = false
    let finalBrief = ''
    let finalDetailed = ''
    try {
      await generateSummaryStream(requestedID, selectedTemplateId, {
        onBriefDelta: t => { if (isCurrent()) setStreamingBrief(prev => prev + t) },
        onBriefPhaseDone: () => { if (isCurrent()) setStreamPhase('detailed') },
        onBriefDone: full => { if (isCurrent()) { finalBrief = full; setStreamingBrief(full) } },
        onDetailedDelta: t => { if (isCurrent()) { setStreamPhase('detailed'); setStreamingDetailed(prev => prev + t) } },
        onDetailedDone: full => { if (isCurrent()) { finalDetailed = full; setStreamingDetailed(full) } },
        onDone: () => {
          if (!isCurrent()) return
          invalidateArticleDetail(requestedID)
          setArticle(a => a?.id === requestedID ? { ...a, summary_brief: finalBrief, summary_detailed: finalDetailed } : a)
          setSummaryJob({ state: 'done' })
          completed = true
        },
        onError: msg => {
          if (!isCurrent()) return
          setSummaryError(msg)
          toast.error('生成总结失败：' + msg)
        },
      }, ctrl.signal, { forceVision: true })
    } catch (error) {
      if (isCurrent()) setSummaryError(error instanceof Error ? error.message : '生成总结失败，请重试。')
    } finally {
      if (isCurrent()) {
        setStreamPhase('idle')
        if (!completed) {
          streamAbortRef.current = null
          setPendingSummary(null)
          setSummarySelection(selection => selection?.value === 'pending'
            ? { articleId: requestedID, value: templateKey } : selection)
        }
        // Keep the temporary version and completed stream visible until persisted
        // history arrives. Other versions remain selectable throughout the refresh.
        invalidateArticleDetail(requestedID)
        try {
          const data = await fetchDetailForPage(requestedID)
          if (!isCurrent() || summaryGenerationRef.current !== generation) return
          setSummaryJob(data.summary_job)
          const history = data.summary_history ?? []
          setSummaryHistory(history)
          setHistoryAvailable(data.summary_history !== undefined)
          const saved = latestSummaryHistory(history.filter(item => item.template_key === templateKey && item.version > previousVersion))
            ?? (completed ? latestSummaryHistory(history) : undefined)
          if (saved) setSummarySelection({ articleId: requestedID, value: `history:${saved.id}` })
          if (saved || data.summary_job?.state === 'done') setSummaryError('')
          setArticle(a => a?.id === requestedID ? { ...a, summary_brief: data.article.summary_brief, summary_detailed: data.article.summary_detailed } : a)
        } catch {
          if (isCurrent() && completed) setSummaryError('总结已生成，历史版本刷新失败，请刷新页面。')
        } finally {
          if (isCurrent()) {
            setPendingSummary(null)
            setSummarySelection(selection => selection?.value === 'pending'
              ? { articleId: requestedID, value: templateKey } : selection)
            setStreamingBrief('')
            setStreamingDetailed('')
            streamAbortRef.current = null
          }
        }
      }
    }
  }

  useEffect(() => {
    if (summaryJob?.state !== 'running' || streamPhase !== 'idle') return
    let canceled = false
    let inFlight = false
    const poll = async () => {
      if (inFlight) return
      inFlight = true
      const generation = summaryGenerationRef.current
      try {
        invalidateArticleDetail(articleID)
        const data = await fetchDetailForPage(articleID)
        if (canceled || currentArticleIDRef.current !== articleID || summaryGenerationRef.current !== generation) return
        setSummaryJob(data.summary_job)
        setSummaryHistory(data.summary_history ?? [])
        setHistoryAvailable(data.summary_history !== undefined)
        if (data.summary_job?.state === 'done') setSummarySelection(null)
        if (data.summary_job?.state === 'done') setSummaryError('')
        setArticle(a => a?.id === articleID ? { ...a, summary_brief: data.article.summary_brief, summary_detailed: data.article.summary_detailed } : a)
      } catch { /* retain running state and retry on the next poll */ } finally { inFlight = false }
    }
    const timer = setInterval(() => { if (!document.hidden) void poll() }, 3000)
    return () => { canceled = true; clearInterval(timer) }
  }, [articleID, summaryJob?.state, streamPhase, fetchDetailForPage])

  const handleFetchContent = async () => {
    if (!article || contentRequestRef.current) return
    const request = Symbol()
    contentRequestRef.current = request
    setFetchingContent(true)
    setManualCaptureNeeded(false)
    try {
      const result = await fetchContent(article.id)
      invalidateArticleDetail(article.id)
      if (contentRequestRef.current !== request) return
      // The endpoint can return the old body with HTTP 200 when extraction
      // found nothing. Offer the same fallback as a failed request.
      if (result.message === 'no content found' || !result.content.trim()) {
        throw new Error('no content found')
      }
      setArticle(current => current?.id === article.id ? {
        ...current,
        content: result.content,
        ...(result.processing_state ? { processing_state: result.processing_state, processing_error: '' } : {}),
        ...(result.content_changed ? { summary_brief: '', summary_detailed: '' } : {}),
        published_at: result.published_at === undefined ? current.published_at : result.published_at,
      } : current)
    } catch (error: any) {
      if (contentRequestRef.current !== request) return
      if (fromBookmarklet && ![409, 422].includes(error?.response?.status)) setManualCaptureNeeded(true)
      if (error?.response?.data?.error) toast.error(error.response.data.error)
      else if (!fromBookmarklet) toast.error('获取内容失败')
    } finally {
      if (contentRequestRef.current === request) {
        contentRequestRef.current = null
        setFetchingContent(false)
      }
    }
  }

  const handleLike = async () => {
    if (!article) return
    if (liked) {
      setLiked(false)
    } else {
      await likeArticle(article.id)
      invalidateArticleDetail(article.id)
      setLiked(true)
      setDisliked(false)
    }
  }

  const handleDislike = async () => {
    if (!article) return
    if (disliked) {
      setDisliked(false)
    } else {
      await dislikeArticle(article.id)
      invalidateArticleDetail(article.id)
      setDisliked(true)
      setLiked(false)
    }
  }

  const handleSave = async () => {
    if (!article) return
    if (saved) {
      await unsaveArticle(article.id)
      invalidateArticleDetail(article.id)
      setSaved(false)
      window.dispatchEvent(new Event('article-content-changed'))
    } else {
      await saveArticle(article.id)
      invalidateArticleDetail(article.id)
      setSaved(true)
      window.dispatchEvent(new Event('article-content-changed'))
    }
  }

  const handleDelete = async () => {
    if (!article) return
    const targetId = article.id
    // Capture nav before the hide, in case the navList changes shape later.
    const goAfter = hasNext ? goNext : handleBack
    try {
      await hideArticle(targetId)
      invalidateArticleDetail(targetId)
    } catch {
      toast.error('删除失败，请稍后重试')
      return
    }
    window.dispatchEvent(new Event('article-content-changed'))
    // Local hint so list pages can hide the row immediately on remount.
    try {
      const arr: number[] = JSON.parse(sessionStorage.getItem('hiddenArticles') || '[]')
      if (!arr.includes(targetId)) {
        arr.push(targetId)
        sessionStorage.setItem('hiddenArticles', JSON.stringify(arr))
      }
    } catch {}
    window.dispatchEvent(new Event('refresh-unread'))
    toast.info('已删除', {
      action: {
        label: '撤销',
        onClick: async () => {
          try {
            await unhideArticle(targetId)
            invalidateArticleDetail(targetId)
            try {
              const arr: number[] = JSON.parse(sessionStorage.getItem('hiddenArticles') || '[]')
              sessionStorage.setItem('hiddenArticles', JSON.stringify(arr.filter(i => i !== targetId)))
            } catch {}
            window.dispatchEvent(new Event('article-content-changed'))
            window.dispatchEvent(new Event('refresh-unread'))
            navigate(`/articles/${targetId}`, { replace: true, state: { from: entryPath } })
          } catch {
            toast.error('撤销失败')
          }
        },
      },
    })
    goAfter()
  }

  const handleRestore = async () => {
    if (!article) return
    try {
      await unhideArticle(article.id)
      invalidateArticleDetail(article.id)
      setHidden(false)
      window.dispatchEvent(new Event('article-content-changed'))
      try {
        const arr: number[] = JSON.parse(sessionStorage.getItem('hiddenArticles') || '[]')
        sessionStorage.setItem('hiddenArticles', JSON.stringify(arr.filter(i => i !== article.id)))
      } catch {}
      window.dispatchEvent(new Event('refresh-unread'))
      toast.success('已恢复')
    } catch {
      toast.error('恢复失败')
    }
  }

  const handleMarkRead = async () => {
    if (!article) return
    const newProgress = await progressQueueRef.current!.replace(article.id, () => updateProgress(article.id, 1.0, true))
    if (currentArticleIDRef.current !== article.id) return
    invalidateArticleDetail(article.id)
    setProgress(newProgress)
    maxScrollRef.current = 1.0
    setCurrentScrollPosition(1.0)
    try {
      const read = JSON.parse(sessionStorage.getItem('readArticles') || '[]')
      if (!read.includes(article.id)) {
        read.push(article.id)
        sessionStorage.setItem('readArticles', JSON.stringify(read))
      }
    } catch {}
    window.dispatchEvent(new CustomEvent('article-read-changed', { detail: { id: article.id, isRead: true } }))
    window.dispatchEvent(new Event('refresh-unread'))
  }

  const handleMarkUnread = async () => {
    if (!article) return
    await progressQueueRef.current!.replace(article.id, () => resetProgress(article.id))
    if (currentArticleIDRef.current !== article.id) return
    invalidateArticleDetail(article.id)
    setProgress(null)
    maxScrollRef.current = 0
    setCurrentScrollPosition(0)
    try {
      const read: number[] = JSON.parse(sessionStorage.getItem('readArticles') || '[]')
      sessionStorage.setItem('readArticles', JSON.stringify(read.filter(id => id !== article.id)))
    } catch {}
    window.dispatchEvent(new CustomEvent('article-read-changed', { detail: { id: article.id, isRead: false } }))
    window.dispatchEvent(new Event('refresh-unread'))
  }

  const handleShareXiaohongshu = () => {
    if (!article) return
    const feedTitle = article.source?.title || article.feed_title || ''
    const text = `📖 ${article.title}\n\n${displayedSummary?.summary_brief || ''}\n\n🔗 ${article.url}\n#RSS阅读 #${feedTitle}`
    navigator.clipboard.writeText(text).then(() => {
      toast.success('已复制到剪贴板，去小红书粘贴发布吧！')
    }).catch(() => {
      toast.error('复制失败，请手动复制')
    })
  }

  const handleExportMarkdown = async () => {
    if (!article) return
    let mdContent: string
    try {
      mdContent = await exportMarkdown(article.id)
    } catch {
      // Fallback: generate markdown locally
      const contentPreview = article.content ? article.content.slice(0, 2000) : ''
      mdContent = `# ${article.title}\n\n> 来源：${article.url}\n\n## 摘要\n\n${article.summary_brief || ''}\n\n---\n\n${contentPreview}`
    }
    const blob = new Blob([mdContent], { type: 'text/markdown;charset=utf-8' })
    const a = document.createElement('a')
    a.href = URL.createObjectURL(blob)
    a.download = article.title.slice(0, 30) + '.md'
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    URL.revokeObjectURL(a.href)
  }

  const formatDate = (dateStr: string | null) => {
    return parsePublicationDate(dateStr)?.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }) ?? ''
  }

  const progressDisplay = deriveProgressDisplay({
    currentPosition: currentScrollPosition,
    historicalHighWater: deriveHistoricalHighWater(progress?.scroll_position, maxScrollRef.current),
  })

  if (loadError && (!article || article.id !== articleID)) return (
    <div className="card" style={{ textAlign: 'center' }}>
      <div className="text-muted">{loadError}</div>
      <div className="flex gap-2" style={{ justifyContent: 'center', marginTop: 12 }}>
        <button className="secondary" onClick={() => void loadArticle()}>重试</button>
        <button className="secondary" onClick={handleBack}><UiIcon name="back" /> 返回</button>
      </div>
    </div>
  )
  if (!article || article.id !== articleID) {
    if (articlePreview) {
      return (
        <div aria-busy={loading}>
          <ArticleDetailPreview article={articlePreview} />
        </div>
      )
    }
    return (
      <div className="card" aria-busy={loading}>
        <ArticleDetailSkeleton />
      </div>
    )
  }

  const tasks = linkSetChildren ?? []
  const taskCount = draftLinks.length + tasks.length + submittingLinks.filter(link => !fetchedURLSet.has(link.url)).length
  const fetchListControls = (
    <>
      {(taskCount > 0 || fetchRefreshPending) && (
        <CollapsibleFab
          articleId={article.id}
          icon="download"
          label={taskCount > 0 ? `抓取列表 ${taskCount}` : '抓取列表'}
          variant="primary"
          title={taskCount > 0 ? `抓取列表（${taskCount}）` : '抓取列表'}
          onActivate={openFetchList}
        />
      )}
      <BatchFetchConfirmDialog
        key={article.id}
        open={fetchListOpen}
        articleId={article.id}
        drafts={draftLinks}
        fetchedURLs={fetchedURLSet}
        tasks={tasks}
        submittingLinks={submittingLinks.filter(link => !fetchedURLSet.has(link.url))}
        busyTaskIDs={busyTaskIDs}
        onDeleteTask={(task) => void updateLinkFetch(task, 'delete')}
        onRetryTask={(task) => void updateLinkFetch(task, 'retry')}
        onRemove={(url) => void removeDrafts([url])}
        onClose={closeFetchList}
        onFetched={handleDraftsFetched}
      />
    </>
  )

  const articleTOC = (
    <ArticleTOC
      key={article.id}
      articleId={article.id}
      contentRevision={article.content?.length ?? 0}
      autoOpenOnScroll={reader.tocAutoOpenOnScroll}
    />
  )

  if (reader.mode === 'reading') {
    return (
      <div className="reader-with-toc">
        <ReadingLayout
          focusTools={workspace?.focusMode}
          subscriptionBanner={fromBookmarklet ? <ClipFeedBanner articleId={article.id} /> : undefined}
          article={{
            title: article.title,
            url: article.url,
            published_at: article.published_at,
            word_count: article.word_count ?? 0,
            reading_minutes: article.reading_minutes ?? 0,
            content: article.content,
            summary_brief: displayedSummary?.summary_brief ?? '',
            summary_detailed: displayedSummary?.summary_detailed ?? '',
          }}
          fontSize={reader.fontSize}
          fontFamily={reader.fontFamily}
          codeWrap={reader.codeWrap}
          summaryOpen={summaryOpen}
          summaryToggleDisabled={summaryMustOpen}
          onToggleSummary={toggleSummary}
          onExit={() => reader.setMode('normal')}
          onFontSize={reader.setFontSize}
          onFontFamily={reader.setFontFamily}
          onCodeWrap={reader.setCodeWrap}
          tocAutoOpen={{ enabled: reader.tocAutoOpenOnScroll, onChange: reader.setTOCAutoOpenOnScroll }}
          onTapBody={toggleReadingChrome}
          onPrev={prevId ? goPrev : undefined}
          onNext={hasNext && !loadingNext ? goNext : undefined}
          onBack={handleBack}
          readerActionContext={readerActionContext}
        />
        {articleTOC}
        {fetchListControls}
      </div>
    )
  }

  const articleBody = (
    <div ref={contentRef} aria-busy={loading} className={workspace ? 'article-reader workspace-article-reader' : 'article-reader'}>
      {fromBookmarklet && <ClipFeedBanner articleId={article.id} />}
      <ArticleProgressBar
        historicalPercent={progressDisplay.historicalPercent}
        currentPercent={progressDisplay.currentPercent}
        aiMarkerPercent={aiMarkerPos === null ? null : Math.min(100, Math.max(0, aiMarkerPos * 100))}
      />

      {refreshError && (
        <div
          className="p-3 rounded-md mb-4 text-sm flex items-center gap-3"
          style={{ border: '1px solid #fde68a', background: '#fffbeb', color: '#92400e' }}
        >
          <span>{refreshError}</span>
          <button
            type="button"
            className="secondary"
            onClick={() => void loadArticle()}
            style={{ fontSize: 13, padding: '2px 10px', marginLeft: 'auto' }}
          >
            重试
          </button>
        </div>
      )}

      {hidden && (
        <div
          className="p-3 rounded-md mb-4 text-sm flex items-center gap-3"
          style={{ border: '1px solid #fca5a5', background: '#fef2f2', color: '#991b1b' }}
        >
          <span><UiIcon name="trash" /> 这篇文章已删除 · 仍可查看</span>
          <button
            type="button"
            className="secondary"
            onClick={handleRestore}
            style={{ fontSize: 13, padding: '2px 10px', marginLeft: 'auto' }}
          >
            恢复
          </button>
        </div>
      )}

      <div className="card">
        <div className="flex-between mb-2">
          <div className="flex gap-1">
            {!workspace && <button
              className="secondary"
              onClick={handleBack}
              style={{ fontSize: 13, padding: '4px 10px' }}
            >
              <UiIcon name="back" /> 返回
            </button>}
            <button
              className="secondary"
              disabled={!prevId}
              onClick={goPrev}
              style={{ fontSize: 13, padding: '4px 10px' }}
              title="上一篇"
            >
              <UiIcon name="chevronLeft" /> 上一篇
            </button>
            <button
              className="secondary"
              disabled={!hasNext || loadingNext}
              onClick={goNext}
              style={{ fontSize: 13, padding: '4px 10px' }}
              title="下一篇"
            >
              {loadingNext ? '加载中…' : <>下一篇 <UiIcon name="chevronRight" /></>}
            </button>
          </div>
          {(article.source || article.feed_title) && (
            <ArticleSourceLink
              article={article}
              label={article.feed_title}
              search={entrySearch}
              className="text-sm"
              style={{ color: 'var(--accent)' }}
              onNavigate={handleSourceFilter}
            />
          )}
        </div>
        <h2><SearchText text={article.title} /></h2>
        <div className="text-muted text-sm mb-2" style={{ display: 'flex', flexWrap: 'wrap', gap: 6, alignItems: 'center' }}>
          <span>{formatDate(article.published_at)}</span>
          <ReadingMeta wordCount={article.word_count} readingMinutes={article.reading_minutes} mediaType={article.media_type} mediaDurationSeconds={article.media_duration_seconds} />
          <span>·</span>
          <a href={article.url} target="_blank" rel="noopener noreferrer"><UiIcon name="external" /> 原文链接</a>
          {progressDisplay.currentPercent > 0 && <span>· 阅读进度 {progressDisplay.currentPercent}%</span>}
        </div>

        <ArticleProvenance article={article} />
        <TagBar key={article.id} articleId={article.id} compact>
        <ArticleNote key={article.id} articleId={article.id} note={article.capture_note || ''}
          onSaved={note => {
            savedNotesRef.current.set(article.id, { note })
            invalidateArticleDetail(article.id)
            setArticle(current => current?.id === article.id ? { ...current, capture_note: note } : current)
            window.dispatchEvent(new Event('article-content-changed'))
          }} />

        </TagBar>

        <ArticlePlayerCard article={article} articleAnchorID={primaryVideoAnchorID} />

        <div className="article-reader-actions" role="group" aria-label="文章操作">
          <button
            type="button"
            className="article-feedback article-feedback--like"
            aria-label="喜欢"
            aria-pressed={liked}
            title={liked ? '取消喜欢' : '喜欢'}
            onClick={handleLike}
          >
            <UiIcon name="like" />
          </button>
          <button
            type="button"
            className="article-feedback article-feedback--dislike"
            aria-label="不喜欢"
            aria-pressed={disliked}
            title={disliked ? '取消不喜欢' : '不喜欢'}
            onClick={handleDislike}
          >
            <UiIcon name="dislike" />
          </button>
          <button
            className="secondary"
            onClick={handleSave}
            aria-label={saved ? '已保存' : '保存'}
            title={saved ? '已保存' : '保存'}
            aria-pressed={saved}
            style={saved ? { backgroundColor: '#f59e0b', color: 'white', borderColor: '#f59e0b' } : {}}
          >
            <UiIcon name="bookmark" />
          </button>
          <button
            type="button"
            className="secondary"
            onClick={progress?.is_completed ? handleMarkUnread : handleMarkRead}
            aria-label={progress?.is_completed ? '标记未读' : '标记已读'}
            title={progress?.is_completed ? '标记未读' : '标记已读'}
            aria-pressed={!!progress?.is_completed}
          >
            <UiIcon name={progress?.is_completed ? 'unread' : 'read'} />
          </button>
          <CopyPublicLinkButton key={article.id} articleId={article.id} compact />
          <ArticleActionsMenu onDelete={handleDelete} actions={[
            { label: '分享', icon: 'share', onClick: () => setShareDialogOpen(true) },
            { label: '阅读模式', icon: 'book', onClick: () => reader.setMode('reading') },
          ]} />
        </div>
      </div>

      {/* Summary-stage banner — content-stage fetch is shown inline in the
          原文内容 card below so the prompt sits where the body would be.
          For PDF clip articles (state=processing && no content yet), the
          OCR banner below is more informative and replaces this one. */}
      {(() => {
        const state = article.processing_state
        const hasContent = !!article.content && article.content.length > 0
        if (state === 'processing' && hasContent) {
          return (
            <div className="p-3 rounded-md mb-4 text-sm" style={{ border: '1px solid var(--border)', background: 'var(--bg-elevated)', color: 'var(--fg-muted)' }}>
              正在生成摘要…
            </div>
          )
        }
        return null
      })()}
      {(article.processing_state === 'queued' || (article.processing_state === 'processing' && article.parent_article_id != null && !article.content)) && (
        <div role="status" className="p-3 rounded-md mb-4 text-sm" style={{ border: '1px solid var(--border)', color: 'var(--fg-muted)' }}>
          已加入抓取队列，后台完成后正文会自动显示。
        </div>
      )}
      {article.processing_state === 'processing' && article.parent_article_id == null && (
        <div
          style={{
            padding: '12px',
            background: '#fff3cd',
            border: '1px solid #ffeaa7',
            borderRadius: '4px',
            marginBottom: '16px',
          }}
        >
          ⏳ 这篇 PDF 正在 OCR 处理中（约 1–5 秒/页，多页 PDF 可能需要几分钟）。处理完成后内容会自动出现，刷新页面即可。
        </div>
      )}
      {article.processing_state === 'failed' && article.processing_error && (
        <div
          style={{
            padding: '12px',
            background: '#f8d7da',
            border: '1px solid #f5c6cb',
            borderRadius: '4px',
            marginBottom: '16px',
          }}
        >
          ❌ 处理失败：{article.processing_error}
        </div>
      )}
      {article.processing_state === 'failed' && !article.processing_error && (
        <div className="p-3 rounded-md mb-4 text-sm flex items-center gap-3" style={{ border: '1px solid var(--border)', background: 'var(--bg-elevated)' }}>
          <span style={{ color: 'var(--fg-muted)' }}>抓取失败</span>
          <button
            type="button"
            className="px-2 py-1 text-xs rounded"
            style={{ border: '1px solid var(--border)', color: 'var(--fg)' }}
            onClick={async () => {
              const generation = loadGenerationRef.current
              try {
                await expandLinkSetChild(article.id)
                invalidateArticleDetail(article.id)
                const linkRevision = linkFetchScope.revision
                const data = await fetchDetailForPage(article.id)
                if (generation !== loadGenerationRef.current) return
                setArticle(data.article)
                if (linkFetchScope.revision === linkRevision) syncLinkFetches(data)
              } catch (e) {
                console.warn('retry failed', e)
              }
            }}
          >
            重试
          </button>
        </div>
      )}

      {/* Summary section — shown before content */}
      <div ref={summaryRef} className="card article-summary-section" style={liveRegeneration && viewingPending && liveRegeneration.previousHeight ? { minHeight: liveRegeneration.previousHeight } : undefined}>
        <div className="flex-between mb-2 summary-controls">
          <button type="button" className="article-summary-toggle" aria-label={summaryOpen ? '收起 AI 总结' : '展开 AI 总结'} aria-expanded={summaryOpen} aria-controls={`article-summary-${articleID}`} disabled={summaryMustOpen} onClick={toggleSummary}>
            <UiIcon name={summaryOpen ? "chevronDown" : "chevronRight"} size={14} /> AI 总结
          </button>
          <div className="article-summary-tools">
            <select
              aria-label="总结模板与版本"
              value={selectionValue}
              onChange={e => setSummarySelection({ articleId: articleID, value: e.target.value })}
              style={{ fontSize: 13, padding: '2px 6px' }}
            >
              {selectionOptions.map(option => (
                <option key={option.value} value={option.value} title={option.title}>{option.label}</option>
              ))}
            </select>
            {(liveRegeneration || selectingTemplate || viewingPending || (!usesLocalAI && !!selectedHistory)) && <button type="button"
              className={hasSavedSummary ? `secondary${!usesLocalAI ? ' summary-regenerate-action' : ''}` : ''}
              onClick={liveRegeneration && !regenerationSaved ? () => restoreRegeneration(liveRegeneration) : handleRegenerateWithTemplate}
              disabled={generatingSummary && (!liveRegeneration || regenerationSaved)}
              style={{ fontSize: 13, padding: '4px 12px' }}
            >
              {regenerationSaved ? '已保存' : liveRegeneration ? '停止' : generatingSummary ? '生成中' : hasSavedSummary ? '重新生成' : '生成总结'}
            </button>}
          </div>
        </div>

        <div id={`article-summary-${articleID}`} hidden={!summaryOpen}>
        {summaryOpen && <>
        {!selectedHistory && streamPhase === 'idle' && summaryJob?.state === 'running' && <p role="status" className="text-muted text-sm">总结正在生成，完成后会自动更新。</p>}
        {streamPhase === 'idle' && (summaryError || summaryJob?.state === 'failed') && <p role="alert" className="text-sm">{summaryError || summaryJob?.last_error || '上次生成失败，可以重试。'}</p>}
        {streamPhase === 'idle' && !summaryError && summaryJob?.state === 'skipped' && <p className="text-muted text-sm">{summaryJob.last_error || '当前 AI 服务商内容审核拦截，暂无法生成总结。'}</p>}
        {viewingPending && liveRegeneration ? (
          <div className="markdown-body">
            <RegeneratingSummary brief={liveRegeneration.brief} detailed={liveRegeneration.detailed} detailedStarted={streamPhase === 'detailed' || regenerationSaved}
              active={!regenerationSaved} detailOpen={detailedOpen} searchActive={!!searchQuery} onToggleDetail={() => setDetailedDisclosure(detailedOpen ? null : articleID)} />
          </div>
        ) : viewingPending ? (
          <div className="markdown-body">
            {streamingBrief && (
              <SummaryMarkdown source={streamingBrief + (streamPhase === 'brief' ? ' ▍' : '')} />
            )}
            {streamingDetailed && (
              <>
                <hr style={{ margin: '12px 0', borderColor: 'var(--border)' }} />
                <SummaryMarkdown source={streamingDetailed + (streamPhase === 'detailed' ? ' ▍' : '')} />
              </>
            )}
            {!streamingBrief && !streamingDetailed && (
              <div className="text-muted text-sm" style={{ padding: '8px 0' }}>正在生成总结...</div>
            )}
          </div>
        ) : (displayedSummary?.summary_brief || displayedSummary?.summary_detailed) ? (
          <div className="markdown-body">
            {displayedSummary.summary_brief && (
              <SummaryMarkdown source={displayedSummary.summary_brief} />
            )}
            {displayedSummary.summary_brief?.trim() && displayedSummary.summary_detailed && <button type="button" className="article-detailed-toggle" aria-expanded={detailedOpen} aria-controls={`article-detailed-${articleID}`} disabled={!!searchQuery} onClick={() => setDetailedDisclosure(detailedOpen ? null : articleID)}>
              {detailedOpen ? '收起详细总结' : '展开详细总结'}<UiIcon name={detailedOpen ? 'chevronUp' : 'chevronDown'} size={14} />
            </button>}
            {displayedSummary.summary_detailed && (!displayedSummary.summary_brief?.trim() || detailedOpen) && (
              <div id={`article-detailed-${articleID}`}>
                {displayedSummary.summary_brief?.trim() && <hr />}
                <SummaryMarkdown source={displayedSummary.summary_detailed} />
              </div>
            )}
          </div>
        ) : summaryJob?.state === 'running' ? null : (
          <div className="text-muted text-sm" style={{ padding: '8px 0' }}>
            暂无总结，点击右上角"生成总结"按钮
          </div>
        )}
        </>}
        </div>
      </div>

      {/* Content section: hidden entirely for video articles without
           transcript yet (the worker handles them; original-page scraping
           produces useless boilerplate for YouTube/Bilibili watch pages). */}
      {(() => {
        const isVideo = article.media_type?.startsWith('video/')
        if (isVideo && !article.content) return null
        const state = article.processing_state
        const hasContent = !!article.content && article.content.length > 0
        const workerFetching = state === 'stub' || state === 'queued' || (state === 'processing' && !hasContent)
        const refetchDisabled = fetchingContent || workerFetching
        const refetchTitle = workerFetching ? '正在抓取' : undefined
        return (
          <div className="card">
            <div className="flex-between mb-1">
              <h3>{isVideo ? '字幕' : '原文内容'}</h3>
              {!isVideo && (
                <button onClick={handleFetchContent} disabled={refetchDisabled} title={refetchTitle}>
                  {fetchingContent ? '获取中...' : '重新抓取'}
                </button>
              )}
            </div>
            {fromBookmarklet && manualCaptureNeeded && (
              <div role="alert" className="text-muted text-sm mb-1">
                后端抓取未成功，可打开原网页，使用 RSS Pal 扩展或书签重新抓取。
                {' '}<a href={article.url} target="_blank" rel="noopener noreferrer">打开原网页手动抓取</a>
              </div>
            )}
            {article.content ? (
              article.kind === 'tweet' ? (
                <TweetCard article={article} />
              ) : (
                <div
                  className={isPDFClipArticle(article) ? 'pdf-clip-columns' : undefined}
                  style={{ lineHeight: 1.8, fontSize: workspace?.focusMode ? reader.fontSize : 15,
                    fontFamily: workspace?.focusMode ? `var(--font-${reader.fontFamily})` : undefined }}
                >
                  <CodeWrapContext.Provider value={reader.codeWrap}>
                    <ReaderActionContext.Provider value={readerActionContext}>
                      <MarkdownArticle
                        source={article.content} originalUrl={article.url}
                        imageDimensions={article.image_dimensions}
                        suppressVideo={primaryVideo}
                      />
                    </ReaderActionContext.Provider>
                  </CodeWrapContext.Provider>
                </div>
              )
            ) : workerFetching ? (
              <div className="text-muted">正在抓取...</div>
            ) : (
              <div className="text-muted">暂无内容，点击"重新抓取"从原文链接抓取</div>
            )}
          </div>
        )
      })()}

      <ShareDialog
        articleId={article.id}
        articleTitle={article.title}
        summaryHistoryId={selectedSummaryId}
        summaryBrief={displayedSummary?.summary_brief}
        summaryDetailed={displayedSummary?.summary_detailed}
        content={article.content}
        open={shareDialogOpen}
        onClose={() => setShareDialogOpen(false)}
        onCopyXiaohongshu={handleShareXiaohongshu}
        onExportMarkdown={() => void handleExportMarkdown()}
      />
      {fetchListControls}
      {(article.links_extendable === true || (linkSetChildren?.length ?? 0) > 0) && (
        <ExcludeArticleSearch><LinkSetChildren
          children={tasks}
          onRetry={(task) => void updateLinkFetch(task, 'retry')}
        /></ExcludeArticleSearch>
      )}
      {/* Bottom nav so readers don't have to scroll back up to switch articles.
          BackFab handles the back-to-list affordance. */}
      <div className="card" style={{ display: 'flex', gap: 8, flexWrap: 'wrap', justifyContent: 'space-between' }}>
        <button
          className="secondary"
          disabled={!prevId}
          onClick={goPrev}
          style={{ fontSize: 13, padding: '6px 14px' }}
        >
          <UiIcon name="chevronLeft" /> 上一篇
        </button>
        <button
          className="secondary"
          disabled={!hasNext || loadingNext}
          onClick={goNext}
          style={{ fontSize: 13, padding: '6px 14px' }}
        >
          {loadingNext ? '加载中…' : <>下一篇 <UiIcon name="chevronRight" /></>}
        </button>
      </div>
      {!workspace && <BackFab onClick={handleBack} />}
      {workspace?.focusMode ? <ReaderSettingsPanel focusTools
        fontSize={reader.fontSize} fontFamily={reader.fontFamily} codeWrap={reader.codeWrap}
        onFontSize={reader.setFontSize} onFontFamily={reader.setFontFamily} onCodeWrap={reader.setCodeWrap}
        tocAutoOpen={{ enabled: reader.tocAutoOpenOnScroll, onChange: reader.setTOCAutoOpenOnScroll }}
      /> : <BackToTopButton />}
    </div>
  )
  return <div className="reader-with-toc">{articleBody}{articleTOC}</div>
}
