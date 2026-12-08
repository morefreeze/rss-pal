import { StrictMode } from 'react'
import { saveListReturn } from '../src/utils/articleListReturn'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Link, MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ArticleListPage from '../src/pages/ArticleListPage'
import Toaster from '../src/components/Toaster'
import type { Article, ArticleListItem, Feed } from '../src/api/client'

const apiMocks = vi.hoisted(() => ({
  dislikeArticle: vi.fn(),
  getArticles: vi.fn(),
  getClip: vi.fn(),
  listTags: vi.fn(),
  getDailyDigest: vi.fn(),
  getFeeds: vi.fn(),
  getGroupedArticles: vi.fn(),
  getRecommended: vi.fn(),
  getTagSidebar: vi.fn(),
  likeArticle: vi.fn(),
  markAllRead: vi.fn(),
  markReadRange: vi.fn(),
  undoMarkRead: vi.fn(),
  postEvent: vi.fn(async () => undefined),
  searchArticles: vi.fn(),
}))

vi.mock('../src/api/client', () => apiMocks)

const detailCacheMocks = vi.hoisted(() => ({
  prefetchArticleDetail: vi.fn(async () => undefined),
  invalidateArticleDetail: vi.fn(),
}))

vi.mock('../src/api/articleDetailCache', () => detailCacheMocks)

const breakpointMock = vi.hoisted(() => ({
  current: 'desktop' as 'phone' | 'tablet' | 'desktop',
}))

vi.mock('../src/components/ArticleCard', () => ({
  default: ({
    article,
    prefetchRef,
    onOpen,
    onPrefetch,
    onMarkRead,
  }: {
    article: ArticleListItem
    prefetchRef?: React.RefObject<HTMLDivElement>
    onOpen: (id: number, preview: ArticleListItem) => void
    onPrefetch?: (id: number) => void
    onMarkRead?: (direction: 'single' | 'above' | 'below') => void
  }) => (
    <div
      ref={prefetchRef}
      data-testid={`article-${article.id}`}
      data-article-id={article.id}
      onMouseEnter={() => onPrefetch?.(article.id)}
      onClick={() => onOpen(article.id, article)}
    >
      {article.title}
      {onMarkRead && <>
        <button aria-label={`read-below-${article.id}`} onClick={e=>{e.stopPropagation();onMarkRead('below')}}>Read below</button>
        <button aria-label={`read-above-${article.id}`} onClick={e=>{e.stopPropagation();onMarkRead('above')}}>Read above</button>
      </>}
    </div>
  ),
}))

vi.mock('../src/player/PlayerContext', () => ({
  usePlayer: () => ({ playArticle: vi.fn() }),
}))

vi.mock('../src/hooks/useBreakpoint', () => ({
  useBreakpoint: () => breakpointMock.current,
}))

class TestIntersectionObserver implements IntersectionObserver {
  readonly root: Element | Document | null = null
  readonly rootMargin = '0px'
  readonly thresholds = [0]
  observe: IntersectionObserver['observe'] = vi.fn()
  unobserve: IntersectionObserver['unobserve'] = vi.fn()
  disconnect: IntersectionObserver['disconnect'] = vi.fn()
  takeRecords: IntersectionObserver['takeRecords'] = vi.fn(() => [])
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}

function makeArticles(startId: number): ArticleListItem[] {
  return Array.from({ length: 20 }, (_, index) => ({
    id: startId + index,
    feed_id: 1,
    title: `Article ${startId + index}`,
    url: `https://example.com/${startId + index}`,
    published_at: '2026-07-27T00:00:00Z',
    summary_brief: '',
    fetched_at: '2026-07-27T00:00:00Z',
    manual_tags: [],
  }))
}

function makeBriefingArticle(id: number, title: string, read = false): Article {
  return {
    id,
    feed_id: 1,
    feed_title: 'Briefing Feed',
    title,
    url: `https://example.com/${id}`,
    content: '',
    published_at: '2026-08-25T00:00:00Z',
    summary_brief: '',
    summary_detailed: '',
    fetched_at: '2026-08-25T00:00:00Z',
    is_read: read,
    manual_tags: [],
  }
}

function makeFeed(id: number, title: string, url: string, unreadCount = 0, feedType = 'rss'): Feed {
  return {
    id,
    url,
    title,
    last_fetched_at: null,
    fetch_interval_minutes: 60,
    is_active: true,
    owner_id: 1,
    feed_type: feedType,
    created_at: '2026-07-27T00:00:00Z',
    article_count: 0,
    unread_count: unreadCount,
    expand_links: false,
  }
}

function ArticleLocationProbe() {
  const location = useLocation()
  const state = location.state as {
    articlePreview?: ArticleListItem
  } | null
  return (
    <output data-testid="route-preview">
      {state?.articlePreview?.id ?? 'missing'}
    </output>
  )
}

describe('ArticleListPage automatic pagination', () => {
  let animationFrames: Map<number, FrameRequestCallback>
  let nextFrameId: number
  let targetTop: number

  beforeEach(() => {
    animationFrames = new Map()
    nextFrameId = 1
    targetTop = 10_000
    sessionStorage.clear()
    localStorage.clear()
    vi.clearAllMocks()
    Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', { configurable: true, value: vi.fn() })
    breakpointMock.current = 'desktop'
    apiMocks.getFeeds.mockResolvedValue([])
    apiMocks.getClip.mockResolvedValue({ items: [], total: 0 })
    apiMocks.listTags.mockResolvedValue([])
    apiMocks.getDailyDigest.mockResolvedValue({
      requested_date: '2026-08-25',
      shown_date: '2026-08-25',
      pending: false,
      intro_text: '',
      articles: [],
      mode: 'cached',
    })
    apiMocks.getRecommended.mockResolvedValue([])
    vi.stubGlobal('IntersectionObserver', TestIntersectionObserver)
    vi.stubGlobal('requestAnimationFrame', vi.fn((callback: FrameRequestCallback) => {
      const frameId = nextFrameId++
      animationFrames.set(frameId, callback)
      return frameId
    }))
    vi.stubGlobal('cancelAnimationFrame', vi.fn((frameId: number) => {
      animationFrames.delete(frameId)
    }))
    vi.stubGlobal('innerHeight', 800)
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
      () => new DOMRect(0, targetTop, 100, 100),
    )
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('offers clipping tools when the user has no clip feed', async () => {
    apiMocks.getArticles.mockResolvedValue([])
    apiMocks.getFeeds.mockResolvedValue([])
    render(<MemoryRouter initialEntries={['/articles?view=clip']}><ArticleListPage /></MemoryRouter>)
    expect((await screen.findByRole('link', { name: '去配置收藏工具' })).getAttribute('href')).toBe('/settings#tools')
    expect(screen.getByRole('link', { name: '先去看看订阅文章' }).getAttribute('href')).toBe('/articles')
    expect(screen.queryByRole('button', { name: '全部已读' })).toBeNull()
  })

  it('shows filtered-empty when the embedded clip feed scope has no matches', async () => {
    apiMocks.getArticles.mockResolvedValue([])
    apiMocks.getFeeds.mockResolvedValue([{ id: 4, title: '网摘', feed_type: 'clip' }])
    render(<MemoryRouter initialEntries={['/articles?view=clip']}><ArticleListPage /></MemoryRouter>)
    expect(await screen.findByText('当前筛选条件下暂无网摘')).toBeTruthy()
    expect(screen.queryByRole('link', { name: '去配置收藏工具' })).toBeNull()
    expect(screen.queryByRole('button', { name: '全部已读' })).toBeNull()
  })

  it('keeps mark-all-read for a populated embedded clip list', async () => {
    apiMocks.getFeeds.mockResolvedValue([{ id: 4, title: '网摘', feed_type: 'clip' }])
    apiMocks.getClip.mockResolvedValue({ items: makeArticles(10), total: 20 })
    render(<MemoryRouter initialEntries={['/articles?view=clip']}><ArticleListPage /></MemoryRouter>)
    expect(await screen.findByRole('button', { name: '全部已读' })).toBeTruthy()
    expect(screen.queryByRole('link', { name: '去配置收藏工具' })).toBeNull()
  })

  it('hides mark-all-read for an empty normal list', async () => {
    apiMocks.getArticles.mockResolvedValue([])
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalled())
    expect(screen.queryByRole('button', { name: '全部已读' })).toBeNull()
  })

  it('restores the search URL, highlights context and carries q into detail', async () => {
    const user = userEvent.setup()
    apiMocks.getArticles.mockResolvedValue([])
    const result = {...makeArticles(42)[0], title: 'Needle title', search_snippet: 'context needle after'}
    apiMocks.searchArticles.mockResolvedValue([result])
    function Destination() { const location = useLocation(); return <output data-testid="destination">{location.pathname}{location.search}</output> }
    const { container } = render(<MemoryRouter initialEntries={['/articles?q=needle']}><Routes>
      <Route path="/articles" element={<ArticleListPage />} />
      <Route path="/articles/:id" element={<Destination />} />
    </Routes></MemoryRouter>)
    await waitFor(() => expect(apiMocks.searchArticles).toHaveBeenCalledWith('needle', 30))
    await screen.findByText('context', { exact: false })
    expect(container.querySelectorAll('mark').length).toBe(2)
    const link = screen.getByRole('link', { name: 'Needle title' })
    expect(link.getAttribute('href')).toBe('/articles/42?q=needle')
    link.focus()
    await user.keyboard('{Enter}')
    expect(screen.getByTestId('destination').textContent).toBe('/articles/42?q=needle')
  })
  it('opens the focused search result when a different result is highlighted by a shortcut', async () => {
    const user = userEvent.setup()
    apiMocks.getArticles.mockResolvedValue([])
    apiMocks.searchArticles.mockResolvedValue(makeArticles(42).slice(0, 2))
    render(<MemoryRouter initialEntries={['/articles?q=article']}><Routes>
      <Route path="/articles" element={<ArticleListPage />} />
      <Route path="/articles/:id" element={<ArticleLocationProbe />} />
    </Routes></MemoryRouter>)
    const secondResult = await screen.findByRole('link', { name: 'Article 43' })
    fireEvent.keyDown(document.body, { key: 'j' })
    secondResult.focus()
    await user.keyboard('{Enter}')
    expect(screen.getByTestId('route-preview').textContent).toBe('43')
  })
  it('discards results from a previous search after a newer query finishes', async () => {
    apiMocks.getArticles.mockResolvedValue([])
    const old = deferred<ArticleListItem[]>()
    apiMocks.searchArticles.mockImplementation((q: string) => q === 'old' ? old.promise : Promise.resolve([{...makeArticles(42)[0], title: 'New query result'}]))
    render(<MemoryRouter initialEntries={['/articles?q=old']}><ArticleListPage /></MemoryRouter>)
    await waitFor(() => expect(apiMocks.searchArticles).toHaveBeenCalledWith('old', 30))
    fireEvent.change(screen.getByRole('searchbox'), {target:{value:'new'}})
    await waitFor(() => expect(document.querySelector('.article-card-title')?.textContent).toBe('New query result'))
    await act(async () => old.resolve([{...makeArticles(1)[0],title:'Stale query result'}]))
    expect(screen.queryByText('Stale query result')).toBeNull()
  })
  it('remembers the next unread ID before above marking and scrolls after refreshed cards render', async () => {
    const before = makeArticles(1)
    before[10].is_read = true
    sessionStorage.setItem('readArticles', '[12]')
    const after = [...before.slice(0, 10), {...before[0], id: 999}, ...before.slice(10)]
    apiMocks.getArticles.mockResolvedValueOnce(before).mockResolvedValue(after)
    const pending = deferred<{count:number;article_ids:number[]}>()
    apiMocks.markReadRange.mockReturnValue(pending.promise)
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', {name:'read-above-10'}))
    expect(HTMLElement.prototype.scrollIntoView).not.toHaveBeenCalled()
    await act(async () => pending.resolve({count:10, article_ids:Array.from({length:10}, (_, i) => i + 1)}))
    await waitFor(() => expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalledTimes(1))
    expect(vi.mocked(HTMLElement.prototype.scrollIntoView).mock.instances[0]).toBe(screen.getByTestId('article-13'))
    expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalledWith({block:'start', behavior:'instant'})
  })

  it('loads a next unread beyond the loaded page in the current display order', async () => {
    const page2 = makeArticles(21)
    page2[0].is_read = true
    apiMocks.getArticles.mockImplementation(({offset}:{offset:number}) => Promise.resolve(offset === 0 ? makeArticles(1) : page2))
    apiMocks.markReadRange.mockResolvedValue({count:20, article_ids:makeArticles(1).map(a => a.id)})
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', {name:'read-above-20'}))
    await waitFor(() => expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalledTimes(1))
    expect(vi.mocked(HTMLElement.prototype.scrollIntoView).mock.instances[0]).toBe(screen.getByTestId('article-22'))
    expect(apiMocks.getArticles).toHaveBeenCalledWith(expect.objectContaining({offset:20}))
  })

  it('scrolls to the first remaining unread after unread-only pages compact', async () => {
    localStorage.setItem('unreadOnly','true')
    apiMocks.getArticles.mockResolvedValueOnce(makeArticles(1)).mockResolvedValue(makeArticles(21))
    apiMocks.markReadRange.mockResolvedValue({count:20, article_ids:makeArticles(1).map(a => a.id)})
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', {name:'read-above-20'}))
    await waitFor(() => expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalledTimes(1))
    expect(vi.mocked(HTMLElement.prototype.scrollIntoView).mock.instances[0]).toBe(screen.getByTestId('article-21'))
    expect(screen.queryByTestId('article-20')).toBeNull()
  })

  it('does not scroll when no later unread remains or the mark fails', async () => {
    apiMocks.getArticles.mockResolvedValue(makeArticles(1).slice(0,2))
    apiMocks.markReadRange.mockResolvedValueOnce({count:2, article_ids:[1,2]}).mockRejectedValueOnce(new Error('offline'))
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', {name:'read-above-2'}))
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalledTimes(2))
    expect(HTMLElement.prototype.scrollIntoView).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', {name:'read-above-1'}))
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalledTimes(3))
    expect(HTMLElement.prototype.scrollIntoView).not.toHaveBeenCalled()
  })

  it('does not scroll an above continuation after the active filter changes', async () => {
    const pending = deferred<{count:number;article_ids:number[]}>()
    apiMocks.getArticles.mockImplementation(({unread}:{unread?:boolean}) => Promise.resolve(unread ? makeArticles(50) : makeArticles(1)))
    apiMocks.markReadRange.mockReturnValue(pending.promise)
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', {name:'read-above-10'}))
    fireEvent.click(screen.getByRole('checkbox', {name:'仅未读'}))
    await screen.findByTestId('article-50')
    await act(async () => pending.resolve({count:10, article_ids:makeArticles(1).slice(0,10).map(a => a.id)}))
    expect(HTMLElement.prototype.scrollIntoView).not.toHaveBeenCalled()
  })

  it('cancels continuation scrolling when the filter changes during the list refresh', async () => {
    const pending = deferred<ArticleListItem[]>()
    apiMocks.getArticles.mockResolvedValueOnce(makeArticles(1)).mockReturnValueOnce(pending.promise).mockResolvedValue(makeArticles(50))
    apiMocks.markReadRange.mockResolvedValue({count:10, article_ids:makeArticles(1).slice(0,10).map(a => a.id)})
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', {name:'read-above-10'}))
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalledTimes(2))
    fireEvent.click(screen.getByRole('checkbox', {name:'仅未读'}))
    await screen.findByTestId('article-50')
    await act(async () => pending.resolve(makeArticles(1)))
    expect(HTMLElement.prototype.scrollIntoView).not.toHaveBeenCalled()
    expect(screen.queryByTestId('article-11')).toBeNull()
  })

  it('does not scroll for below actions even when later unread articles remain', async () => {
    apiMocks.getArticles.mockResolvedValue(makeArticles(1))
    apiMocks.markReadRange.mockResolvedValue({count:1, article_ids:[10]})
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', {name:'read-below-10'}))
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalledTimes(2))
    expect(HTMLElement.prototype.scrollIntoView).not.toHaveBeenCalled()
  })

  it('allows the normal list request to finish after entering and clearing search', async () => {
    const pending = deferred<ArticleListItem[]>()
    apiMocks.getArticles.mockReturnValue(pending.promise)
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalledTimes(1))
    const search = screen.getByRole('searchbox')
    fireEvent.change(search, {target:{value:'query'}})
    fireEvent.change(search, {target:{value:''}})
    await act(async () => pending.resolve(makeArticles(1)))
    expect(await screen.findByTestId('article-1')).toBeTruthy()
    expect(HTMLElement.prototype.scrollIntoView).not.toHaveBeenCalled()
  })

  it('refreshes compacted unread pages without scrolling after search changes during marking', async () => {
    localStorage.setItem('unreadOnly','true')
    const pending = deferred<{count:number;article_ids:number[]}>()
    apiMocks.getArticles.mockResolvedValueOnce(makeArticles(1)).mockResolvedValue(makeArticles(21))
    apiMocks.markReadRange.mockReturnValue(pending.promise)
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', {name:'read-above-20'}))
    const search = screen.getByRole('searchbox')
    fireEvent.change(search, {target:{value:'query'}})
    await act(async () => pending.resolve({count:20, article_ids:makeArticles(1).map(a => a.id)}))
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalledTimes(2))
    fireEvent.change(search, {target:{value:''}})
    expect(await screen.findByTestId('article-21')).toBeTruthy()
    expect(HTMLElement.prototype.scrollIntoView).not.toHaveBeenCalled()
  })

  it('marks an inclusive range with server filters, refreshes pages, and records unloaded changed IDs', async () => {
    localStorage.setItem('unreadOnly', 'true')
    localStorage.setItem('savedOnly', 'true')
    localStorage.setItem('articlesSortField', 'captured')
    localStorage.setItem('articlesSortDir', 'asc')
    localStorage.setItem('articleTagFilter', JSON.stringify({kind:'tag',id:8}))
    sessionStorage.setItem('selectedFeed', '4')
    apiMocks.getFeeds.mockResolvedValue([makeFeed(4, 'Filtered feed', 'https://filtered.example/feed')])
    apiMocks.getArticles.mockResolvedValueOnce(makeArticles(1).map(article => ({ ...article, feed_id: 4 })))
      .mockResolvedValue(makeArticles(50).map(article => ({ ...article, feed_id: 4 })))
    apiMocks.markReadRange.mockResolvedValue({count:3,article_ids:[10,11,200]})
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button',{name:'read-below-10'}))
    await waitFor(()=>expect(apiMocks.markReadRange).toHaveBeenCalledWith({anchor_id:10,direction:'below',sort:'captured',order:'asc',feed_id:4,unread:true,saved:true,tag_id:8,untagged:false}))
    expect(await screen.findByTestId('article-50')).toBeTruthy()
    expect(apiMocks.getArticles).toHaveBeenCalledTimes(2)
    expect(JSON.parse(sessionStorage.getItem('readArticles')!)).toEqual([10,11,200])
    expect(detailCacheMocks.invalidateArticleDetail).toHaveBeenCalledWith(200)
  })

  it('does not overwrite a newer filter response when a range mutation finishes', async () => {
    const pending = deferred<{count:number;article_ids:number[]}>()
    apiMocks.getArticles.mockImplementation(({unread}:{unread?:boolean})=>Promise.resolve(unread?makeArticles(50):makeArticles(1)))
    apiMocks.markReadRange.mockReturnValue(pending.promise)
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button',{name:'read-below-10'}))
    fireEvent.click(screen.getByRole('checkbox',{name:'仅未读'}))
    expect(await screen.findByTestId('article-50')).toBeTruthy()
    const requests=apiMocks.getArticles.mock.calls.length
    await act(async()=>pending.resolve({count:1,article_ids:[10]}))
    expect(apiMocks.getArticles).toHaveBeenCalledTimes(requests)
    expect(screen.queryByTestId('article-1')).toBeNull()
    expect(screen.getByTestId('article-50')).toBeTruthy()
  })

  it('ignores a grouped mutation refresh after switching filters', async () => {
    localStorage.setItem('articlesGrouped','true')
    const groups = (id:number) => ({groups:[{topic:'ai_eng',total_count:1,articles:[makeBriefingArticle(id, `Group ${id}`)]}],unclassified:{topic:'',total_count:0,articles:[]}})
    const oldRefresh = deferred<ReturnType<typeof groups>>()
    apiMocks.getGroupedArticles.mockResolvedValueOnce(groups(1)).mockReturnValueOnce(oldRefresh.promise).mockResolvedValue(groups(50))
    apiMocks.markReadRange.mockResolvedValue({count:1,article_ids:[1]})
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button',{name:'read-below-1'}))
    await waitFor(()=>expect(apiMocks.getGroupedArticles).toHaveBeenCalledTimes(2))
    fireEvent.click(screen.getByRole('checkbox',{name:'仅未读'}))
    expect(await screen.findByTestId('article-50')).toBeTruthy()
    await act(async()=>oldRefresh.resolve(groups(10)))
    expect(screen.queryByTestId('article-10')).toBeNull()
    expect(screen.getByTestId('article-50')).toBeTruthy()
  })

  it('offers undo for all-read and refreshes the currently selected filter', async () => {
    apiMocks.getArticles.mockImplementation(({unread}:{unread?:boolean})=>Promise.resolve(unread?makeArticles(101):makeArticles(1)))
    apiMocks.markAllRead.mockResolvedValue({count:50,article_ids:[1,2,100],undo_token:'undo-all'})
    apiMocks.undoMarkRead.mockResolvedValue({count:3,article_ids:[1,2,100]})
    render(<MemoryRouter><Toaster/><ArticleListPage /></MemoryRouter>)
    await screen.findByTestId('article-1')
    fireEvent.click(screen.getByRole('button',{name:'全部已读'}))
    expect(await screen.findByRole('button',{name:'撤销'})).toBeTruthy()
    fireEvent.click(screen.getByRole('checkbox',{name:'仅未读'}))
    await screen.findByTestId('article-101')
    const count = apiMocks.getArticles.mock.calls.length
    fireEvent.click(screen.getByRole('button',{name:'撤销'}))
    await waitFor(()=>expect(apiMocks.undoMarkRead).toHaveBeenCalledWith('undo-all'))
    await waitFor(()=>expect(apiMocks.getArticles.mock.calls.length).toBeGreaterThan(count))
    expect(apiMocks.getArticles.mock.calls.at(-1)![0]).toEqual(expect.objectContaining({unread:true,offset:0}))
    expect(JSON.parse(sessionStorage.getItem('readArticles')!)).toEqual([])
  })

  it('keeps an unread anchor visible when concurrent progress caused the server to skip it', async () => {
    localStorage.setItem('unreadOnly','true')
    apiMocks.getArticles.mockResolvedValue(makeArticles(1))
    apiMocks.markReadRange.mockResolvedValue({count:0,article_ids:[],undo_token:''})
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button',{name:'read-below-1'}))
    await waitFor(()=>expect(apiMocks.getArticles).toHaveBeenCalledTimes(2))
    expect(screen.getByTestId('article-1')).toBeTruthy()
    expect(JSON.parse(sessionStorage.getItem('readArticles')!)).toEqual([])
  })

  it('keeps a deep return snapshot across StrictMode effects and revalidates every loaded page', async () => {
    const pages = [...makeArticles(1), ...makeArticles(21), ...makeArticles(41)]
    const key = JSON.stringify([null, false, false, 'published', 'desc', { kind: 'all' }, '/articles'])
    saveListReturn({ key, articles: pages, offset: 40, hasMore: true, scrollY: 3200 })
    sessionStorage.setItem('articleListScroll', '3200')
    const pendingFirst = deferred<ArticleListItem[]>()
    apiMocks.getArticles.mockImplementation(({ offset }: { offset: number }) => {
      if (offset === 0) return pendingFirst.promise
      return Promise.resolve(offset === 20 ? makeArticles(21) : makeArticles(41))
    })
    render(<StrictMode><MemoryRouter><ArticleListPage /></MemoryRouter></StrictMode>)
    expect(await screen.findByTestId('article-60')).toBeTruthy()
    await act(async () => { pendingFirst.resolve(makeArticles(1).filter(a => a.id !== 1).concat(makeArticles(21).slice(0, 1))) })
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalledWith(expect.objectContaining({ offset: 40 })))
    expect(screen.queryByTestId('article-1')).toBeNull()
    expect(screen.getByTestId('article-60')).toBeTruthy()
  })

  const flushAnimationFrames = () => {
    const queuedFrames = Array.from(animationFrames.values())
    animationFrames.clear()
    queuedFrames.forEach((callback) => callback(performance.now()))
  }

  const flushPromiseChain = async () => {
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
    await Promise.resolve()
  }

  it.each([
    ['published', 'desc'], ['published', 'asc'],
    ['captured', 'desc'], ['captured', 'asc'],
  ])('keeps %s %s sorting after a fresh app session', async (sort, order) => {
    apiMocks.getArticles.mockResolvedValue([])
    const mount = () => render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    const first = mount()
    await screen.findByRole('button', { name: /发布\s*↓/ })
    if (sort === 'captured') fireEvent.click(screen.getByRole('button', { name: '抓取' }))
    if (order === 'asc') fireEvent.click(screen.getByRole('button', { name: sort === 'captured' ? /抓取\s*↓/ : /发布\s*↓/ }))
    first.unmount()
    sessionStorage.clear()
    apiMocks.getArticles.mockClear()
    mount()
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalled())
    expect(apiMocks.getArticles.mock.calls[0][0]).toEqual(expect.objectContaining({ sort, order }))
  })

  it.each(['articlesSortField', 'articlesSort'])('migrates legacy %s sorting to persistent storage', async (key) => {
    sessionStorage.setItem(key, 'captured')
    sessionStorage.setItem('articlesSortDir', 'asc')
    apiMocks.getArticles.mockResolvedValue([])
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    await screen.findByRole('button', { name: /抓取\s*↑/ })
    expect(localStorage.getItem('articlesSortField')).toBe('captured')
    expect(localStorage.getItem('articlesSortDir')).toBe('asc')
  })

  it('prefers persistent sorting over stale session preferences', async () => {
    localStorage.setItem('articlesSortField', 'captured')
    localStorage.setItem('articlesSortDir', 'asc')
    sessionStorage.setItem('articlesSortField', 'published')
    sessionStorage.setItem('articlesSortDir', 'desc')
    apiMocks.getArticles.mockResolvedValue([])
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    await screen.findByRole('button', { name: /抓取\s*↑/ })
    expect(apiMocks.getArticles.mock.calls[0][0]).toEqual(expect.objectContaining({ sort: 'captured', order: 'asc' }))
  })

  it('uses safe defaults for invalid persistent sorting', async () => {
    localStorage.setItem('articlesSortField', 'invalid')
    localStorage.setItem('articlesSortDir', 'invalid')
    apiMocks.getArticles.mockResolvedValue([])
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalled())
    expect(apiMocks.getArticles.mock.calls[0][0]).toEqual(expect.objectContaining({ sort: 'published', order: 'desc' }))
  })

  it('keeps sorting usable when browser storage is unavailable', async () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('blocked') })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('blocked') })
    apiMocks.getArticles.mockResolvedValue([])
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: '抓取' }))
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenLastCalledWith(expect.objectContaining({ sort: 'captured', order: 'desc' })))
  })

  it.each(['仅未读', '已保存'])('remembers %s and its mutually exclusive checkbox across launches', async (label) => {
    apiMocks.getArticles.mockResolvedValue([])
    const mount = () => render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    const first = mount()
    const other = label === '仅未读' ? '已保存' : '仅未读'
    fireEvent.click(screen.getByLabelText(other))
    fireEvent.click(screen.getByLabelText(label))
    first.unmount()
    sessionStorage.clear()
    apiMocks.getArticles.mockClear()
    const second = mount()
    expect((screen.getByLabelText(label) as HTMLInputElement).checked).toBe(true)
    expect((screen.getByLabelText(other) as HTMLInputElement).checked).toBe(false)
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalled())
    expect(apiMocks.getArticles.mock.calls[0][0]).toEqual(expect.objectContaining({
      unread: label === '仅未读' ? true : undefined,
      saved: label === '已保存' ? true : undefined,
    }))
    fireEvent.click(screen.getByLabelText(label))
    second.unmount()
    sessionStorage.clear()
    mount()
    expect((screen.getByLabelText(label) as HTMLInputElement).checked).toBe(false)
  })

  it('remembers topic grouping across launches', async () => {
    apiMocks.getArticles.mockResolvedValue([])
    apiMocks.getGroupedArticles.mockResolvedValue({ groups: [], unclassified: { articles: [], total_count: 0 } })
    const first = render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(screen.getByRole('button', { name: /分组/ }))
    await waitFor(() => expect(apiMocks.getGroupedArticles).toHaveBeenCalled())
    first.unmount()
    sessionStorage.clear()
    apiMocks.getGroupedArticles.mockClear()
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    await waitFor(() => expect(apiMocks.getGroupedArticles).toHaveBeenCalled())
    expect(screen.getByRole('button', { name: /分组/ }).title).toBe('回到列表视图')
  })

  it.each([
    ['Tech', { kind: 'tag', id: 7 }, { tag_id: 7 }],
    ['无 tag', { kind: 'untagged' }, { untagged: true }],
  ])('remembers the %s category across launches', async (label, selection, params) => {
    localStorage.setItem('tagSidebarOpen', 'true')
    apiMocks.getTagSidebar.mockResolvedValue({ total_count: 5, untagged_count: 2, tags: [{ id: 7, name: 'Tech', article_count: 3 }] })
    apiMocks.getArticles.mockResolvedValue([])
    const first = render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: new RegExp(label) }))
    first.unmount()
    sessionStorage.clear()
    apiMocks.getArticles.mockClear()
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalled())
    expect(apiMocks.getArticles.mock.calls[0][0]).toEqual(expect.objectContaining(params))
    expect(JSON.parse(localStorage.getItem('articleTagFilter')!)).toEqual(selection)
  })

  it('migrates session filters and normalizes conflicting grouping and category', async () => {
    sessionStorage.setItem('unreadOnly', 'true')
    sessionStorage.setItem('savedOnly', 'false')
    sessionStorage.setItem('articlesGrouped', 'true')
    sessionStorage.setItem('articleTagFilter', JSON.stringify({ kind: 'tag', id: 7 }))
    apiMocks.getArticles.mockResolvedValue([])
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalled())
    expect(apiMocks.getArticles.mock.calls[0][0]).toEqual(expect.objectContaining({ unread: true, tag_id: 7 }))
    expect(localStorage.getItem('unreadOnly')).toBe('true')
    expect(localStorage.getItem('savedOnly')).toBe('false')
    expect(localStorage.getItem('articlesGrouped')).toBe('false')
    expect(JSON.parse(localStorage.getItem('articleTagFilter')!)).toEqual({ kind: 'tag', id: 7 })
  })

  it.each(['null', '{invalid', '{"kind":"tag","id":-1}', '{"kind":"unknown"}'])('ignores invalid category %s', async (raw) => {
    localStorage.setItem('articleTagFilter', raw)
    apiMocks.getArticles.mockResolvedValue([])
    render(<MemoryRouter><ArticleListPage /></MemoryRouter>)
    await waitFor(() => expect(apiMocks.getArticles).toHaveBeenCalled())
    expect(apiMocks.getArticles.mock.calls[0][0]).toEqual(expect.objectContaining({ tag_id: undefined, untagged: undefined }))
    expect(JSON.parse(localStorage.getItem('articleTagFilter')!)).toEqual({ kind: 'all' })
  })

  it('replaces recommendations with a collapsed daily briefing panel', async () => {
    apiMocks.getArticles.mockResolvedValue([])
    apiMocks.getDailyDigest.mockResolvedValue({
      requested_date: '2026-08-25',
      shown_date: '2026-08-25',
      pending: false,
      intro_text: '',
      articles: [makeBriefingArticle(101, 'Daily briefing article')],
      mode: 'cached',
    })

    render(
      <MemoryRouter initialEntries={['/articles']}>
        <ArticleListPage />
      </MemoryRouter>,
    )

    const header = await screen.findByRole('button', { name: /简报/ })
    expect(header.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText('Daily briefing article')).toBeNull()
    expect(screen.queryByText('为你推荐')).toBeNull()
    expect(apiMocks.getRecommended).not.toHaveBeenCalled()

    fireEvent.click(header)
    expect(await screen.findByRole('link', { name: /Daily briefing article/ })).toBeTruthy()
  })

  it('shows the briefing articles current server and session read state', async () => {
    sessionStorage.setItem('readArticles', JSON.stringify([103]))
    apiMocks.getArticles.mockResolvedValue([])
    apiMocks.getDailyDigest.mockResolvedValue({
      requested_date: '2026-08-25',
      shown_date: '2026-08-25',
      pending: false,
      intro_text: '',
      articles: [
        makeBriefingArticle(101, 'Unread briefing article', false),
        makeBriefingArticle(102, 'Server-read briefing article', true),
        makeBriefingArticle(103, 'Session-read briefing article', false),
      ],
      mode: 'cached',
    })

    render(
      <MemoryRouter initialEntries={['/articles']}>
        <ArticleListPage />
      </MemoryRouter>,
    )

    fireEvent.click(await screen.findByRole('button', { name: /简报/ }))
    const unread = await screen.findByRole('link', { name: /Unread briefing article/ })
    const serverRead = screen.getByRole('link', { name: /Server-read briefing article/ })
    const sessionRead = screen.getByRole('link', { name: /Session-read briefing article/ })

    expect(unread.style.opacity).toBe('1')
    expect(unread.querySelector('[aria-label="未读"]')).toBeTruthy()
    expect(serverRead.style.opacity).toBe('0.6')
    expect(serverRead.querySelector('[aria-label="未读"]')).toBeNull()
    expect(sessionRead.style.opacity).toBe('0.6')
    expect(sessionRead.querySelector('[aria-label="未读"]')).toBeNull()
  })

  it('promotes an interacted article into the detail prefetch queue', async () => {
    apiMocks.getArticles.mockImplementation(({ offset }: { offset: number }) =>
      Promise.resolve(offset === 0 ? makeArticles(1) : []),
    )
    render(
      <MemoryRouter initialEntries={['/articles']}>
        <ArticleListPage />
      </MemoryRouter>,
    )
    const first = await screen.findByTestId('article-1')
    fireEvent.mouseEnter(first)
    expect(detailCacheMocks.prefetchArticleDetail).toHaveBeenCalledWith(1)
  })

  it('hands the selected list preview to the article route', async () => {
    apiMocks.getArticles.mockImplementation(({ offset }: { offset: number }) =>
      Promise.resolve(offset === 0 ? makeArticles(1) : []),
    )
    render(
      <MemoryRouter initialEntries={['/articles']}>
        <Routes>
          <Route path="/articles" element={<ArticleListPage />} />
          <Route path="/articles/:id" element={<ArticleLocationProbe />} />
        </Routes>
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByTestId('article-1'))
    expect((await screen.findByTestId('route-preview')).textContent).toBe('1')
  })

  it('filters feeds inside the open feed picker before selecting one', async () => {
    apiMocks.getFeeds.mockResolvedValue([
      makeFeed(1, 'Alpha Daily', 'https://alpha.example/feed.xml'),
      makeFeed(2, 'Beta Lab', 'https://beta.example/rss', 3),
      makeFeed(3, 'Gamma Notes', 'https://gamma.example/feed'),
    ])
    apiMocks.getArticles.mockResolvedValue([])

    render(
      <MemoryRouter initialEntries={['/articles']}>
        <ArticleListPage />
      </MemoryRouter>,
    )

    fireEvent.click(await screen.findByRole('button', { name: '订阅筛选：全部订阅' }))
    const feedSearch = screen.getByPlaceholderText('搜索订阅...')
    expect(screen.getByRole('option', { name: 'Beta Lab (3)' })).toBeTruthy()

    fireEvent.change(feedSearch, { target: { value: 'gamma' } })

    expect(screen.queryByRole('option', { name: 'Alpha Daily' })).toBeNull()
    fireEvent.click(screen.getByRole('option', { name: 'Gamma Notes' }))

    await waitFor(() => {
      expect(apiMocks.getArticles).toHaveBeenCalledWith(
        expect.objectContaining({ feed_id: 3, offset: 0 }),
      )
    })
    expect(sessionStorage.getItem('selectedFeed')).toBe('3')
    expect(screen.queryByPlaceholderText('搜索订阅...')).toBeNull()
  })

  it('syncs feed source links into the mounted list, leaving saved mode while preserving unread', async () => {
    sessionStorage.setItem('unreadOnly', 'true')
    sessionStorage.setItem('savedOnly', 'true')
    apiMocks.getFeeds.mockResolvedValue([
      makeFeed(3, 'Gamma Notes', 'https://gamma.example/feed'),
    ])
    apiMocks.getArticles.mockResolvedValue([])

    render(
      <MemoryRouter initialEntries={['/articles']}>
        <Routes>
          <Route path="/articles" element={(
            <>
              <Link to="/articles?feed_id=3">Gamma source</Link>
              <ArticleListPage />
            </>
          )} />
        </Routes>
      </MemoryRouter>,
    )

    await waitFor(() => {
      expect(apiMocks.getArticles).toHaveBeenCalledWith(
        expect.objectContaining({ offset: 0, saved: true, unread: true }),
      )
    })

    fireEvent.click(screen.getByRole('link', { name: 'Gamma source' }))

    await waitFor(() => {
      expect(apiMocks.getArticles).toHaveBeenCalledWith(
        expect.objectContaining({ feed_id: 3, offset: 0, saved: undefined, unread: true }),
      )
    })
    expect(sessionStorage.getItem('selectedFeed')).toBe('3')
  })

  it('keeps common filters visible and tucks secondary controls away on phone', async () => {
    breakpointMock.current = 'phone'
    apiMocks.getFeeds.mockResolvedValue([
      makeFeed(1, 'Alpha Daily', 'https://alpha.example/feed.xml'),
    ])
    apiMocks.getArticles.mockImplementation(({ offset }: { offset: number }) =>
      Promise.resolve(offset === 0 ? makeArticles(1) : []),
    )

    render(
      <MemoryRouter initialEntries={['/articles']}>
        <ArticleListPage />
      </MemoryRouter>,
    )

    expect(await screen.findByTestId('article-1')).toBeTruthy()
    const header = screen.getByTestId('article-list-header')
    const toolbar = screen.getByTestId('article-list-toolbar')

    expect(header.className).toContain('article-list-header--compact')
    expect(toolbar.className).toContain('article-list-toolbar--compact')
    expect(screen.getByLabelText('仅未读')).toBeTruthy()
    expect(screen.getByLabelText('已保存')).toBeTruthy()
    expect(screen.getByRole('button', { name: '全部已读' })).toBeTruthy()
    expect(screen.queryByPlaceholderText('搜索文章... ( / 聚焦)')).toBeNull()
    expect(screen.queryByRole('button', { name: '订阅筛选：全部订阅' })).toBeNull()
    expect(screen.queryByRole('button', { name: '发布' })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '列表选项' }))

    expect(screen.getByPlaceholderText('搜索文章... ( / 聚焦)')).toBeTruthy()
    expect(screen.getByRole('button', { name: '订阅筛选：全部订阅' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '发布 ↓' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '分组' })).toBeTruthy()
  })

  it('waits for reset page zero before rearming automatic page two', async () => {
    const pendingReset = deferred<ArticleListItem[]>()
    const initialArticles = makeArticles(1)
    const resetArticles = makeArticles(101)

    apiMocks.getArticles.mockImplementation((params: {
      offset: number
      unread?: boolean
    }) => {
      if (params.offset === 0 && params.unread) return pendingReset.promise
      if (params.offset === 0) return Promise.resolve(initialArticles)
      return Promise.resolve([])
    })

    render(
      <MemoryRouter initialEntries={['/articles']}>
        <ArticleListPage />
      </MemoryRouter>,
    )

    expect(await screen.findByTestId('article-1')).toBeTruthy()
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })

    targetTop = 900
    fireEvent.click(screen.getByLabelText('仅未读'))
    await waitFor(() => {
      expect(apiMocks.getArticles).toHaveBeenCalledWith(
        expect.objectContaining({ offset: 0, unread: true }),
      )
    })

    fireEvent.scroll(window)
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })

    expect(
      apiMocks.getArticles.mock.calls.filter(([params]) => params.offset === 20),
    ).toHaveLength(0)

    await act(async () => {
      pendingReset.resolve(resetArticles)
      await flushPromiseChain()
    })
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })

    expect(
      apiMocks.getArticles.mock.calls.filter(([params]) => params.offset === 20),
    ).toEqual([
      [expect.objectContaining({ offset: 20, unread: true })],
    ])
  })

  it('keeps pagination gated when reset page zero rejects', async () => {
    const pendingReset = deferred<ArticleListItem[]>()
    const initialArticles = makeArticles(1)

    apiMocks.getArticles.mockImplementation((params: {
      offset: number
      unread?: boolean
    }) => {
      if (params.offset === 0 && params.unread) return pendingReset.promise
      if (params.offset === 0) return Promise.resolve(initialArticles)
      return Promise.resolve([])
    })

    render(
      <MemoryRouter initialEntries={['/articles']}>
        <ArticleListPage />
      </MemoryRouter>,
    )

    expect(await screen.findByTestId('article-1')).toBeTruthy()
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })

    targetTop = 900
    fireEvent.click(screen.getByLabelText('仅未读'))
    await waitFor(() => {
      expect(apiMocks.getArticles).toHaveBeenCalledWith(
        expect.objectContaining({ offset: 0, unread: true }),
      )
    })

    await act(async () => {
      pendingReset.reject(new Error('page zero failed'))
      await flushPromiseChain()
    })
    fireEvent.scroll(window)
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })

    expect(
      apiMocks.getArticles.mock.calls.filter(
        ([params]) => params.unread && params.offset > 0,
      ),
    ).toHaveLength(0)
  })

  it('ignores an old page two while a newer filter reset is pending', async () => {
    const pendingOldPageTwo = deferred<ArticleListItem[]>()
    const pendingNewReset = deferred<ArticleListItem[]>()
    const initialArticles = makeArticles(1)
    const oldPageTwo = makeArticles(21)
    const newResetArticles = makeArticles(101)

    apiMocks.getArticles.mockImplementation((params: {
      offset: number
      unread?: boolean
    }) => {
      if (params.offset === 20 && !params.unread) return pendingOldPageTwo.promise
      if (params.offset === 0 && params.unread) return pendingNewReset.promise
      if (params.offset === 0) return Promise.resolve(initialArticles)
      return Promise.resolve([])
    })

    render(
      <MemoryRouter initialEntries={['/articles']}>
        <ArticleListPage />
      </MemoryRouter>,
    )

    expect(await screen.findByTestId('article-1')).toBeTruthy()
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })

    targetTop = 900
    fireEvent.scroll(window)
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })
    expect(apiMocks.getArticles).toHaveBeenCalledWith(
      expect.objectContaining({ offset: 20, unread: undefined }),
    )

    fireEvent.click(screen.getByLabelText('仅未读'))
    await waitFor(() => {
      expect(apiMocks.getArticles).toHaveBeenCalledWith(
        expect.objectContaining({ offset: 0, unread: true }),
      )
    })

    await act(async () => {
      pendingOldPageTwo.resolve(oldPageTwo)
      await flushPromiseChain()
    })

    expect(screen.queryByTestId('article-21')).toBeNull()
    expect(screen.queryByRole('button', { name: '加载更多' })).toBeNull()

    fireEvent.scroll(window)
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })
    expect(
      apiMocks.getArticles.mock.calls.filter(
        ([params]) => params.unread && params.offset > 0,
      ),
    ).toHaveLength(0)

    await act(async () => {
      pendingNewReset.resolve(newResetArticles)
      await flushPromiseChain()
    })
    expect(await screen.findByTestId('article-101')).toBeTruthy()
    expect(screen.queryByTestId('article-1')).toBeNull()
    expect(screen.queryByTestId('article-21')).toBeNull()

    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })
    expect(
      apiMocks.getArticles.mock.calls.filter(
        ([params]) => params.unread && params.offset === 20,
      ),
    ).toHaveLength(1)
  })

  it('starts new-generation page two before old page two settles', async () => {
    const pendingOldPageTwo = deferred<ArticleListItem[]>()
    const pendingNewPageTwo = deferred<ArticleListItem[]>()
    const initialArticles = makeArticles(1)
    const oldPageTwo = makeArticles(21)
    const newResetArticles = makeArticles(101)
    const newPageTwo = makeArticles(121)

    apiMocks.getArticles.mockImplementation((params: {
      offset: number
      unread?: boolean
    }) => {
      if (params.offset === 20 && !params.unread) return pendingOldPageTwo.promise
      if (params.offset === 20 && params.unread) return pendingNewPageTwo.promise
      if (params.offset === 0 && params.unread) return Promise.resolve(newResetArticles)
      if (params.offset === 0) return Promise.resolve(initialArticles)
      return Promise.resolve([])
    })

    render(
      <MemoryRouter initialEntries={['/articles']}>
        <ArticleListPage />
      </MemoryRouter>,
    )

    expect(await screen.findByTestId('article-1')).toBeTruthy()
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })

    targetTop = 900
    fireEvent.scroll(window)
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })
    expect(apiMocks.getArticles).toHaveBeenCalledWith(
      expect.objectContaining({ offset: 20, unread: undefined }),
    )

    fireEvent.click(screen.getByLabelText('仅未读'))
    expect(await screen.findByTestId('article-101')).toBeTruthy()
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })
    expect(
      apiMocks.getArticles.mock.calls.filter(
        ([params]) => params.unread && params.offset === 20,
      ),
    ).toHaveLength(1)

    await act(async () => {
      pendingOldPageTwo.resolve(oldPageTwo)
      await flushPromiseChain()
    })
    expect(screen.queryByTestId('article-21')).toBeNull()

    fireEvent.scroll(window)
    await act(async () => {
      flushAnimationFrames()
      await flushPromiseChain()
    })
    expect(
      apiMocks.getArticles.mock.calls.filter(
        ([params]) => params.unread && params.offset === 20,
      ),
    ).toHaveLength(1)

    await act(async () => {
      pendingNewPageTwo.resolve(newPageTwo)
      await flushPromiseChain()
    })
    expect(await screen.findByTestId('article-121')).toBeTruthy()
    expect(screen.queryByTestId('article-21')).toBeNull()
  })
})
