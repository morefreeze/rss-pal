import ZeroFeedOnboarding from '../components/ZeroFeedOnboarding'
import StarterSamplePreview from '../components/StarterSamplePreview'
import UiIcon from '../components/UiIcon'
import '../components/ReadingPages.css'
import { useReadingWorkspace, WorkspaceSidebar, WorkspaceEmptyReader } from '../workspace/ReadingWorkspaceContext'
import { SearchText } from '../components/ArticleSearch'
import { parsePublicationDate } from '../utils/publicationDate'
import { useState, useEffect, useLayoutEffect, useCallback, useMemo, useRef } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { getArticles, getGroupedArticles, searchArticles, getDailyDigest, markAllRead, markReadRange, ReadDirection, Article, ArticleListItem, ArticleSort, ArticleOrder, Feed, GroupedArticles, getFeeds, getTagSidebar, TagSidebarData } from '../api/client'
import { writeNav, type NavContext } from '../utils/articleNav'
import ReadingMeta from '../components/ReadingMeta'
import ArticleCard from '../components/ArticleCard'
import ArticleReadSurface from '../components/ArticleReadSurface'
import ArticleReaderLink from '../components/ArticleReaderLink'
import { ArticleListSkeleton } from '../components/ArticleListSkeleton'
import BackToTopButton from '../components/BackToTopButton'
import GroupedArticleView from '../components/GroupedArticleView'
import ClipPage from './ClipPage'
import type { ClipSelection } from '../components/ClipTagSidebar'
import TagSidebar, { TagFilter } from '../components/TagSidebar'
import SidebarToggleButton from '../components/SidebarToggleButton'
import OverflowMenu from '../components/OverflowMenu'
import { usePlayer } from '../player/PlayerContext'
import { useExposureTracking, reportClick } from '../hooks/useExposureTracking'
import { useBreakpoint } from '../hooks/useBreakpoint'
import { useInfiniteScrollTrigger } from '../hooks/useInfiniteScrollTrigger'
import { useArticleDetailPrefetch } from '../hooks/useArticleDetailPrefetch'
import ArticleSourceLink from '../components/ArticleSourceLink'
import { saveListReturn, takeListReturn } from '../utils/articleListReturn'
import { toast } from '../utils/toast'
import { recordReadArticles, showReadUndoToast } from '../utils/markReadArticles'
import { pinyinSearchIncludes } from '../utils/pinyinSearch'
import { captureReadContinuation, findReadContinuation, scrollToReadContinuation, type ReadContinuation } from '../utils/readContinuation'

const PAGE_SIZE = 20

// PREFETCH_OFFSET attaches the IntersectionObserver to the Nth-from-last
// article rather than a sentinel below the list, so the next page starts
// fetching while the user still has ~7 articles left to read.
const PREFETCH_OFFSET = 7

// MediaIndicator shows a per-article badge for media articles. Audio
// articles get a clickable ▶ play button (starts inline playback); video
// articles get a non-interactive 🎬 marker (video must play inside the
// article page where the embed lives). Rendered as siblings rather than
// either/or so an article that ever has both kinds of media displays
// both icons.
// MediaIndicator accepts either an Article (detail) or ArticleListItem
// (list) — both carry the media_url/media_type fields it inspects.
type MediaIndicatorArticle = Article | ArticleListItem
function MediaIndicator({ article, onPlay }: { article: MediaIndicatorArticle; onPlay: (a: MediaIndicatorArticle) => void }) {
  if (!article.media_url) return null
  const t = article.media_type ?? ''
  const isVideo = t.startsWith('video/')
  const isAudio = t.startsWith('audio/')
  // Articles with media_url but no recognised type fall back to the
  // play-button shape (the original behaviour).
  const audioFallback = !isVideo && !isAudio

  return (
    <span style={{ display: 'inline-flex', gap: 4, marginRight: 8, flexShrink: 0 }}>
      {isVideo && (
        <span
          title="视频"
          aria-label="视频"
          className="tag-chip"
          style={{ border: '1px solid var(--border)' }}
        >
          <UiIcon name="video" size={14} /> 视频
        </span>
      )}
      {(isAudio || audioFallback) && (
        <button
          type="button"
          aria-label="播放"
          title="音频 · 点击播放"
          className="btn-ghost btn-sm"
          onClick={(e) => {
            e.preventDefault()
            e.stopPropagation()
            onPlay(article)
          }}
          style={{ borderRadius: 999 }}
        >
          <UiIcon name="play" size={14} /> 音频
        </button>
      )}
    </span>
  )
}

// Home-screen launches can create new sessions; keep list preferences across launches.
function readListPreference(key: string, legacyKey?: string): string | null {
  try {
    const value = localStorage.getItem(key)
    if (value !== null) return value
  } catch {}
  try {
    return sessionStorage.getItem(key)
      ?? (legacyKey ? sessionStorage.getItem(legacyKey) : null)
  } catch { return null }
}

function readTagFilter(): TagFilter {
  try {
    const value = JSON.parse(readListPreference('articleTagFilter') || 'null')
    if (value?.kind === 'all' || value?.kind === 'untagged') return { kind: value.kind }
    if (value?.kind === 'tag' && Number.isSafeInteger(value.id) && value.id > 0) {
      return { kind: 'tag', id: value.id }
    }
  } catch {}
  return { kind: 'all' }
}

// SearchArticleRow renders a single article card in the search-results panel.
function SearchArticleRow({
  article,
  isRead,
  isFocused,
  idx,
  onPlay,
  formatDate,
  stripMarkdown,
  searchQuery,
  onOpen,
  onFocus,
  sourceSearch,
  onSourceFilter,
}: {
  article: ArticleListItem
  isRead: boolean
  isFocused: boolean
  idx: number
  onPlay: (a: ArticleListItem) => void
  formatDate: (d: string | null) => string
  stripMarkdown: (t: string) => string
  searchQuery: string
  onOpen: (id: number, preview: ArticleListItem) => void
  onFocus: (idx: number) => void
  sourceSearch: string
  onSourceFilter: (feedId: number, href: string) => void
}) {
  const workspace = useReadingWorkspace()
  const exposureRef = useExposureTracking(article.id)
  const openResult = () => {
    onFocus(idx)
    onOpen(article.id, article)
  }

  return (
    <div
      ref={exposureRef}
      className="card"
      data-article-card
      data-article-id={article.id}
      data-selected={workspace?.isActive && workspace.selectedArticleId === article.id || undefined}
      style={{
        display: 'block',
        cursor: 'pointer',
        outline: isFocused && !workspace?.isReaderOpen ? '2px solid var(--accent)' : 'none',
        outlineOffset: -2,
      }}
      onClick={openResult}
    >
      <div style={{ display: 'flex', alignItems: 'flex-start', gap: 8 }}>
        {!isRead && (
          <span style={{ width: 8, height: 8, borderRadius: '50%', background: 'var(--accent)', flexShrink: 0, marginTop: 6 }} />
        )}
        <div className="article-card-content" style={{ flex: 1 }}>
          <div className={`article-card-title-row ${isRead ? 'text-muted' : 'text-bold'}`} style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap' }}>
            <MediaIndicator article={article} onPlay={onPlay} />
            <ArticleReaderLink href={`/articles/${article.id}?q=${encodeURIComponent(searchQuery.trim())}`} onOpen={openResult} className="article-card-title">
              <SearchText text={article.title} query={searchQuery} />
            </ArticleReaderLink>
          </div>
          {(article.search_snippet || article.summary_brief) && (
            <div className="article-card-summary text-muted text-sm mt-1">
              <SearchText text={article.search_snippet || stripMarkdown(article.summary_brief).slice(0, 160)} query={searchQuery} />
            </div>
          )}
          <div className="flex-between mt-1">
            <div className="flex gap-2" style={{ alignItems: 'center' }}>
              <span className="text-muted text-sm">{formatDate(article.published_at)}</span>
              <ReadingMeta wordCount={article.word_count} readingMinutes={article.reading_minutes} mediaType={article.media_type} mediaDurationSeconds={article.media_duration_seconds} />
            </div>
            {(article.source || article.feed_title) && (
              <ArticleSourceLink
                article={article}
                label={article.feed_title}
                search={sourceSearch}
                className="text-sm"
                style={{ padding: '1px 6px', background: 'var(--accent-soft)', borderRadius: 4, color: 'var(--accent)' }}
                onNavigate={onSourceFilter}
              />
            )}
          </div>
        </div>
      </div>
    </div>
  )
}

function formatFeedOption(feed: Feed): string {
  const label = feed.title || feed.url
  return feed.unread_count > 0 ? `${label} (${feed.unread_count})` : label
}

function FeedPicker({
  feeds,
  selectedFeed,
  disabled,
  compact,
  onSelect,
}: {
  feeds: Feed[]
  selectedFeed: number | null
  disabled: boolean
  compact: boolean
  onSelect: (feedId: number | null) => void
}) {
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const rootRef = useRef<HTMLDivElement>(null)
  const inputRef = useRef<HTMLInputElement>(null)
  const selected = feeds.find(feed => feed.id === selectedFeed)
  const selectedLabel = selected ? formatFeedOption(selected) : '全部订阅'
  const normalizedQuery = query.trim().toLocaleLowerCase()
  const filteredFeeds = useMemo(() => {
    if (!normalizedQuery) return feeds
    return feeds.filter(feed =>
      pinyinSearchIncludes(`${feed.title || ''} ${feed.url}`, normalizedQuery),
    )
  }, [feeds, normalizedQuery])

  useEffect(() => {
    if (!open) {
      setQuery('')
      return
    }
    inputRef.current?.focus()
  }, [open])

  useEffect(() => {
    if (!open) return
    const handlePointerDown = (event: PointerEvent) => {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false)
    }
    document.addEventListener('pointerdown', handlePointerDown)
    return () => document.removeEventListener('pointerdown', handlePointerDown)
  }, [open])

  const pick = (feedId: number | null) => {
    onSelect(feedId)
    setOpen(false)
  }

  return (
    <div
      ref={rootRef}
      className="feed-picker"
      style={compact ? { width: '100%' } : undefined}
    >
      <button
        type="button"
        className="toolbar-control feed-picker-button"
        aria-label={`订阅筛选：${selectedLabel}`}
        aria-haspopup="listbox"
        aria-expanded={open}
        disabled={disabled}
        onClick={() => setOpen(value => !value)}
      >
        <span className="feed-picker-label">{selectedLabel}</span>
        <span aria-hidden="true" className="feed-picker-caret"><UiIcon name="chevronDown" size={14} /></span>
      </button>
      {open && (
        <div className="feed-picker-popover">
          <input
            ref={inputRef}
            type="search"
            placeholder="搜索订阅..."
            value={query}
            onChange={event => setQuery(event.target.value)}
            className="toolbar-control feed-picker-search"
            onKeyDown={event => {
              if (event.key === 'Escape') setOpen(false)
            }}
          />
          <div role="listbox" aria-label="订阅列表" className="feed-picker-list">
            <button
              type="button"
              role="option"
              aria-selected={selectedFeed == null}
              className="feed-picker-option"
              onClick={() => pick(null)}
            >
              全部订阅
            </button>
            {filteredFeeds.map(feed => (
              <button
                type="button"
                role="option"
                aria-selected={selectedFeed === feed.id}
                key={feed.id}
                className="feed-picker-option"
                onClick={() => pick(feed.id)}
              >
                {formatFeedOption(feed)}
              </button>
            ))}
            {filteredFeeds.length === 0 && (
              <div className="feed-picker-empty">没有匹配的订阅</div>
            )}
          </div>
        </div>
      )}
    </div>
  )
}

export default function ArticleListPage({ allowLegacyBriefing = true }: { allowLegacyBriefing?: boolean }) {
  const workspace = useReadingWorkspace()
  const listRootRef = useRef<HTMLDivElement>(null)
  const listScrollPosition = () => workspace?.getListScrollElement()?.scrollTop ?? window.scrollY
  const navigate = useNavigate()
  const [searchParams, setSearchParams] = useSearchParams()
  const wantsClip = searchParams.get('view') === 'clip'
  const sourceSearch = searchParams.toString()
  const articleEntryPath = sourceSearch ? `/articles?${sourceSearch}` : '/articles'
  const player = usePlayer()
  const breakpoint = useBreakpoint()
  // On phone the toolbar tucks non-priority controls (search, feed select,
  // sort, 分组) under a ⋯ menu so the row only carries 仅未读 / 已保存 / 全部已读.
  const compactToolbar = !!workspace || breakpoint === 'phone'
  const [articles, setArticles] = useState<ArticleListItem[]>([])
  const [briefingArticles, setBriefingArticles] = useState<Article[]>([])
  const [feeds, setFeeds] = useState<Feed[]>([])
  const [feedsLoaded, setFeedsLoaded] = useState(false)
  const [loading, setLoading] = useState(true)
  const [loadingMore, setLoadingMore] = useState(false)
  const [listError, setListError] = useState('')
  const failedPageRef = useRef<{ offset: number; reset: boolean; restoreThrough?: number }>({ offset: 0, reset: true })
  const restoreScrollRef = useRef<number | null>(null)
  const restoredListRef = useRef<ReturnType<typeof takeListReturn>>(null)
  const [selectedFeed, setSelectedFeed] = useState<number | null>(() => {
    // URL ?feed_id=<n> wins on initial mount (deep link from extension popup, etc.)
    try {
      const urlFeedId = searchParams.get('feed_id')
      if (urlFeedId) {
        const n = parseInt(urlFeedId, 10)
        if (Number.isFinite(n) && n > 0) {
          // mirror to sessionStorage so refreshing keeps the selection
          try { sessionStorage.setItem('selectedFeed', JSON.stringify(n)) } catch {}
          return n
        }
      }
    } catch {}
    try { return JSON.parse(sessionStorage.getItem('selectedFeed') || 'null') } catch { return null }
  })
  // ?saved=1 (set by the /saved legacy redirect) force-ticks the saved
  // checkbox at mount time so the very first fetch already carries the
  // filter — avoids a transient unfiltered render that would race the
  // refetch.
  const savedRedirect = (() => {
    try { return searchParams.get('saved') === '1' }
    catch { return false }
  })()
  const [unreadOnly, setUnreadOnly] = useState(() => {
    if (savedRedirect) return false
    return readListPreference('unreadOnly') === 'true'
  })
  const [savedOnly, setSavedOnly] = useState(() => {
    if (searchParams.has('feed_id')) return false
    if (savedRedirect) return true
    return readListPreference('savedOnly') === 'true'
  })
  const [sortField, setSortField] = useState<ArticleSort>(() => {
    const v = readListPreference('articlesSortField', 'articlesSort')
    return v === 'captured' ? 'captured' : 'published'
  })
  const [sortDir, setSortDir] = useState<ArticleOrder>(() => {
    return readListPreference('articlesSortDir') === 'asc' ? 'asc' : 'desc'
  })
  // Persist both values on mount (migrating old sessions) and after changes.
  useEffect(() => {
    try {
      localStorage.setItem('articlesSortField', sortField)
      localStorage.setItem('articlesSortDir', sortDir)
    } catch {}
  }, [sortField, sortDir])
  const [showBriefing, setShowBriefing] = useState(() => {
    try { return localStorage.getItem('showBriefing') === 'true' } catch { return false }
  })
  const [grouped, setGrouped] = useState(() => {
    return readListPreference('articlesGrouped') === 'true' && readTagFilter().kind === 'all'
  })
  const [groupedData, setGroupedData] = useState<GroupedArticles | null>(null)
  const [groupedLoading, setGroupedLoading] = useState(false)
  const [offset, setOffset] = useState(0)
  const [hasMore, setHasMore] = useState(true)
  const [searchQuery, setSearchQuery] = useState(() => searchParams.get('q') || '')
  const [searchResults, setSearchResults] = useState<ArticleListItem[] | null>(null)
  const [searching, setSearching] = useState(false)
  const [markingAllRead, setMarkingAllRead] = useState(false)
  const [markingRead, setMarkingRead] = useState(false)
  const readMutationRef = useRef(false)
  const pendingReadScrollRef = useRef<{id:number; generation:number; viewGeneration:number} | null>(null)
  const loadMoreRef = useRef<HTMLDivElement>(null)
  const requestGenerationRef = useRef(0)
  const searchRef = useRef<HTMLInputElement>(null)
  const [sessionReadIds, setSessionReadIds] = useState<Set<number>>(() => {
    try {
      return new Set(JSON.parse(sessionStorage.getItem('readArticles') || '[]'))
    } catch { return new Set() }
  })
  const [sidebarOpen, setSidebarOpen] = useState<boolean>(() => {
    try { return localStorage.getItem('tagSidebarOpen') === 'true' } catch { return false }
  })
  const [tagFilter, setTagFilter] = useState<TagFilter>(readTagFilter)
  const listReturnKey = JSON.stringify([selectedFeed, unreadOnly, savedOnly, sortField, sortDir, tagFilter, articleEntryPath])
  useLayoutEffect(() => {
    if (restoreScrollRef.current === null || loading) return
    const scrollY = restoreScrollRef.current
    restoreScrollRef.current = null
    const scrollElement = workspace?.getListScrollElement()
    if (scrollElement) scrollElement.scrollTo(0, scrollY)
    else window.scrollTo(0, scrollY)
  }, [articles, loading])
  // Save state together so automatically unticked filters cannot return later.
  useEffect(() => {
    try {
      localStorage.setItem('unreadOnly', String(unreadOnly))
      localStorage.setItem('savedOnly', String(savedOnly))
      localStorage.setItem('articlesGrouped', String(grouped))
      localStorage.setItem('articleTagFilter', JSON.stringify(tagFilter))
    } catch {}
  }, [unreadOnly, savedOnly, grouped, tagFilter])
  const [tagSidebarData, setTagSidebarData] = useState<TagSidebarData | null>(null)
  const [focusedArticleId, setFocusedArticleId] = useState<number | null>(null)
  const searchTimeout = useRef<ReturnType<typeof setTimeout> | null>(null)
  // Mirrors the embedded ClipPage's tag/source selection so the toolbar
  // (mark-all-read in particular) acts on the same subset the user sees.
  const [clipSelection, setClipSelection] = useState<ClipSelection>({ kind: 'all' })
  const [clipListState, setClipListState] = useState<{ feedId?: number; count: number; loading: boolean }>({ count: 0, loading: true })
  const clipEmptyState = <section className="card" style={{ padding: 24, textAlign: 'center' }}>
    <h3>还没有网摘</h3>
    <p className="text-muted">遇到微信长文、技术博客或 PDF，用浏览器扩展、书签或 iPhone 快捷指令一键收进网摘，自动生成中文要点。</p>
    <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'center', gap: 12, marginTop: 16 }}>
      <Link className="public-reader-primary-cta" to="/settings#tools">去配置收藏工具</Link>
      <Link to="/articles">先去看看订阅文章</Link>
    </div>
  </section>

  // 网摘 (clip) mode: when the selected feed is the user's clip bin,
  // swap the regular article list for the tag-sidebar layout that used
  // to live at /saved. The dropdown stays so the user can switch back
  // to other feeds, but unread/saved checkboxes, search, and
  // mark-all-read are hidden because /api/clip doesn't support them.
  const selectedFeedObj = feeds.find(f => f.id === selectedFeed)
  const isClippingMode = wantsClip || selectedFeedObj?.feed_type === 'clip'
  const readViewKey = JSON.stringify([listReturnKey, searchQuery, grouped, isClippingMode])
  const readViewRef = useRef({key: readViewKey, generation: 0})
  if (readViewRef.current.key !== readViewKey) {
    readViewRef.current = {key: readViewKey, generation: readViewRef.current.generation + 1}
    pendingReadScrollRef.current = null
  }
  const resetWorkspaceSelection = () => {
    if (!workspace?.isActive) return
    workspace.closeReader()
    const element = workspace.getListScrollElement()
    if (element) element.scrollTo(0, 0)
    else window.scrollTo(0, 0)
  }
  const handleFeedSelect = useCallback((val: number | null, saved = false) => {
    setSelectedFeed(val)
    setSavedOnly(saved)
    try { sessionStorage.setItem('selectedFeed', JSON.stringify(val)) } catch {}
    const pickedClip = val != null && feeds.find(f => f.id === val)?.feed_type === 'clip'
    const nextParams = new URLSearchParams(searchParams)
    nextParams.delete('q')
    nextParams.delete('saved')
    if (val != null) nextParams.set('feed_id', String(val))
    else nextParams.delete('feed_id')
    if (pickedClip && !wantsClip) {
      nextParams.set('view', 'clip')
    } else if (!pickedClip && wantsClip) {
      nextParams.delete('view')
    }
    // Always change the list route, including when the cached list is beside
    // /articles/:id. A single navigation closes the reader without restoring
    // its old listPath or dropping the filter with location.state.from.
    navigate(`/articles${nextParams.size ? `?${nextParams}` : ''}`)
    workspace?.getListScrollElement()?.scrollTo(0, 0)
  }, [feeds, wantsClip, searchParams, navigate, workspace])

  const previousFeedParam = useRef(searchParams.get('feed_id'))
  const previousWorkspaceActive = useRef(workspace?.isActive)
  useEffect(() => {
    const raw = searchParams.get('feed_id')
    const previous = previousFeedParam.current
    previousFeedParam.current = raw
    const reactivated = workspace?.isActive === true && previousWorkspaceActive.current === false
    previousWorkspaceActive.current = workspace?.isActive
    if (!raw) {
      if (previous && !wantsClip) {
        setSelectedFeed(null)
        try { sessionStorage.setItem('selectedFeed', 'null') } catch {}
      }
      return
    }
    const nextFeed = parseInt(raw, 10)
    if (!Number.isFinite(nextFeed) || nextFeed <= 0) return
    // q and other same-feed query changes must preserve an explicit saved
    // filter. Only a new feed URL or returning to its cached list resets it.
    if (raw !== previous || reactivated) setSavedOnly(false)
    if (nextFeed === selectedFeed) return
    setSelectedFeed(nextFeed)
    try { sessionStorage.setItem('selectedFeed', JSON.stringify(nextFeed)) } catch {}
  }, [searchParams, wantsClip, workspace?.isActive])

  const handleSourceFilter = useCallback((feedId: number) => {
    if (searchTimeout.current) {
      clearTimeout(searchTimeout.current)
      searchTimeout.current = null
    }
    setSearchQuery('')
    setSearchResults(null)
    setSearching(false)
    handleFeedSelect(feedId)
  }, [handleFeedSelect])
  const { promote: promoteArticlePrefetch, registerCard: registerArticlePrefetchCard } = useArticleDetailPrefetch(
    isClippingMode ? [] : articles.slice(0, 6).map(article => article.id),
    !isClippingMode,
  )

  const toggleSidebar = useCallback(() => {
    setSidebarOpen(o => {
      const next = !o
      try { localStorage.setItem('tagSidebarOpen', String(next)) } catch {}
      return next
    })
  }, [])

  const selectTag = (sel: TagFilter) => {
    resetWorkspaceSelection()
    if (sel.kind !== 'all' && grouped) setGrouped(false)
    setTagFilter(sel)
  }

  useEffect(() => {
    void loadFeeds().catch(() => {})
    const onRefreshUnread = () => {
      try {
        setSessionReadIds(new Set(JSON.parse(sessionStorage.getItem('readArticles') || '[]')))
      } catch {}
      void loadFeeds().catch(() => {})
    }
    window.addEventListener('refresh-unread', onRefreshUnread)
    window.addEventListener('subscriptions-changed', onRefreshUnread)
    return () => {
      window.removeEventListener('refresh-unread', onRefreshUnread)
      window.removeEventListener('subscriptions-changed', onRefreshUnread)
    }
  }, [])

  const showLegacyBriefing = !workspace && allowLegacyBriefing
  useEffect(() => {
    if (showLegacyBriefing) void loadBriefing()
  }, [showLegacyBriefing])

  // /saved (legacy bookmark) redirects here as /articles?saved=1. The
  // savedOnly state is already initialized to true by the lazy init above;
  // here we just persist that choice and strip the param so a reload
  // doesn't re-tick if the user clears the box.
  useEffect(() => {
    if (searchParams.get('saved') !== '1') return
    setSavedOnly(true)
    setUnreadOnly(false)
    try {
      sessionStorage.setItem('savedOnly', 'true')
      sessionStorage.setItem('unreadOnly', 'false')
    } catch {}
    const next = new URLSearchParams(searchParams)
    next.delete('saved')
    setSearchParams(next, { replace: true })
  }, [searchParams, setSearchParams])

  // Reconcile the ?view=clip URL param with the dropdown selection.
  // - view=clip + non-clip selection → switch to the clip feed
  // - view=clip + no clip feed exists → leave selection null and show hint
  // - no view param + currently on clip feed → clear selection back to "all"
  useEffect(() => {
    if (feeds.length === 0) return
    const clipFeed = feeds.find(f => f.feed_type === 'clip')
    const selectedIsClip = feeds.find(f => f.id === selectedFeed)?.feed_type === 'clip'
    if (wantsClip) {
      if (clipFeed && selectedFeed !== clipFeed.id) {
        setSelectedFeed(clipFeed.id)
        try { sessionStorage.setItem('selectedFeed', JSON.stringify(clipFeed.id)) } catch {}
      } else if (!clipFeed && selectedFeed !== null) {
        setSelectedFeed(null)
        try { sessionStorage.setItem('selectedFeed', 'null') } catch {}
      }
    } else {
      if (selectedIsClip) {
        setSelectedFeed(null)
        try { sessionStorage.setItem('selectedFeed', 'null') } catch {}
      }
    }
  }, [feeds, wantsClip])

  useEffect(() => {
    // ClipPage component owns its own data fetching when in clipping
    // mode, so skip the regular /api/articles call to avoid a wasted
    // request and to keep the flicker out.
    if (isClippingMode) { restoredListRef.current = null; restoreScrollRef.current = null; return }
    if (grouped) {
      restoredListRef.current = null
      restoreScrollRef.current = null
      // Grouped mode fetches its own payload — single shot, no pagination.
      const generation = ++requestGenerationRef.current
      setGroupedLoading(true)
      getGroupedArticles({
        feed_id: selectedFeed || undefined,
        unread: unreadOnly || undefined,
        saved: savedOnly || undefined,
      })
        .then(data => { if(generation === requestGenerationRef.current) setGroupedData(data) })
        .catch(() => { if(generation === requestGenerationRef.current) setGroupedData(null) })
        .finally(() => { if(generation === requestGenerationRef.current) setGroupedLoading(false) })
      return
    }
    if (restoredListRef.current?.key !== listReturnKey) restoredListRef.current = takeListReturn(listReturnKey)
    const restored = restoredListRef.current
    if (restored) {
      requestGenerationRef.current += 1
      setArticles(restored.articles)
      setOffset(restored.offset)
      setHasMore(restored.hasMore)
      restoreScrollRef.current = restored.scrollY
      setLoading(false)
      setLoadingMore(false)
      setListError('')
      void loadArticles(0, true, restored.offset)
      return
    }
    setOffset(0)
    setFocusedArticleId(null)
    loadArticles(0, true)
  }, [selectedFeed, unreadOnly, savedOnly, isClippingMode, grouped, sortField, sortDir, tagFilter])

  useEffect(() => {
    if ((!sidebarOpen && !workspace) || isClippingMode) return
    getTagSidebar({
      feed_id: selectedFeed || undefined,
      unread: unreadOnly || undefined,
      saved: savedOnly || undefined,
    }).then(setTagSidebarData).catch(() => setTagSidebarData(null))
  }, [sidebarOpen, isClippingMode, selectedFeed, unreadOnly, savedOnly])

  useEffect(() => {
    const updateReadState = (event: Event) => {
      const { id, isRead } = (event as CustomEvent<{ id: number; isRead: boolean }>).detail
      const update = (rows: ArticleListItem[]) => rows.map(row => row.id === id ? { ...row, is_read: isRead } : row)
      setArticles(update)
      setSearchResults(rows => rows && update(rows))
    }
    window.addEventListener('article-read-changed', updateReadState)
    return () => window.removeEventListener('article-read-changed', updateReadState)
  }, [])

  const loadFeeds = async () => {
    const data = await getFeeds()
    setFeeds(data || [])
    setFeedsLoaded(true)
    setSelectedFeed(current => {
      if (current == null || data?.some(feed => feed.id === current)) return current
      try { sessionStorage.setItem('selectedFeed', 'null') } catch {}
      return null
    })
  }

  const loadArticles = useCallback(async (off: number, reset: boolean, restoreThrough?: number, continuation?: ReadContinuation) => {
    const generation = reset
      ? ++requestGenerationRef.current
      : requestGenerationRef.current
    const viewGeneration = readViewRef.current.generation

    setListError('')
    if (reset) {
      pendingReadScrollRef.current = null
      setLoading(restoreThrough === undefined)
      setLoadingMore(false)
      setHasMore(false)
    } else {
      setLoadingMore(true)
    }

    try {
      const params = {
        feed_id: selectedFeed || undefined,
        unread: unreadOnly || undefined,
        saved: savedOnly || undefined,
        tag_id: tagFilter.kind === 'tag' ? tagFilter.id : undefined,
        untagged: tagFilter.kind === 'untagged' || undefined,
        limit: PAGE_SIZE,
        offset: off,
        sort: sortField,
        order: sortDir,
      }
      let data: ArticleListItem[] = []
      let lastOffset = off
      let lastPageLength = 0
      for (let cursor = off; ; cursor += PAGE_SIZE) {
        const page = await getArticles({ ...params, offset: cursor }) || []
        if (generation !== requestGenerationRef.current) return
        data.push(...page)
        lastOffset = cursor
        lastPageLength = page.length
        const exhausted = page.length < PAGE_SIZE
        const continuationFound = !continuation || findReadContinuation(data, continuation, exhausted) !== undefined
        if (exhausted || (cursor >= (restoreThrough ?? off) && continuationFound)) break
      }
      if (generation !== requestGenerationRef.current) return

      if (continuation) {
        const id = findReadContinuation(data, continuation, lastPageLength < PAGE_SIZE)
        if (id !== undefined) pendingReadScrollRef.current = {id, generation, viewGeneration}
      }
      if (reset) {
        setArticles(data)

      } else {
        setArticles(prev => [...prev, ...data])
      }
      setHasMore(lastPageLength === PAGE_SIZE)
      setOffset(lastOffset)
    } catch {
      if (generation !== requestGenerationRef.current) return
      failedPageRef.current = { offset: off, reset, restoreThrough }
      setListError(reset ? '文章加载失败，请检查网络后重试。' : '更多文章加载失败，请重试。')
      // Keep the current list in place. Reset requests already gated
      // pagination at start and only a later successful page zero reopens it.
    } finally {
      if (generation !== requestGenerationRef.current) return
      if (reset) setLoading(false)
      else setLoadingMore(false)
    }
  }, [selectedFeed, unreadOnly, savedOnly, sortField, sortDir, tagFilter])

  const loadMore = useCallback(async () => {
    if (!readMutationRef.current && !loadingMore && hasMore) {
      await loadArticles(offset + PAGE_SIZE, false)
    }
  }, [loadingMore, hasMore, offset, loadArticles])

  useInfiniteScrollTrigger({
    targetRef: loadMoreRef,
    getScrollRoot: workspace?.getListScrollElement,
    enabled: (workspace?.isListVisible ?? true) && hasMore
      && !loading
      && searchQuery.length === 0
      && !grouped
      && !isClippingMode,
    refreshKey: articles.length,
    activationKey: requestGenerationRef.current,
    rootMarginPx: 200,
    onLoadMore: loadMore,
  })

  useLayoutEffect(() => {
    const pending = pendingReadScrollRef.current
    if (!pending || loading) return
    pendingReadScrollRef.current = null
    if (pending.generation !== requestGenerationRef.current || pending.viewGeneration !== readViewRef.current.generation || searchQuery || grouped || isClippingMode) return
    scrollToReadContinuation(pending.id, listRootRef.current ?? document)
  }, [articles, loading, searchQuery, grouped, isClippingMode])

  useEffect(() => {
    let active = true
    const refresh = async () => {
      if (isClippingMode) return // Embedded ClipPage owns its list refresh.
      if (searchQuery) {
        const data = await searchArticles(searchQuery.trim(), 30)
        if (active) setSearchResults(data || [])
      } else if (grouped) {
        const generation = ++requestGenerationRef.current
        const data = await getGroupedArticles({feed_id:selectedFeed ?? undefined,unread:unreadOnly,saved:savedOnly})
        if (active && generation === requestGenerationRef.current) setGroupedData(data)
      } else {
        await loadArticles(0, true, offset)
      }
      if (active && (sidebarOpen || workspace)) {
        const data = await getTagSidebar({feed_id:selectedFeed ?? undefined,unread:unreadOnly,saved:savedOnly})
        if (active) setTagSidebarData(data)
      }
    }
    const onUndo = () => { void refresh().catch(() => toast.error('列表刷新失败，请刷新重试')) }
    window.addEventListener('read-state-refresh', onUndo)
    window.addEventListener('article-content-changed', onUndo)
    window.addEventListener('subscriptions-changed', onUndo)
    return () => {
      active = false
      window.removeEventListener('read-state-refresh', onUndo)
      window.removeEventListener('article-content-changed', onUndo)
      window.removeEventListener('subscriptions-changed', onUndo)
    }
  }, [isClippingMode, searchQuery, grouped, selectedFeed, unreadOnly, savedOnly, sidebarOpen, loadArticles, offset])

  const handleMarkRead = async (anchorId: number, direction: ReadDirection) => {
    if (readMutationRef.current || markingAllRead) return
    readMutationRef.current = true
    setMarkingRead(true)
    // Invalidate in-flight pagination before the server changes the result set.
    const generation = ++requestGenerationRef.current
    const viewGeneration = readViewRef.current.generation
    const continuation = direction === 'above'
      ? captureReadContinuation(articles, anchorId, unreadOnly, sessionReadIds)
      : undefined
    setLoadingMore(false)
    try {
      const result = await markReadRange({
        anchor_id: anchorId, direction, sort: sortField, order: sortDir,
        feed_id: searchQuery ? undefined : selectedFeed ?? undefined, unread: unreadOnly, saved: searchQuery ? false : savedOnly,
        tag_id: !searchQuery && tagFilter.kind === 'tag' ? tagFilter.id : undefined,
        untagged: !searchQuery && tagFilter.kind === 'untagged',
      })
      recordReadArticles(result.article_ids)
      showReadUndoToast(result)
      if (generation !== requestGenerationRef.current) return
      const changed = new Set(result.article_ids)
      setSessionReadIds(prev => new Set([...prev, ...changed]))
      if (searchQuery) {setSearchResults(prev => prev?.map(a => changed.has(a.id) ? {...a,is_read:true} : a) ?? null); return}
      if (grouped) {
        const data = await getGroupedArticles({feed_id:selectedFeed ?? undefined,unread:unreadOnly,saved:savedOnly})
        if (generation === requestGenerationRef.current) setGroupedData(data)
        return
      }
      setArticles(prev => prev.map(a => changed.has(a.id) ? { ...a, is_read: true } : a))
      // Refill the same number of pages; offsets must be recalculated after
      // removing unread rows or the next page could skip unread articles.
      const refreshGeneration = requestGenerationRef.current + 1
      await loadArticles(0, true, offset, viewGeneration === readViewRef.current.generation ? continuation : undefined)
      if (sidebarOpen && refreshGeneration === requestGenerationRef.current) {
        getTagSidebar({ feed_id: selectedFeed ?? undefined, unread: unreadOnly, saved: savedOnly })
          .then(data => { if (refreshGeneration === requestGenerationRef.current) setTagSidebarData(data) })
          .catch(() => {})
      }
    } catch {
      toast.error('标记已读失败，请重试')
      if (generation === requestGenerationRef.current && !grouped && !searchQuery) await loadArticles(0, true, offset)
    } finally {
      readMutationRef.current = false
      setMarkingRead(false)
    }
  }

  const handleMarkAllRead = async () => {
    if (readMutationRef.current || markingAllRead) return
    readMutationRef.current = true
    setMarkingAllRead(true)
    try {
      const source = isClippingMode
        ? clipSelection.kind === 'source' ? clipSelection.key
          : selectedFeed != null ? `feed:${selectedFeed}` : undefined
        : undefined
      const result = await markAllRead({
        feedId: selectedFeed, unread: unreadOnly, saved: savedOnly,
        tagIds: isClippingMode
          ? clipSelection.kind === 'tag' ? [clipSelection.id] : undefined
          : tagFilter.kind === 'tag' ? [tagFilter.id] : undefined,
        untagged: isClippingMode ? clipSelection.kind === 'untagged' : tagFilter.kind === 'untagged',
        source,
      })
      recordReadArticles(result.article_ids)
      showReadUndoToast(result)
      // Refill the currently selected list. A concurrent reading update can
      // make the server skip an article, so never blindly empty unread rows.
      window.dispatchEvent(new Event('read-state-refresh'))
    } catch {
      toast.error('标记已读失败，请重试')
    } finally {
      readMutationRef.current = false
      setMarkingAllRead(false)
    }
  }

  const loadBriefing = async () => {
    try {
      const digest = await getDailyDigest()
      setBriefingArticles(digest.articles || [])
    } catch {
      // The briefing is supplementary; leave the panel hidden on failure.
    }
  }

  const urlQuery = searchParams.get('q') || ''
  useEffect(() => { setSearchQuery(urlQuery) }, [urlQuery])
  useEffect(() => {
    let active = true
    if (!searchQuery.trim()) {
      setSearchResults(null)
      setSearching(false)
      return
    }
    setSearching(true)
    setSearchResults(null)
    searchTimeout.current = setTimeout(async () => {
      try {
        const results = await searchArticles(searchQuery.trim(), 30)
        if (active) setSearchResults(results || [])
      } catch {
        if (active) setSearchResults([])
      } finally {
        if (active) setSearching(false)
      }
    }, 400)
    return () => { active = false; if (searchTimeout.current) clearTimeout(searchTimeout.current) }
  }, [searchQuery])
  const handleSearchChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const q = e.target.value
    setSearchQuery(q)
    const next = new URLSearchParams(searchParams)
    if (q) next.set('q', q)
    else next.delete('q')
    setSearchParams(next, { replace: true })
  }

  // Keyboard navigation: j/k moves focus, o/Enter opens focused article
  useEffect(() => {
    const displayedArticles = searchQuery
      ? (searchResults || [])
      : articles.filter(a => !unreadOnly || !sessionReadIds.has(a.id) || a.id === workspace?.selectedArticleId)

    const handler = (e: KeyboardEvent) => {
      if (workspace && (!workspace.isListVisible || workspace.isReaderOpen || isClippingMode)) return
      const target = e.target instanceof Element ? e.target : null
      if (e.defaultPrevented || target?.closest('input,textarea,select,[contenteditable]:not([contenteditable="false"])')) return
      if (e.key === 'Enter' && target?.closest('a[href],button,summary,[role="button"],[role="link"],[role="menuitem"]')) return
      if (e.key === '/') {
        e.preventDefault()
        searchRef.current?.focus()
        return
      }
      if (e.key === 't' || e.key === 'T') {
        e.preventDefault()
        toggleSidebar()
        return
      }
      if (['j', 'ArrowDown', 'k', 'ArrowUp'].includes(e.key)) {
        e.preventDefault()
        // Rows can disappear from the unread list while the workspace stays
        // mounted. Resolve the cursor by identity against the current order.
        const current = displayedArticles.findIndex(article => article.id === focusedArticleId)
        const forward = e.key === 'j' || e.key === 'ArrowDown'
        const index = forward ? Math.min(current + 1, displayedArticles.length - 1) : Math.max(current - 1, 0)
        const article = displayedArticles[index]
        setFocusedArticleId(article?.id ?? null)
        if (article) setTimeout(() => {
          listRootRef.current?.querySelector(`[data-article-card][data-article-id="${article.id}"]`)
            ?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
        }, 0)
      } else if ((e.key === 'o' || e.key === 'Enter') && focusedArticleId !== null) {
        const article = displayedArticles.find(article => article.id === focusedArticleId)
        if (article) openArticle(article.id, article)
      }
    }
    window.addEventListener('keydown', handler)
    return () => window.removeEventListener('keydown', handler)
  }, [articles, searchResults, searchQuery, unreadOnly, sessionReadIds, focusedArticleId, toggleSidebar, workspace?.isListVisible, workspace?.isReaderOpen, workspace?.selectedArticleId, isClippingMode])

  const isRead = (article: ArticleListItem | Article) => article.is_read || sessionReadIds.has(article.id)

  const openArticle = (
    id: number,
    articlePreview?: ArticleListItem | Article,
  ) => {
    reportClick(id)
    if (searchQuery.trim()) {
      writeNav((searchResults || []).map(a => a.id), null)
      navigate(`/articles/${id}?q=${encodeURIComponent(searchQuery.trim())}`, {
        state: { from: articleEntryPath, articlePreview },
      })
      return
    }
    try {
      const ids = articles.map(a => a.id)
      const i = ids.indexOf(id)
      const start = Math.max(0, i - 50)
      const end = Math.min(ids.length, i + 51)
      // Only attach a load-more context when the clicked article actually
      // belongs to the paginated list and there's more to fetch. Grouped /
      // search / unknown ids fall through with no context so the article page
      // simply disables Next at the end of the saved window.
      const context: NavContext | null = i >= 0 && hasMore
        ? {
            kind: 'articles',
            params: {
              feed_id: selectedFeed || undefined,
              unread: unreadOnly || undefined,
              saved: savedOnly || undefined,
              tag_id: tagFilter.kind === 'tag' ? tagFilter.id : undefined,
              untagged: tagFilter.kind === 'untagged' || undefined,
              sort: sortField,
              order: sortDir,
            },
            nextOffset: offset + PAGE_SIZE,
            pageSize: PAGE_SIZE,
          }
        : null
      writeNav(ids.slice(start, end), context)
      sessionStorage.removeItem('articleListReturn')
      if (!grouped && !searchQuery) saveListReturn({ key: listReturnKey, articles, offset, hasMore, scrollY: listScrollPosition() })
      sessionStorage.setItem('articleListScroll', String(listScrollPosition()))
      sessionStorage.setItem('articleEntryPath', articleEntryPath)
    } catch {}
    navigate(`/articles/${id}`, {
      state: { from: articleEntryPath, articlePreview },
    })
  }

  const formatDate = (dateStr: string | null) => {
    return parsePublicationDate(dateStr)?.toLocaleDateString('zh-CN', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) ?? ''
  }

  const stripMarkdown = (text: string) =>
    text
      .replace(/[#*`_~>\[\]]/g, '')
      .replace(/\n+/g, ' ')
      .replace(/•\s*/g, '')
      .replace(/▸\s*/g, '')
      .replace(/\s{2,}/g, ' ')
      .trim()

  return (
    <div ref={listRootRef} className={workspace ? 'workspace-article-list' : undefined} style={{ display: 'flex', minHeight: workspace ? undefined : '100vh' }}>
      {workspace && !isClippingMode && <WorkspaceSidebar>
        <div className="workspace-source-list">
          <button type="button" className="saved-row" aria-pressed={selectedFeed === null && !savedOnly} onClick={() => { setSavedOnly(false); handleFeedSelect(null) }}>全部文章</button>
          <button type="button" className="saved-row" aria-pressed={savedOnly} onClick={() => { setUnreadOnly(false); handleFeedSelect(null, true) }}>已保存</button>
          <h3 className="saved-section-title">订阅来源</h3>
          {feeds.filter(feed => feed.feed_type !== 'clip').map(feed => <button key={feed.id} type="button" className="saved-row" aria-pressed={selectedFeed === feed.id} onClick={() => handleFeedSelect(feed.id)}>
            <span className="saved-row-label">{feed.title || feed.url}</span><span className="saved-row-count">{feed.unread_count || ''}</span>
          </button>)}
          <Link className="workspace-manage-link" to="/feeds">添加和管理订阅</Link>
          {tagSidebarData && <details><summary>文章标签</summary><TagSidebar data={tagSidebarData} selection={tagFilter} onSelect={selectTag} /></details>}
        </div>
      </WorkspaceSidebar>}
      {!workspace && sidebarOpen && !isClippingMode && tagSidebarData && (
        <TagSidebar data={tagSidebarData} selection={tagFilter} onSelect={selectTag} />
      )}
      <div style={{ flex: 1, minWidth: 0 }}>
      <div
        data-testid="article-list-header"
        className={`article-list-header mb-2${compactToolbar ? ' article-list-header--compact' : ''}`}
      >
        <div className="article-list-heading">
          {!workspace && !isClippingMode && <SidebarToggleButton open={sidebarOpen} onToggle={toggleSidebar} />}
          <h2 style={{ margin: 0 }}>{isClippingMode ? '网摘' : workspace ? '文章' : '文章列表'}</h2>
        </div>
        {(() => {
          const searchEl = !isClippingMode && (
            <input
              ref={searchRef}
              type="search"
              placeholder="搜索文章... ( / 聚焦)"
              value={searchQuery}
              onChange={handleSearchChange}
              className="toolbar-control"
              style={{ width: compactToolbar ? '100%' : 200 }}
            />
          )
          const feedSelectEl = (
            <FeedPicker
              feeds={feeds}
              selectedFeed={selectedFeed}
              disabled={!!searchQuery}
              compact={compactToolbar}
              onSelect={handleFeedSelect}
            />
          )
          const sortEl = !searchQuery && !grouped && (() => {
            const pick = (field: ArticleSort) => {
              resetWorkspaceSelection()
              if (field === sortField) {
                const next: ArticleOrder = sortDir === 'desc' ? 'asc' : 'desc'
                setSortDir(next)
              } else {
                setSortField(field)
              }
            }
            const arrow = sortDir === 'asc' ? '↑' : '↓'
            const btn = (field: ArticleSort, label: string) => {
              const active = sortField === field
              return (
                <button
                  type="button"
                  className={active ? '' : 'btn-ghost'}
                  onClick={() => pick(field)}
                  style={{ padding: '4px 8px', minWidth: 0 }}
                  title={
                    active
                      ? '再点切换升序/降序'
                      : `点击按${label}排序`
                  }
                >
                  {label}{active ? ` ${arrow}` : ''}
                </button>
              )
            }
            return (
              <div style={{ display: 'inline-flex', gap: 4 }}>
                {btn('published', '发布')}
                {btn('captured', '抓取')}
              </div>
            )
          })()
          const groupEl = !isClippingMode && !searchQuery && tagFilter.kind === 'all' && (
            <button
              type="button"
              className={grouped ? '' : 'btn-ghost'}
              onClick={() => {
                resetWorkspaceSelection()
                const next = !grouped
                setGrouped(next)
              }}
              title={grouped ? '回到列表视图' : '按主题分组查看'}
            >
              <UiIcon name="book" /> 分组
            </button>
          )
          const unreadEl = (
            <label className="toolbar-checkbox">
              <input
                type="checkbox"
                checked={unreadOnly}
                onChange={e => {
                  resetWorkspaceSelection()
                  setUnreadOnly(e.target.checked)
                  if (e.target.checked) setSavedOnly(false)
                }}
                disabled={!!searchQuery}
              />
              仅未读
            </label>
          )
          const savedEl = (
            <label className="toolbar-checkbox">
              <input
                type="checkbox"
                checked={savedOnly}
                onChange={e => {
                  resetWorkspaceSelection()
                  setSavedOnly(e.target.checked)
                  if (e.target.checked) setUnreadOnly(false)
                }}
                disabled={!!searchQuery}
              />
              已保存
            </label>
          )
          const markAllReadEl = !searchQuery && (isClippingMode
            ? clipListState.feedId === selectedFeed && !clipListState.loading && clipListState.count > 0
            : articles.length > 0) && (
            <button
              className="btn-ghost"
              onClick={handleMarkAllRead}
              disabled={markingAllRead}
            >
              {markingAllRead ? '处理中...' : '全部已读'}
            </button>
          )
          // On phone, the overflow only renders when there's at least one
          // hidden control. Tag-filtered / search-active states naturally
          // shed sort and 分组, so the menu can be skipped.
          const hasOverflow = !!(searchEl || feedSelectEl || sortEl || groupEl)
          return (
            <div
              data-testid="article-list-toolbar"
              className={`article-list-toolbar${compactToolbar ? ' article-list-toolbar--compact' : ''}`}
            >
              {(!compactToolbar || workspace) && searchEl}
              {!compactToolbar && feedSelectEl}
              {unreadEl}
              {savedEl}
              {!compactToolbar && sortEl}
              {!compactToolbar && groupEl}
              {markAllReadEl}
              {compactToolbar && hasOverflow && (
                <OverflowMenu title="列表选项">
                  {!workspace && searchEl}
                  {feedSelectEl}
                  {sortEl}
                  {groupEl}
                </OverflowMenu>
              )}
            </div>
          )
        })()}
      </div>

      {wantsClip && !searchQuery && feedsLoaded && !feeds.find(f => f.feed_type === 'clip') && clipEmptyState}

      {isClippingMode && selectedFeed != null && (
        <ClipPage
          emptyState={!searchQuery ? clipEmptyState : undefined}
          onListStateChange={setClipListState}
          restrictToFeedId={selectedFeed}
          entryPath={articleEntryPath}
          sidebarOpen={true}
          sortField={sortField}
          sortDir={sortDir}
          unreadOnly={unreadOnly}
          savedOnly={savedOnly}
          onSelectionChange={setClipSelection}
        />
      )}

      {showLegacyBriefing && !isClippingMode && briefingArticles.length > 0 && !searchQuery && !grouped && (
        <div className="rec-panel">
          <button
            type="button"
            className="rec-panel-header"
            aria-expanded={showBriefing}
            title={showBriefing ? '收起' : '展开'}
            onClick={() => {
              const next = !showBriefing
              setShowBriefing(next)
              try { localStorage.setItem('showBriefing', String(next)) } catch {}
            }}
          >
            <span aria-hidden className="rec-panel-arrow">
              <UiIcon name={showBriefing ? "chevronDown" : "chevronRight"} size={14} />
            </span>
            <h3 className="rec-panel-title">简报</h3>
            <span className="text-muted text-sm" style={{ fontWeight: 'normal' }}>({briefingArticles.length})</span>
          </button>
          {showBriefing && briefingArticles.map(article => {
            const read = isRead(article)
            return (
              <div
                key={article.id}
                className="rec-row"
                role="link"
                tabIndex={0}
                onClick={() => openArticle(article.id, article)}
                onKeyDown={(event) => {
                  if (event.key === 'Enter' || event.key === ' ') {
                    event.preventDefault()
                    openArticle(article.id, article)
                  }
                }}
                style={{ cursor: 'pointer', opacity: read ? 0.6 : 1 }}
              >
                <div style={{ display: 'flex', alignItems: 'flex-start', gap: 8 }}>
                  {!read && (
                    <span
                      aria-label="未读"
                      style={{ width: 8, height: 8, borderRadius: '50%', background: 'var(--accent)', flexShrink: 0, marginTop: 6 }}
                    />
                  )}
                  <div style={{ flex: 1 }}>
                    <div className={read ? 'text-muted' : 'text-bold'} style={{ display: 'flex', alignItems: 'center' }}>
                      <MediaIndicator article={article} onPlay={player.playArticle} />
                      <span>{article.title}</span>
                    </div>
                    <div className="flex gap-2 mt-1">
                      <span className="text-muted text-sm">{formatDate(article.published_at)}</span>
                      {(article.source || article.feed_title) && (
                        <ArticleSourceLink
                          article={article}
                          label={article.feed_title}
                          search={sourceSearch}
                          className="text-sm"
                          style={{ padding: '1px 6px', background: 'var(--accent-soft)', borderRadius: 4, color: 'var(--accent)' }}
                          onNavigate={handleSourceFilter}
                        />
                      )}
                    </div>
                  </div>
                </div>
              </div>
            )
          })}
        </div>
      )}

      {/* Search results */}
      {!isClippingMode && searchQuery && (
        searching ? (
          <div className="card text-muted text-sm">搜索中...</div>
        ) : searchResults !== null ? (
          searchResults.length === 0 ? (
            <div className="card text-muted">未找到相关文章</div>
          ) : (
            <>
              <div className="text-muted text-sm mb-1" style={{ padding: '0 4px' }}>找到 {searchResults.length} 篇文章</div>
              {searchResults.map((article, idx) => (
                <ArticleReadSurface key={article.id} onMarkRead={() => { void handleMarkRead(article.id, 'single') }} allowRange={false} disabled={markingRead || markingAllRead}>
                <SearchArticleRow
                  key={article.id}
                  article={article}
                  isRead={isRead(article)}
                  isFocused={focusedArticleId === article.id}
                  idx={idx}
                  onPlay={player.playArticle}
                  formatDate={formatDate}
                  stripMarkdown={stripMarkdown}
                  searchQuery={searchQuery}
                  onOpen={openArticle}
                  onFocus={() => setFocusedArticleId(article.id)}
                  sourceSearch={sourceSearch}
                  onSourceFilter={handleSourceFilter}
                />
                </ArticleReadSurface>
              ))}
            </>
          )
        ) : null
      )}

      {!isClippingMode && !searchQuery && grouped && tagFilter.kind === 'all' ? (
        groupedLoading ? (
          <div className="card">Loading...</div>
        ) : groupedData ? (
          <GroupedArticleView
            data={groupedData}
            onMarkRead={id => { void handleMarkRead(id, 'single') }}
            readBusy={markingRead || markingAllRead}
            isRead={isRead}
            formatDate={formatDate}
            stripMarkdown={stripMarkdown}
            onOpen={openArticle}
            onPlay={player.playArticle}
            sourceSearch={sourceSearch}
            onSourceFilter={handleSourceFilter}
          />
        ) : (
          <div className="card text-muted">加载失败</div>
        )
      ) : !isClippingMode && !searchQuery && loading && articles.length === 0 ? (
        <ArticleListSkeleton rows={8} />
      ) : !isClippingMode && !searchQuery && listError && articles.length === 0 ? (
        <div className="card" role="alert">{listError} <button onClick={() => loadArticles(failedPageRef.current.offset, failedPageRef.current.reset, failedPageRef.current.restoreThrough)}>重试</button></div>
      ) : !isClippingMode && !searchQuery && articles.length === 0 && feeds.length === 0 ? (
        feedsLoaded ? <>
          <ZeroFeedOnboarding />
          <WorkspaceEmptyReader><StarterSamplePreview /></WorkspaceEmptyReader>
        </> : <ArticleListSkeleton rows={3} />
      ) : !isClippingMode && !searchQuery && articles.length === 0 ? (
        <div className="card text-muted">
          {unreadOnly ? '没有未读文章 🎉' : '暂无文章，订阅源正在抓取中...'}
        </div>
      ) : !isClippingMode && !searchQuery ? (() => {
        const filtered = articles.filter(a => !unreadOnly || !sessionReadIds.has(a.id) || a.id === workspace?.selectedArticleId)
        // Prefetch trigger sits PREFETCH_OFFSET items before the end so
        // the next page starts loading while the user still has reading
        // left. Falls back to position 0 when the list is shorter than
        // the offset, ensuring the observer attaches to *some* card and
        // the bottom-of-list visual indicator is purely informational.
        const prefetchIdx = hasMore && filtered.length > 0
          ? Math.max(0, filtered.length - PREFETCH_OFFSET)
          : -1
        return (
        <>
          {filtered.map((article, idx) => (
            <ArticleCard
              key={article.id}
              article={article}
              manualTags={article.manual_tags || []}
              isRead={isRead(article)}
              isFocused={focusedArticleId === article.id}
              idx={idx}
              prefetchRef={idx === prefetchIdx ? loadMoreRef : undefined}
              onPlay={player.playArticle}
              formatDate={formatDate}
              stripMarkdown={stripMarkdown}
              onOpen={openArticle}
              onFocus={() => setFocusedArticleId(article.id)}
              onPrefetch={promoteArticlePrefetch}
              observeRef={registerArticlePrefetchCard}
              onMarkRead={direction => { void handleMarkRead(article.id, direction) }}
              readBusy={markingRead || markingAllRead}
              dateField={sortField === 'captured' ? 'captured' : 'published'}
              sourceSearch={sourceSearch}
              onSourceFilter={handleSourceFilter}
            />
          ))}
          {listError && <div className="card" role="alert">{listError} <button onClick={() => loadArticles(failedPageRef.current.offset, failedPageRef.current.reset, failedPageRef.current.restoreThrough)}>重试</button></div>}
          {hasMore && !listError ? (
            <div style={{ textAlign: 'center', padding: '12px' }}>
              {loadingMore ? (
                <span style={{ color: 'var(--fg-muted)', fontSize: 13 }}>加载中...</span>
              ) : (
                <button
                  type="button"
                  onClick={loadMore}
                  className="secondary"
                  style={{ fontSize: 13, padding: '6px 16px' }}
                >
                  加载更多
                </button>
              )}
            </div>
          ) : articles.length > 0 && !listError ? (
            <div style={{ textAlign: 'center', padding: '16px', color: 'var(--fg-muted)', fontSize: 13 }}>
              — 已加载全部文章 —
            </div>
          ) : null}
        </>
        )
      })() : null}
      </div>
      {!workspace && <BackToTopButton />}
    </div>
  )
}
