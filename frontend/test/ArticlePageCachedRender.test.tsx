import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { Link, MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ArticlePage from '../src/pages/ArticlePage'
import { ReadingWorkspaceContext, type ReadingWorkspaceValue } from '../src/workspace/ReadingWorkspaceContext'
import {
  peekArticleDetail,
  putArticleDetail,
  resetArticleDetailCache,
} from '../src/api/articleDetailCache'
import { ReaderActionContext } from '../src/reader/ReaderActionContext'
import { saveDraftLinks } from '../src/utils/linkSetSelection'
import type { Article, ArticleDetailResponse, ArticleListItem, ArticleShareListItem, SummaryTemplate } from '../src/api/client'

const apiMocks = vi.hoisted(() => ({
  getArticleCaptureDrafts: vi.fn(async (): Promise<{drafts: Array<{url:string;title:string;addedAt:number}>; fetched_link_urls: string[]}> => ({drafts:[], fetched_link_urls:[]})),
  removeArticleCaptureDrafts: vi.fn(async () => undefined),
  cancelLinkFetch: vi.fn(async () => undefined),
  batchFetchCandidates: vi.fn(async () => ({inserted:2})),
  updateArticleNote: vi.fn(async () => ({ capture_note: '新想法' })),
  dislikeArticle: vi.fn(async () => undefined),
  expandLinkSetChild: vi.fn(async () => undefined),
  exportMarkdown: vi.fn(async () => ''),
  fetchContent: vi.fn(async (): Promise<{ content: string; content_changed?: boolean; published_at?: string | null; message?: string }> => ({ content: '' })),
  generateSummaryStream: vi.fn(),
  getArticle: vi.fn(),
  getArticleTOC: vi.fn(async () => ({ state: 'none' as const })),
  getTemplates: vi.fn(async (): Promise<SummaryTemplate[]> => []),
  hideArticle: vi.fn(async () => undefined),
  likeArticle: vi.fn(async () => undefined),
  recordReadDuration: vi.fn(async () => undefined),
  recordReadingHistory: vi.fn(async () => undefined),
  resetProgress: vi.fn(async () => undefined),
  saveArticle: vi.fn(async () => undefined),
  listArticleShares: vi.fn(async (): Promise<ArticleShareListItem[]> => []),
  createArticleShare: vi.fn(),
  revokeArticleShare: vi.fn(),
  unhideArticle: vi.fn(async () => undefined),
  unsaveArticle: vi.fn(async () => undefined),
  updateProgress: vi.fn(async () => ({
    article_id: 42,
    scroll_position: 0,
    is_completed: false,
  })),
}))

const markdownMocks = vi.hoisted(() => ({
  findVideoAnchor: vi.fn(() => 'article-section-001'),
  render: vi.fn(),
}))

const playerCardMocks = vi.hoisted(() => ({
  render: vi.fn(),
}))

vi.mock('../src/api/client', () => apiMocks)

vi.mock('../src/components/MarkdownArticle', () => ({
  findStandaloneVideoAnchorID: markdownMocks.findVideoAnchor,
  default: (props: {
    source: string
    imageDimensions?: Record<string, [number, number]>
    suppressVideo?: { platform: 'youtube' | 'bilibili'; id: string }
  }) => {
    markdownMocks.render(props)
    return <><div data-testid="article-body">{props.source}</div>
      <ReaderActionContext.Consumer>{context => context && (
        <button onClick={() => {
          const link = { url: 'https://example.com/direct', title: 'Direct link', element: document.createElement('a') }
          void context.getActions({ kind: 'long-press-link', links: [link], anchorRect: new DOMRect() })[0].run()
        }}>抓取正文链接</button>
      )}</ReaderActionContext.Consumer>
    </>
  },
}))
vi.mock('../src/components/TagBar', () => ({ default: ({ children }: { children?: React.ReactNode }) => children }))
vi.mock('../src/components/ArticlePlayerCard', () => ({
  default: (props: { article: Article; articleAnchorID?: string }) => {
    playerCardMocks.render(props)
    return null
  },
}))
vi.mock('../src/components/ArticleProgressBar', () => ({ default: () => null }))
vi.mock('../src/components/LinkSetChildren', () => ({
  LinkSetChildren: () => null,
}))
vi.mock('../src/components/BackFab', () => ({ default: () => null }))
vi.mock('../src/components/BackToTopButton', () => ({ default: () => null }))
vi.mock('../src/hooks/useReadingChrome', () => ({
  useReadingChrome: () => ({ toggle: vi.fn() }),
}))
vi.mock('../src/utils/articleNav', () => ({
  readNavList: () => [],
  readNavContext: () => null,
  writeNav: vi.fn(),
  fetchMoreIds: vi.fn(),
}))

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>(resolvePromise => {
    resolve = resolvePromise
  })
  return { promise, resolve }
}

function detail(id: number): ArticleDetailResponse {
  return {
    article: {
      id,
      feed_id: 1,
      feed_title: 'Cached Feed',
      title: 'Cached title',
      url: `https://example.com/${id}`,
      content: 'Cached body',
      published_at: '2026-07-27T00:00:00Z',
      summary_brief: 'Cached brief',
      summary_detailed: '',
      fetched_at: '2026-07-27T00:00:00Z',
      manual_tags: [],
    },
    signals: {},
  }
}

class TestResizeObserver implements ResizeObserver {
  observe = vi.fn()
  unobserve = vi.fn()
  disconnect = vi.fn()
  constructor(_callback: ResizeObserverCallback) {}
}

describe('ArticlePage immediate loading', () => {
  it('shows the brief without a BYOK tutorial and expands detailed summary with original anchors', () => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    const cached = detail(42)
    cached.article.summary_detailed = 'Detailed explanation [跳转原文](#article-section-001)'
    putArticleDetail(cached)
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    expect(screen.getByText('Cached brief')).toBeTruthy()
    expect(screen.queryByText(/本机 API Key/)).toBeNull()
    expect(screen.queryByRole('link', { name: '配置本机 AI' })).toBeNull()
    expect(screen.queryByText(/Detailed explanation/)).toBeNull()
    const toggle = screen.getByRole('button', { name: '展开详细总结' })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(toggle)
    expect(screen.getByText(/Detailed explanation/)).toBeTruthy()
    expect(screen.getByRole('link', { name: '跳转原文' }).getAttribute('href')).toBe('#article-section-001')
    fireEvent.click(screen.getByRole('button', { name: '收起详细总结' }))
    expect(screen.queryByText(/Detailed explanation/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    expect(apiMocks.generateSummaryStream).toHaveBeenCalled()
  })

  it.each(['', '   '])('shows detailed summary directly when the brief is empty (%s)', brief => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    const cached = detail(42)
    cached.article.summary_brief = brief
    cached.article.summary_detailed = 'Standalone detailed explanation'
    putArticleDetail(cached)
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    expect(screen.getByText('Standalone detailed explanation')).toBeTruthy()
    expect(screen.queryByRole('button', { name: '展开详细总结' })).toBeNull()
  })

  it('exposes read toggling and keeps sharing in More', async () => {
    localStorage.setItem('user', JSON.stringify({ id: 7 }))
    localStorage.setItem('token', 'token')
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    for (const name of ['喜欢', '不喜欢', '保存', '标记已读', '复制链接', '更多操作']) {
      expect(screen.getByRole('button', { name, exact: true }).getAttribute('title')).toBeTruthy()
    }
    apiMocks.updateProgress.mockResolvedValueOnce({ article_id: 42, scroll_position: 1, is_completed: true })
    const markRead = screen.getByRole('button', { name: '标记已读' })
    expect(markRead.getAttribute('aria-pressed')).toBe('false')
    fireEvent.click(markRead)
    await waitFor(() => expect(apiMocks.updateProgress).toHaveBeenCalledWith(42, 1, true))
    const markUnread = await screen.findByRole('button', { name: '标记未读' })
    expect(markUnread.getAttribute('aria-pressed')).toBe('true')
    expect(markUnread.title).toBe('标记未读')
    fireEvent.click(markUnread)
    await waitFor(() => expect(apiMocks.resetProgress).toHaveBeenCalledWith(42))
    expect((await screen.findByRole('button', { name: '标记已读' })).getAttribute('aria-pressed')).toBe('false')
    expect(screen.queryByRole('button', { name: '分享', exact: true })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '更多操作' }))
    expect(screen.getAllByRole('menuitem').map(item => item.textContent?.trim())).toEqual(['分享', '阅读模式', '删除'])
    fireEvent.click(screen.getByRole('menuitem', { name: '分享', exact: true }))
    const dialog = await screen.findByRole('dialog')
    expect(screen.queryByRole('menu')).toBeNull()
    fireEvent.click(within(dialog).getByRole('button', { name: '关闭', exact: true }))
    expect(document.activeElement).toBe(screen.getByRole('button', { name: '更多操作' }))
  })

  it.each([null, '', '0001-01-01T00:00:00Z', '0001-01-01T00:00:00+08:00', 'invalid date'])('hides unknown publication dates (%s)', published => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    const cached = detail(42)
    cached.article.published_at = published
    putArticleDetail(cached)
    render(<MemoryRouter initialEntries={['/articles/42']}>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)
    const publication = screen.getByRole('link', { name: '原文链接' }).parentElement!.querySelector('span')!
    expect(publication.textContent).toBe('')
  })

  it('keeps a valid publication date in the article reader', () => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    render(<MemoryRouter initialEntries={['/articles/42']}>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)
    expect(screen.getByText(new Date('2026-07-27T00:00:00Z').toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }))).toBeTruthy()
  })

  it('polls a queued capture until the fetched body arrives', async () => {
    vi.useFakeTimers()
    try {
      const queued = detail(42)
      queued.article.content = ''
      queued.article.processing_state = 'queued'
      putArticleDetail(queued)
      apiMocks.getArticle.mockResolvedValue(queued)
      render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
      await act(async () => {})
      expect(screen.getByText('已加入抓取队列，后台完成后正文会自动显示。')).toBeTruthy()
      expect(screen.queryByText(/这篇 PDF 正在 OCR/)).toBeNull()
      await act(async () => { await vi.advanceTimersByTimeAsync(5 * 60 * 1000 + 4000) })
      const done = detail(42)
      done.article.processing_state = 'ready'
      done.article.content = 'Fetched queued article body'
      apiMocks.getArticle.mockResolvedValue(done)
      await act(async () => { await vi.advanceTimersByTimeAsync(4000) })
      expect(screen.getByTestId('article-body').textContent).toBe('Fetched queued article body')
      expect(apiMocks.expandLinkSetChild).not.toHaveBeenCalled()
    } finally { vi.useRealTimers() }
  })
  beforeEach(() => {
    resetArticleDetailCache()
    localStorage.clear()
    vi.clearAllMocks()
    apiMocks.generateSummaryStream.mockReset()
    vi.stubGlobal('matchMedia', vi.fn((query: string) => ({ matches: query === '(prefers-reduced-motion: reduce)', addEventListener: vi.fn(), removeEventListener: vi.fn() })))
    apiMocks.batchFetchCandidates.mockReset().mockResolvedValue({ inserted: 2 })
    apiMocks.cancelLinkFetch.mockReset().mockResolvedValue(undefined)
    apiMocks.getArticleCaptureDrafts.mockResolvedValue({drafts:[], fetched_link_urls:[]})
    apiMocks.listArticleShares.mockReset().mockResolvedValue([])
    apiMocks.createArticleShare.mockReset()
    apiMocks.revokeArticleShare.mockReset()
    apiMocks.fetchContent.mockReset().mockResolvedValue({ content: '' })
    vi.spyOn(window, 'scrollTo').mockImplementation(() => {})
    vi.stubGlobal('ResizeObserver', TestResizeObserver)
  })

  function detailWithHistory(id = 42): ArticleDetailResponse {
    return { ...detail(id), summary_history: [2, 1].map(version => ({
      id: id * 10 + version, article_id: id, template_id: null,
      template_key: 'default', template_name: '默认模板', version,
      summary_brief: `History brief ${version}`, summary_detailed: `History detailed ${version}`,
      entry_point: 'manual', created_at: `2026-12-0${version}T06:20:00Z`,
    })) }
  }

  function renderHistoryPage(data = detailWithHistory()) {
    putArticleDetail(data)
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    return render(<MemoryRouter initialEntries={['/articles/42']}>
      <Link to="/articles/43">Next test article</Link>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)
  }

  it('switches history locally and shares the selected version, including the latest snapshot', async () => {
    renderHistoryPage()
    expect((screen.getByRole('option', { name: '默认模板 V2' }) as HTMLOptionElement).selected).toBe(true)
    expect(screen.getByText('History brief 2')).toBeTruthy()
    const fetchCount = apiMocks.getArticle.mock.calls.length
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:421' } })
    expect(screen.getByText('History brief 1')).toBeTruthy()
    expect(screen.getByRole('button', { name: '重新生成' })).toBeTruthy()
    expect(screen.queryByText('Cached brief')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '展开详细总结' }))
    expect(screen.getByText('History detailed 1')).toBeTruthy()
    expect(apiMocks.getArticle).toHaveBeenCalledTimes(fetchCount)
    expect(peekArticleDetail(42)?.article.summary_brief).toBe('Cached brief')

    apiMocks.createArticleShare.mockResolvedValueOnce({
      id: 'history-share', url: 'https://example.com/share/history', status: 'active', legacy: false,
      created_at: '2026-12-07T06:20:00Z', expires_at: null,
    })
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: vi.fn().mockResolvedValue(undefined) } })
    fireEvent.click(screen.getByRole('button', { name: '更多操作' }))
    fireEvent.click(screen.getByRole('menuitem', { name: '分享', exact: true }))
    await waitFor(() => expect((screen.getByRole('button', { name: '创建新链接' }) as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(screen.getByRole('button', { name: '创建新链接' }))
    await waitFor(() => expect(apiMocks.createArticleShare).toHaveBeenCalledWith(42, null, 421))
    fireEvent.click(await screen.findByRole('button', { name: '复制分享文案' }))
    await waitFor(() => expect(navigator.clipboard.writeText).toHaveBeenCalledTimes(2))
    expect(vi.mocked(navigator.clipboard.writeText).mock.calls.at(-1)![0]).toContain('History brief 1')
    expect(vi.mocked(navigator.clipboard.writeText).mock.calls.at(-1)![0]).not.toContain('Cached brief')
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: '关闭', exact: true }))
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:422' } })
    expect(screen.getByText('History brief 2')).toBeTruthy()
    expect(screen.queryByText('History brief 1')).toBeNull()
  })

  it('keeps the latest history snapshot visible after current summaries are cleared', () => {
    const data = detailWithHistory()
    data.article.summary_brief = ''
    data.article.summary_detailed = ''
    renderHistoryPage(data)
    expect(screen.getByText('History brief 2')).toBeTruthy()
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:421' } })
    expect(screen.getByText('History brief 1')).toBeTruthy()
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:422' } })
    expect(screen.getByText('History brief 2')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '展开详细总结' }))
    expect(screen.getByText('History detailed 2')).toBeTruthy()
  })

  it.each([0, 1])('keeps the unified selector with %s history entries', count => {
    const data = detailWithHistory()
    data.summary_history = data.summary_history!.slice(0, count)
    renderHistoryPage(data)
    expect(screen.getByRole('combobox', { name: '总结模板与版本' })).toBeTruthy()
    expect(screen.getByRole('button', { name: count ? '重新生成' : '生成总结' })).toBeTruthy()
    expect(screen.getByText(count ? 'History brief 2' : /暂无总结/)).toBeTruthy()
    if (!count) expect((screen.getByRole('combobox', { name: '总结模板与版本' }) as HTMLSelectElement).value).toBe('default')
  })

  it('resets historical selection when navigating between articles', async () => {
    renderHistoryPage()
    putArticleDetail(detailWithHistory(43))
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:421' } })
    fireEvent.click(screen.getByText('Next test article'))
    await waitFor(() => expect(apiMocks.getArticle).toHaveBeenCalledWith(43))
    expect((screen.getByRole('option', { name: '默认模板 V2' }) as HTMLOptionElement).selected).toBe(true)
    expect(screen.getByText('History brief 2')).toBeTruthy()
  })

  it('shows live streaming content, then refreshes history and selects the newest version', async () => {
    renderHistoryPage()
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:421' } })
    const stream = deferred<void>()
    let callbacks!: Parameters<typeof import('../src/api/client').generateSummaryStream>[2]
    apiMocks.generateSummaryStream.mockImplementationOnce((_id, _template, handlers) => {
      callbacks = handlers
      return stream.promise
    })
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    expect((screen.getByRole('option', { name: '默认模板 V3 生成中' }) as HTMLOptionElement).selected).toBe(true)
    expect((screen.getByRole('button', { name: '停止', exact: true }) as HTMLButtonElement).disabled).toBe(false)
    act(() => callbacks.onBriefDelta?.('Live new brief'))
    expect(screen.getByText(/Live new brief/)).toBeTruthy()
    expect(screen.queryByText('History brief 1')).toBeNull()
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:421' } })
    expect(screen.getByText('History brief 1')).toBeTruthy()
    expect(screen.queryByText(/Live new brief/)).toBeNull()
    expect(screen.getByRole('button', { name: '停止' })).toBeTruthy()
    act(() => callbacks.onBriefDelta?.(' updated'))
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'pending' } })
    expect(screen.getByText(/Live new brief updated/)).toBeTruthy()
    expect((screen.getByRole('button', { name: '停止', exact: true }) as HTMLButtonElement).disabled).toBe(false)
    const next = detailWithHistory()
    next.article.summary_brief = 'Saved new brief'
    next.summary_job = { state: 'done' }
    next.summary_history!.unshift({ ...next.summary_history![0], id: 424, version: 4, summary_brief: 'A different run committed next' },
      { ...next.summary_history![0], id: 423, version: 3, summary_brief: 'Saved new brief' })
    apiMocks.getArticle.mockResolvedValueOnce(next)
    await act(async () => {
      callbacks.onBriefDone?.('Live new brief')
      callbacks.onDone?.(423)
      stream.resolve()
    })
    expect(await screen.findByText('Saved new brief')).toBeTruthy()
    expect(screen.queryByRole('option', { name: /生成中/ })).toBeNull()
    expect(screen.getByRole('button', { name: '重新生成' })).toBeTruthy()
    expect((screen.getByRole('option', { name: '默认模板 V3' }) as HTMLOptionElement).selected).toBe(true)
    expect((screen.getByRole('option', { name: '默认模板 V1' }) as HTMLOptionElement).selected).toBe(false)
  })

  it('retains the pending version through detail refresh and cleans up when refresh fails', async () => {
    renderHistoryPage()
    const refresh = deferred<ArticleDetailResponse>()
    const stream = deferred<void>()
    let callbacks!: Parameters<typeof import('../src/api/client').generateSummaryStream>[2]
    apiMocks.generateSummaryStream.mockImplementationOnce((_id, _template, handlers) => {
      callbacks = handlers
      return stream.promise
    })
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'default' } })
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    apiMocks.getArticle.mockReturnValueOnce(refresh.promise)
    await act(async () => {
      callbacks.onBriefDone?.('Completed live summary')
      callbacks.onDone?.()
      stream.resolve()
    })
    expect((screen.getByRole('option', { name: '默认模板 V3 生成中' }) as HTMLOptionElement).selected).toBe(true)
    expect(screen.getByText('Completed live summary')).toBeTruthy()
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:421' } })
    expect(screen.getByText('History brief 1')).toBeTruthy()
    const next = detailWithHistory()
    next.summary_history!.unshift({ ...next.summary_history![0], id: 423, version: 3, created_at: '2026-12-08T00:00:00Z', summary_brief: 'Persisted new version' })
    await act(async () => refresh.resolve(next))
    expect(screen.getByText('Persisted new version')).toBeTruthy()
    expect((screen.getByRole('option', { name: '默认模板 V3' }) as HTMLOptionElement).selected).toBe(true)
    expect(screen.queryByRole('option', { name: /生成中/ })).toBeNull()

    apiMocks.generateSummaryStream.mockImplementationOnce(async (_id, _template, handlers) => handlers.onDone())
    apiMocks.getArticle.mockRejectedValueOnce(new Error('Refresh unavailable'))
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'default' } })
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    expect(await screen.findByText('总结已保存，历史版本暂未同步，请刷新查看。')).toBeTruthy()
    expect(screen.queryByRole('option', { name: /生成中/ })).toBeNull()
    expect((screen.getByRole('button', { name: '重新生成' }) as HTMLButtonElement).disabled).toBe(false)
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:423' } })
    expect(screen.getByText('Persisted new version')).toBeTruthy()
  })

  it.each(['error', 'reject', 'abort'])('removes the temporary version after %s and restores the last saved version', async failure => {
    renderHistoryPage()
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'default' } })
    apiMocks.generateSummaryStream.mockImplementationOnce(async (_id, _template, handlers) => {
      if (failure === 'reject') throw new Error('Stream failed')
      if (failure === 'error') handlers.onError('Stream failed')
      // An aborted transport may resolve without a terminal callback.
    })
    apiMocks.getArticle.mockResolvedValueOnce(detailWithHistory())
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    await waitFor(() => expect(screen.queryByRole('option', { name: /生成中/ })).toBeNull())
    expect((screen.getByRole('combobox', { name: '总结模板与版本' }) as HTMLSelectElement).value).toBe('history:422')
    expect((screen.getByRole('button', { name: '重新生成' }) as HTMLButtonElement).disabled).toBe(false)
    expect(screen.getAllByRole('option')).toHaveLength(3)
  })

  it('uses the selected custom template and its maximum version, even with gaps', async () => {
    const data = detailWithHistory()
    data.summary_history!.push({ ...data.summary_history![0], id: 450, template_id: 5, template_key: 'template:5', template_name: '深度分析', version: 5 })
    apiMocks.getTemplates.mockResolvedValueOnce([{ id: 5, name: '深度分析' } as SummaryTemplate])
    renderHistoryPage(data)
    await screen.findByRole('option', { name: '深度分析', exact: true })
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'template:5' } })
    apiMocks.generateSummaryStream.mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    expect(apiMocks.generateSummaryStream.mock.calls.at(-1)?.slice(0, 2)).toEqual([42, 5])
    expect((screen.getByRole('option', { name: '深度分析 V6 生成中' }) as HTMLOptionElement).selected).toBe(true)
  })

  it('keeps browser-local regeneration on the legacy template path', () => {
    localStorage.setItem('user', JSON.stringify({ id: 17 }))
    localStorage.setItem('token', 'token')
    localStorage.setItem('rss-pal:local-ai:v1:17', JSON.stringify({ api_key: 'personal', base_url: 'https://example.com/v1', model: 'model' }))
    renderHistoryPage()
    expect(screen.queryByRole('button', { name: '重新生成' })).toBeNull()
    fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'default' } })
    apiMocks.generateSummaryStream.mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    expect(apiMocks.generateSummaryStream.mock.calls.at(-1)?.[4]).toEqual({ forceVision: true })
    expect(screen.queryByRole('button', { name: '停止' })).toBeNull()
  })

  it('aborts and discards preview immediately when the account changes in another tab', () => {
    localStorage.setItem('user', JSON.stringify({ id: 17 }))
    localStorage.setItem('token', 'token')
    renderHistoryPage()
    apiMocks.generateSummaryStream.mockImplementationOnce((_id, _template, callbacks) => {
      callbacks.onBriefDelta('上个账户的预览')
      return new Promise(() => {})
    })
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    const signal: AbortSignal = apiMocks.generateSummaryStream.mock.calls.at(-1)![3]
    expect(screen.getByText('上个账户的预览')).toBeTruthy()
    localStorage.setItem('user', JSON.stringify({ id: 18 }))
    fireEvent(window, new StorageEvent('storage', { key: 'user' }))
    expect(signal.aborted).toBe(true)
    expect(screen.queryByText('上个账户的预览')).toBeNull()
  })

  it('starts at version one for a template with no history and resets to default on a new empty article', async () => {
    const data = detailWithHistory()
    data.summary_history = []
    renderHistoryPage(data)
    expect(screen.getByText(/暂无总结/)).toBeTruthy()
    apiMocks.generateSummaryStream.mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: '生成总结' }))
    expect(apiMocks.generateSummaryStream.mock.calls.at(-1)?.[4]).toEqual({ forceVision: true })
    expect(screen.queryByRole('button', { name: '停止' })).toBeNull()
    expect((screen.getByRole('option', { name: '默认模板 V1 生成中' }) as HTMLOptionElement).selected).toBe(true)
    putArticleDetail({ ...detail(43), summary_history: [] })
    fireEvent.click(screen.getByText('Next test article'))
    await waitFor(() => expect(apiMocks.getArticle).toHaveBeenCalledWith(43))
    expect((screen.getByRole('combobox', { name: '总结模板与版本' }) as HTMLSelectElement).value).toBe('default')
    expect(screen.queryByRole('option', { name: /生成中/ })).toBeNull()
    expect((screen.getByRole('button', { name: '生成总结' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('resets to newest history after a background summary completes', async () => {
    vi.useFakeTimers()
    try {
      const running = detailWithHistory()
      running.summary_job = { state: 'running' }
      renderHistoryPage(running)
      fireEvent.change(screen.getByRole('combobox', { name: '总结模板与版本' }), { target: { value: 'history:421' } })
      const done = detailWithHistory()
      done.summary_job = { state: 'done' }
      done.article.summary_brief = 'Background new brief'
      done.summary_history!.unshift({ ...done.summary_history![0], id: 423, version: 3, summary_brief: 'Background new brief' })
      apiMocks.getArticle.mockResolvedValue(done)
      await act(async () => { await vi.advanceTimersByTimeAsync(3000) })
      expect(screen.getByText('Background new brief')).toBeTruthy()
      expect((screen.getByRole('option', { name: '默认模板 V3' }) as HTMLOptionElement).selected).toBe(true)
    } finally { vi.useRealTimers() }
  })

  it('shows only the waiting state while a background summary is running', () => {
    const cached = detail(42)
    cached.article.summary_brief = ''
    cached.article.summary_detailed = ''
    cached.summary_job = { state: 'running' }
    putArticleDetail(cached)
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    expect(screen.getByText('总结正在生成，完成后会自动更新。')).toBeTruthy()
    expect(screen.queryByText(/暂无总结/)).toBeNull()
    expect((screen.getByRole('button', { name: '生成中', exact: true }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('replays account progress on mount and page activation without scrolling', async () => {
    localStorage.setItem('user', JSON.stringify({ id: 7, username: 'reader' }))
    localStorage.setItem('token', 'token')
    const persist = (position: number) => localStorage.setItem(`rsspal:progress:v1:7:43:pending:${position}`, JSON.stringify({
      revision: String(position), generation: '', entry: { articleId: 43, scrollPosition: position, isCompleted: false },
    }))
    persist(.6)
    putArticleDetail(detail(42))
    apiMocks.getArticle.mockResolvedValue(detail(42))
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    await waitFor(() => expect(apiMocks.updateProgress).toHaveBeenCalledWith(43, .6, false))
    persist(.8)
    // Profile metadata changes must not invalidate the same numeric account.
    localStorage.setItem('user', JSON.stringify({ id: 7, username: 'renamed' }))
    fireEvent(window, new Event('pageshow'))
    await waitFor(() => expect(apiMocks.updateProgress).toHaveBeenCalledWith(43, .8, false))
    localStorage.setItem('user', JSON.stringify({ id: 8 }))
    persist(.9)
    fireEvent.online(window)
    expect(apiMocks.updateProgress).not.toHaveBeenCalledWith(43, .9, false)
  })

  const workspace: ReadingWorkspaceValue = {
    activeModule: 'articles', isActive: true, isListVisible: true, isReaderOpen: true, selectedArticleId: 42,
    isPhone: false, isCompact: true, listPath: '/articles', returnPath: '/articles', getListScrollElement: () => null,
    closeReader: () => {}, openScopes: () => {}, sidebarTarget: null, overviewTarget: null,
  }
  it.each([{}, { fontSize: 17 }])('opens workspace summaries by default with reader settings %j', (settings) => {
    localStorage.setItem('rsspal:reader-settings', JSON.stringify(settings))
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    putArticleDetail(detail(43))
    render(<MemoryRouter initialEntries={['/articles/42']}><ReadingWorkspaceContext.Provider value={workspace}>
      <Link to="/articles/43">Next test article</Link>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </ReadingWorkspaceContext.Provider></MemoryRouter>)

    expect(screen.getByText('Cached brief')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '收起 AI 总结' }))
    expect(screen.queryByText('Cached brief')).toBeNull()
    fireEvent.click(screen.getByText('Next test article'))
    expect(screen.getByText('Cached brief')).toBeTruthy()
  })

  it.each([workspace, null])('honors the saved collapsed preference while preserving generation controls and article metadata (%s)', (context) => {
    localStorage.setItem('rsspal:reader-settings', JSON.stringify({ summaryOpenByDefault: false }))
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    render(<MemoryRouter initialEntries={['/articles/42']}><ReadingWorkspaceContext.Provider value={context}>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </ReadingWorkspaceContext.Provider></MemoryRouter>)
    const toggle = screen.getByRole('button', { name: '展开 AI 总结' })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText('Cached brief')).toBeNull()
    expect(screen.getByRole('link', { name: '原文链接' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '重新生成' })).toBeTruthy()
    fireEvent.click(toggle)
    expect(screen.getByText('Cached brief')).toBeTruthy()
    expect(screen.getByRole('button', { name: '收起 AI 总结' }).getAttribute('aria-expanded')).toBe('true')
  })

  it.each([true, false])('uses the saved expansion preference in reading mode (%s)', (summaryOpenByDefault) => {
    localStorage.setItem('rsspal:reader-settings', JSON.stringify({ summaryOpenByDefault }))
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    render(<MemoryRouter initialEntries={['/articles/42']}>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)

    fireEvent.click(screen.getByRole('button', { name: '更多操作' }))
    fireEvent.click(screen.getByRole('menuitem', { name: '阅读模式' }))
    expect(screen.getByRole('button', { name: /退出阅读模式/ })).toBeTruthy()
    expect(Boolean(screen.queryByText('Cached brief'))).toBe(summaryOpenByDefault)
    fireEvent.click(screen.getByRole('button', { name: /AI 摘要/ }))
    expect(Boolean(screen.queryByText('Cached brief'))).toBe(!summaryOpenByDefault)
  })

  it('notifies retained lists when an automatic completion is persisted', async () => {
    localStorage.setItem('user', JSON.stringify({ id: 7 }))
    localStorage.setItem('token', 'token')
    localStorage.setItem('rsspal:progress:v1:7:43:pending:complete', JSON.stringify({
      revision: 'complete', generation: '', entry: { articleId: 43, scrollPosition: 1, isCompleted: true },
    }))
    apiMocks.updateProgress.mockResolvedValueOnce({ article_id: 43, scroll_position: 1, is_completed: true })
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    const listener = vi.fn()
    window.addEventListener('article-read-changed', listener)
    try {
      render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
      await waitFor(() => expect(listener).toHaveBeenCalled())
      expect((listener.mock.calls[0][0] as CustomEvent).detail).toEqual({ id: 43, isRead: true })
    } finally { window.removeEventListener('article-read-changed', listener) }
  })

  it('opens workspace summary matches for search and keeps generation output visible', async () => {
    localStorage.setItem('rsspal:reader-settings', JSON.stringify({ summaryOpenByDefault: false }))
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    render(<MemoryRouter initialEntries={['/articles/42?q=brief']}><ReadingWorkspaceContext.Provider value={workspace}>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </ReadingWorkspaceContext.Provider></MemoryRouter>)
    expect(screen.getByRole('button', { name: '收起 AI 总结' }).getAttribute('aria-expanded')).toBe('true')
    expect(screen.getByText('brief', { selector: 'mark' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '退出搜索' }))
    fireEvent.click(screen.getByRole('button', { name: '收起 AI 总结' }))
    expect(screen.queryByText('Cached brief')).toBeNull()
    apiMocks.generateSummaryStream.mockImplementationOnce(async (_id, _template, handlers) => {
      handlers.onBriefDone('Generated summary')
      handlers.onDone()
    })
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    expect(await screen.findByText('Generated summary')).toBeTruthy()
    expect(screen.getByRole('button', { name: '收起 AI 总结' }).getAttribute('aria-expanded')).toBe('true')
  })

  it('uses the validated workspace history return path for keyboard navigation', () => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    render(<MemoryRouter initialEntries={[{ pathname: '/articles/42', state: { from: '/articles' } }]}><ReadingWorkspaceContext.Provider value={{ ...workspace, returnPath: '/history' }}>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /><Route path="/history" element={<p>History page</p>} /></Routes>
    </ReadingWorkspaceContext.Provider></MemoryRouter>)
    expect(screen.queryByRole('button', { name: '← 返回' })).toBeNull()
    const dialogEscape = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })
    dialogEscape.preventDefault()
    fireEvent(window, dialogEscape)
    expect(screen.queryByText('History page')).toBeNull()
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.getByText('History page')).toBeTruthy()
  })

  it('clears a disconnected stream warning when persisted completion is confirmed', async () => {
    const initial = detail(42)
    putArticleDetail(initial)
    apiMocks.getArticle.mockResolvedValue(initial)
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    await waitFor(() => expect(apiMocks.getArticle).toHaveBeenCalled())
    const completed = { ...detail(42), summary_job: { state: 'done' as const } }
    completed.article.summary_brief = 'Persisted completed summary'
    apiMocks.getArticle.mockResolvedValue(completed)
    apiMocks.generateSummaryStream.mockImplementationOnce(async (_id, _template, handlers) => { handlers.onError('连接中断') })
    fireEvent.click(await screen.findByRole('button', { name: '重新生成' }))
    await screen.findByText('Persisted completed summary')
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('reconciles a commit racing Stop without replacing the restored history selection', async () => {
    renderHistoryPage()
    const running = { ...detailWithHistory(), summary_job: { state: 'running' as const } }
    const committed = { ...detailWithHistory(), summary_job: { state: 'done' as const } }
    committed.summary_history!.unshift({ ...committed.summary_history![0], id: 423, version: 3, summary_brief: 'Committed before disconnect' })
    apiMocks.getArticle.mockResolvedValueOnce(running).mockResolvedValueOnce(committed)
    apiMocks.generateSummaryStream.mockImplementationOnce((_id, _template, _handlers, signal: AbortSignal) =>
      new Promise<void>(resolve => signal.addEventListener('abort', () => resolve(), { once: true })))
    fireEvent.click(screen.getByRole('button', { name: '重新生成' }))
    fireEvent.click(screen.getByRole('button', { name: '停止' }))
    expect(screen.getByText('History brief 2')).toBeTruthy()
    const reconciled = await screen.findByRole('option', { name: '默认模板 V3' })
    expect((reconciled as HTMLOptionElement).selected).toBe(false)
    expect(screen.getByText('History brief 2')).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('ignores summary callbacks from an article after navigating away', async () => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    const pending = deferred<void>()
    let handlers: any
    apiMocks.generateSummaryStream.mockImplementationOnce((_id, _template, callbacks) => {
      handlers = callbacks
      return pending.promise
    })
    putArticleDetail(detail(42))
    putArticleDetail({ ...detail(43), article: { ...detail(43).article, title: 'Next summary article' } })
    render(<MemoryRouter initialEntries={['/articles/42']}>
      <Link to="/articles/43">Next test article</Link>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: '重新生成' }))
    expect(screen.getByRole('button', { name: '停止', exact: true })).toBeTruthy()
    const signal: AbortSignal = apiMocks.generateSummaryStream.mock.calls.at(-1)![3]
    fireEvent.click(screen.getByText('Next test article'))
    expect(signal.aborted).toBe(true)
    await screen.findByText('Next summary article')
    await act(async () => {
      handlers.onBriefDone('Wrong article summary')
      handlers.onDetailedDone('Wrong detailed summary')
      handlers.onDone()
      pending.resolve()
    })
    expect(screen.queryByText('Wrong article summary')).toBeNull()
    expect((screen.getByRole('button', { name: '重新生成' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('submits a reader link on the first action and lets the task be deleted and submitted again', async () => {
    const parent = detail(42)
    const child = { ...detail(44).article, url: 'https://example.com/direct', title: 'Direct link', processing_state: 'processing' as const }
    const queued = { ...parent, children: [child], fetched_link_urls: [child.url] }
    apiMocks.getArticle.mockResolvedValue(parent)
    apiMocks.batchFetchCandidates.mockImplementation(async () => {
      apiMocks.getArticle.mockResolvedValue(queued)
      return { inserted: 1 }
    })
    apiMocks.cancelLinkFetch.mockImplementationOnce(async () => {
      apiMocks.getArticle.mockResolvedValue(parent)
    })
    putArticleDetail(parent)
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', { name: '抓取正文链接' }))
    expect(apiMocks.batchFetchCandidates).toHaveBeenCalledWith(42, [{ title: 'Direct link', url: child.url }])
    expect(screen.queryByRole('dialog')).toBeNull()
    fireEvent.click(await screen.findByTitle('抓取列表（1）'))
    expect(await screen.findByText(/^抓取中/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '删除抓取任务 Direct link' }))
    await waitFor(() => expect(screen.queryByText('Direct link')).toBeNull())
    expect(apiMocks.cancelLinkFetch).toHaveBeenCalledWith(42, 44)
    fireEvent.click(screen.getByRole('button', { name: '关闭' }))
    fireEvent.click(screen.getByRole('button', { name: '抓取正文链接' }))
    expect(apiMocks.batchFetchCandidates).toHaveBeenCalledTimes(2)
  })

  it('imports shortcut rows into the fetch list and waits for explicit Start Fetch', async () => {
    const imported = {url:'https://example.com/shortcut',title:'Shortcut link',addedAt:123}
    const manual = {url:'https://example.com/manual',title:'Manual link',addedAt:100}
    saveDraftLinks(42, [manual])
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    await screen.findByTitle('抓取列表（1）')
    apiMocks.getArticleCaptureDrafts.mockResolvedValue({drafts:[imported],fetched_link_urls:[]})
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    fireEvent.click(await screen.findByTitle('抓取列表（2）'))
    expect(screen.getByRole('dialog').textContent).toContain('Shortcut link')
    expect(screen.getByRole('dialog').textContent).toContain('Manual link')
    expect(apiMocks.batchFetchCandidates).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', {name:'开始抓取（2）'}))
    await waitFor(() => expect(apiMocks.batchFetchCandidates).toHaveBeenCalledWith(42, [
      {url:manual.url,title:manual.title},{url:imported.url,title:imported.title},
    ]))
    await waitFor(() => expect(screen.queryByTitle('抓取列表（2）')).toBeNull())
    await act(async () => { window.dispatchEvent(new Event('focus')) })
    expect(screen.queryByTitle('抓取列表（2）')).toBeNull()
    expect(apiMocks.batchFetchCandidates).toHaveBeenCalledTimes(1)
  })

  it('ignores a submitted batch completion after navigation to another article', async () => {
    const pending = deferred<{inserted:number}>()
    apiMocks.batchFetchCandidates.mockReturnValueOnce(pending.promise)
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    saveDraftLinks(42, [{url:'https://example.com/shared',title:'Share',addedAt:123}])
    putArticleDetail(detail(42))
    putArticleDetail({...detail(43),article:{...detail(43).article,title:'Next article'}})
    render(<MemoryRouter initialEntries={['/articles/42']}>
      <Link to="/articles/43">Next test article</Link>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)
    fireEvent.click(await screen.findByTitle('抓取列表（1）'))
    fireEvent.click(screen.getByRole('button', {name:'开始抓取（1）'}))
    fireEvent.click(screen.getByText('Next test article'))
    await screen.findByText('Next article')
    const requestsBefore = apiMocks.getArticle.mock.calls.length
    await act(async () => { pending.resolve({inserted:1}) })
    expect(apiMocks.getArticle.mock.calls.length).toBe(requestsBefore)
    expect(screen.getByText('Next article')).toBeTruthy()
  })

  it('keeps an imported row visible and reports a failed remote removal', async () => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    apiMocks.getArticleCaptureDrafts.mockResolvedValue({drafts:[{url:'https://example.com/shared',title:'Shortcut link',addedAt:123}],fetched_link_urls:[]})
    apiMocks.removeArticleCaptureDrafts.mockRejectedValueOnce(new Error('offline'))
    putArticleDetail(detail(42))
    const messages: string[] = []
    const listener = (event: Event) => { messages.push((event as CustomEvent).detail.msg) }
    window.addEventListener('show-toast', listener)
    try {
      render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
      fireEvent.click(await screen.findByTitle('抓取列表（1）'))
      fireEvent.click(screen.getByRole('button', {name:'从草稿移除 Shortcut link'}))
      await waitFor(() => expect(messages).toContain('移除失败，请联网后重试'))
      expect(screen.getByRole('dialog').textContent).toContain('Shortcut link')
      expect(apiMocks.removeArticleCaptureDrafts).toHaveBeenCalledWith(42, ['https://example.com/shared'])
      expect(apiMocks.batchFetchCandidates).not.toHaveBeenCalled()
    } finally { window.removeEventListener('show-toast', listener) }
  })

  it('offers accessible thumb icons and keeps feedback selection mutually exclusive', async () => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail(detail(42))
    render(<MemoryRouter initialEntries={['/articles/42']}>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)
    const like = screen.getByRole('button', { name: '喜欢', exact: true })
    const dislike = screen.getByRole('button', { name: '不喜欢', exact: true })
    expect(like.querySelector('svg')).toBeTruthy()
    expect(dislike.querySelector('svg')).toBeTruthy()
    expect(like.textContent).toBe('')
    expect(dislike.textContent).toBe('')
    expect(like.getAttribute('aria-pressed')).toBe('false')
    expect(dislike.getAttribute('aria-pressed')).toBe('false')
    fireEvent.click(like)
    await waitFor(() => expect(like.getAttribute('aria-pressed')).toBe('true'))
    expect(apiMocks.likeArticle).toHaveBeenCalledWith(42)
    fireEvent.click(dislike)
    await waitFor(() => expect(dislike.getAttribute('aria-pressed')).toBe('true'))
    expect(like.getAttribute('aria-pressed')).toBe('false')
    expect(apiMocks.dislikeArticle).toHaveBeenCalledWith(42)
    fireEvent.click(dislike)
    await waitFor(() => expect(dislike.getAttribute('aria-pressed')).toBe('false'))
  })

  it('keeps a newly saved note when an older refresh resolves later', async () => {
    const pending = deferred<ArticleDetailResponse>()
    apiMocks.getArticle.mockReturnValue(pending.promise)
    const cached = detail(42)
    cached.article.capture_note = '旧想法'
    putArticleDetail(cached)
    render(<MemoryRouter initialEntries={['/articles/42']}>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)
    fireEvent.click(screen.getByRole('button', { name: '编辑随手记' }))
    fireEvent.change(screen.getByRole('textbox', { name: '我的随手记' }), { target: { value: '新想法' } })
    fireEvent.click(screen.getByRole('button', { name: '保存随手记' }))
    await screen.findByText('新想法')
    pending.resolve({ ...cached, article: { ...cached.article, title: 'Fresh server title' } })
    await screen.findByText('Fresh server title')
    expect(screen.getByText('新想法')).toBeTruthy()
    expect(screen.queryByText('旧想法')).toBeNull()
  })

  it.each([true, false])('updates visible summaries when content_changed=%s', async changed => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    apiMocks.fetchContent.mockResolvedValueOnce({ content: changed ? 'Refetched body' : 'Cached body', content_changed: changed })
    putArticleDetail(detail(42))
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    expect(screen.getByText('Cached brief')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '重新抓取' }))
    await waitFor(() => expect(playerCardMocks.render.mock.calls.at(-1)?.[0].article.summary_brief).toBe(changed ? '' : 'Cached brief'))
    if (changed) expect(screen.queryByText('Cached brief')).toBeNull()
  })

  it('keeps a newly saved note when an earlier content refetch completes', async () => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    const pending = deferred<{ content: string }>()
    apiMocks.fetchContent.mockReturnValueOnce(pending.promise)
    const cached = detail(42)
    cached.article.capture_note = '旧想法'
    putArticleDetail(cached)
    render(<MemoryRouter initialEntries={['/articles/42']}>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)
    fireEvent.click(screen.getByRole('button', { name: '重新抓取' }))
    fireEvent.click(screen.getByRole('button', { name: '编辑随手记' }))
    fireEvent.change(screen.getByRole('textbox', { name: '我的随手记' }), { target: { value: '新想法' } })
    fireEvent.click(screen.getByRole('button', { name: '保存随手记' }))
    await screen.findByText('新想法')
    pending.resolve({ content: 'Refetched body' })
    await screen.findByText('Refetched body')
    expect(screen.getByText('新想法')).toBeTruthy()
    expect(screen.queryByText('旧想法')).toBeNull()
  })

  function renderClip() {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    putArticleDetail({ ...detail(42), from_bookmarklet: true })
    putArticleDetail({ ...detail(43), from_bookmarklet: true, article: { ...detail(43).article, content: 'Next body' } })
    render(<MemoryRouter initialEntries={['/articles/42']}>
      <Link to="/articles/43">Next test article</Link>
      <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
    </MemoryRouter>)
  }

  it('refetches a web clip on the backend without opening the source page', async () => {
    const pending = deferred<{ content: string; published_at: string }>()
    apiMocks.fetchContent.mockReturnValueOnce(pending.promise)
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    const confirm = vi.spyOn(window, 'confirm')
    renderClip()
    const button = screen.getByRole('button', { name: /重新抓取/ })
    fireEvent.click(button)
    expect(apiMocks.fetchContent).toHaveBeenCalledWith(42)
    expect((button as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(button)
    expect(apiMocks.fetchContent).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('link', { name: '打开原网页手动抓取' })).toBeNull()
    pending.resolve({ content: 'Refetched clip', published_at: '2026-09-20T08:30:00+08:00' })
    await screen.findByText('Refetched clip')
    expect(playerCardMocks.render.mock.calls.at(-1)?.[0].article.published_at).toBe('2026-09-20T08:30:00+08:00')
    expect(open).not.toHaveBeenCalled()
    expect(confirm).not.toHaveBeenCalled()
    expect((button as HTMLButtonElement).disabled).toBe(false)
  })

  it.each(['request error', 'no content found', 'empty content'])('offers manual capture only after %s', async reason => {
    if (reason === 'request error') apiMocks.fetchContent.mockRejectedValueOnce(new Error('timeout'))
    else apiMocks.fetchContent.mockResolvedValueOnce(reason === 'no content found'
      ? { content: 'Cached body', message: 'no content found' }
      : { content: '  ' })
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    renderClip()
    fireEvent.click(screen.getByRole('button', { name: /重新抓取/ }))
    const manual = await screen.findByRole('link', { name: '打开原网页手动抓取' })
    expect(screen.getByRole('alert').textContent).toContain('扩展或书签')
    expect(manual.getAttribute('href')).toBe('https://example.com/42')
    expect(manual.getAttribute('target')).toBe('_blank')
    expect(manual.getAttribute('rel')).toBe('noopener noreferrer')
    expect(screen.getByTestId('article-body').textContent).toBe('Cached body')
    expect(open).not.toHaveBeenCalled()
    apiMocks.fetchContent.mockResolvedValueOnce({ content: 'Retry succeeded' })
    fireEvent.click(screen.getByRole('button', { name: '重新抓取' }))
    await screen.findByText('Retry succeeded')
    expect(screen.queryByRole('link', { name: '打开原网页手动抓取' })).toBeNull()
  })

  it('clears the manual fallback when navigating to another article', async () => {
    apiMocks.fetchContent.mockRejectedValueOnce(new Error('timeout'))
    renderClip()
    fireEvent.click(screen.getByRole('button', { name: /重新抓取/ }))
    await screen.findByRole('link', { name: '打开原网页手动抓取' })
    fireEvent.click(screen.getByText('Next test article'))
    await screen.findByText('Next body')
    expect(screen.queryByRole('link', { name: '打开原网页手动抓取' })).toBeNull()
  })

  it.each(['success', 'failure'])('ignores a late refetch %s after navigating away', async outcome => {
    const pending = deferred<{ content: string }>()
    apiMocks.fetchContent.mockReturnValueOnce(pending.promise.then(result => {
      if (outcome === 'failure') throw new Error('timeout')
      return result
    }))
    renderClip()
    fireEvent.click(screen.getByRole('button', { name: /重新抓取/ }))
    expect(apiMocks.fetchContent).toHaveBeenCalledWith(42)
    fireEvent.click(screen.getByText('Next test article'))
    await screen.findByText('Next body')
    expect((screen.getByRole('button', { name: '重新抓取' }) as HTMLButtonElement).disabled).toBe(false)
    await act(async () => pending.resolve({ content: 'Previous article result' }))
    expect(screen.getByTestId('article-body').textContent).toBe('Next body')
    expect(screen.queryByRole('link', { name: '打开原网页手动抓取' })).toBeNull()
  })

  it('copies a public share directly beside the read control without opening the dialog', async () => {
    apiMocks.getArticle.mockImplementation(() => new Promise(() => {}))
    putArticleDetail(detail(42))
    const url = 'https://r.morefreeze.top/Aa0000000000'
    apiMocks.createArticleShare.mockResolvedValueOnce({id:'a',url,status:'active',legacy:false,expires_at:null})
    Object.defineProperty(navigator, 'clipboard', {configurable:true,value:{writeText:vi.fn().mockResolvedValue(undefined)}})
    render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
    const markRead = screen.getByRole('button', {name:'标记已读'})
    const copy = screen.getByRole('button', {name:'复制链接'})
    expect(markRead.nextElementSibling?.contains(copy)).toBe(true)
    fireEvent.click(copy)
    await waitFor(() => expect(navigator.clipboard.writeText).toHaveBeenCalledWith(url))
    expect(apiMocks.createArticleShare).toHaveBeenCalledWith(42, null)
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('starts cached unread articles at the top, including same-page navigation', async () => {
    let scrollY = 1800
    vi.spyOn(window, 'scrollY', 'get').mockImplementation(() => scrollY)
    vi.spyOn(window, 'scrollTo').mockImplementation((x: unknown, y?: number) => {
      scrollY = typeof x === 'object' ? (x as ScrollToOptions).top ?? scrollY : y ?? 0
    })
    apiMocks.getArticle.mockImplementation(() => new Promise(() => {}))
    putArticleDetail(detail(42))
    putArticleDetail(detail(43))
    render(
      <MemoryRouter initialEntries={['/articles/42']}>
        <Link to="/articles/43">Next test article</Link>
        <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
      </MemoryRouter>,
    )
    expect(scrollY).toBe(0)
    scrollY = 1200
    fireEvent.click(screen.getByText('Next test article'))
    await waitFor(() => expect(apiMocks.getArticle).toHaveBeenCalledWith(43))
    expect(scrollY).toBe(0)
    expect(apiMocks.updateProgress).not.toHaveBeenCalled()
  })

  it('clears the list offset before restoring this article saved reading position', async () => {
    let scrollY = 1800
    vi.spyOn(window, 'scrollY', 'get').mockImplementation(() => scrollY)
    vi.spyOn(window, 'innerHeight', 'get').mockReturnValue(800)
    vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(2800)
    vi.spyOn(window, 'scrollTo').mockImplementation((x: unknown, y?: number) => {
      scrollY = typeof x === 'object' ? (x as ScrollToOptions).top ?? scrollY : y ?? 0
    })
    apiMocks.getArticle.mockImplementation(() => new Promise(() => {}))
    const cached = detail(42)
    cached.progress = { id: 1, article_id: 42, scroll_position: 0.4, is_completed: false, last_read_at: '2026-10-12T00:00:00Z' }
    putArticleDetail(cached)
    render(
      <MemoryRouter initialEntries={['/articles/42']}>
        <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
      </MemoryRouter>,
    )
    expect(scrollY).toBe(0)
    await waitFor(() => expect(scrollY).toBe(800))
  })

  it('renders cached full content while revalidation is pending', () => {
    const fresh = deferred<ArticleDetailResponse>()
    apiMocks.getArticle.mockReturnValue(fresh.promise)
    putArticleDetail(detail(42))

    render(
      <MemoryRouter initialEntries={['/articles/42']}>
        <Routes>
          <Route path="/articles/:id" element={<ArticlePage />} />
        </Routes>
      </MemoryRouter>,
    )

    expect(screen.getByTestId('article-body').textContent).toBe('Cached body')
    expect(apiMocks.getArticle).toHaveBeenCalledWith(42)
  })

  it('links the detail source to the feed-filtered article list', () => {
    const fresh = deferred<ArticleDetailResponse>()
    apiMocks.getArticle.mockReturnValue(fresh.promise)
    putArticleDetail(detail(42))

    render(
      <MemoryRouter initialEntries={[{
        pathname: '/articles/42',
        state: { from: '/articles?saved=1' },
      }]}>
        <Routes>
          <Route path="/articles/:id" element={<ArticlePage />} />
        </Routes>
      </MemoryRouter>,
    )

    const source = screen.getByRole('link', { name: '查看 Cached Feed 的文章' })
    expect(source.getAttribute('href')).toBe('/articles?feed_id=1')
  })

  it('renders a matching list preview while a cold request is pending', () => {
    const fresh = deferred<ArticleDetailResponse>()
    apiMocks.getArticle.mockReturnValue(fresh.promise)
    const articlePreview: ArticleListItem = {
      id: 42,
      feed_id: 1,
      feed_title: 'Preview Feed',
      title: 'Preview title',
      url: 'https://example.com/42',
      published_at: '2026-07-27T00:00:00Z',
      summary_brief: 'Preview brief',
      fetched_at: '2026-07-27T00:00:00Z',
      manual_tags: [],
    }

    render(
      <MemoryRouter initialEntries={[{
        pathname: '/articles/42',
        state: { from: '/articles', articlePreview },
      }]}>
        <Routes>
          <Route path="/articles/:id" element={<ArticlePage />} />
        </Routes>
      </MemoryRouter>,
    )

    expect(screen.getByText('Preview title')).toBeTruthy()
    expect(screen.getByText('Preview brief')).toBeTruthy()
    expect(document.title).toBe('Preview title - RSS Pal')
  })

  it('passes the stored primary video identity to article markdown', () => {
    const fresh = deferred<ArticleDetailResponse>()
    apiMocks.getArticle.mockReturnValue(fresh.promise)
    const cached = detail(42)
    cached.article.media_type = 'video/youtube'
    cached.article.media_url = 'https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ?start=45'
    cached.article.content = '[[video:youtube:dQw4w9WgXcQ?start=90]]'
    putArticleDetail(cached)

    render(
      <MemoryRouter initialEntries={['/articles/42']}>
        <Routes>
          <Route path="/articles/:id" element={<ArticlePage />} />
        </Routes>
      </MemoryRouter>,
    )

    expect(markdownMocks.render).toHaveBeenCalledWith({
      source: '[[video:youtube:dQw4w9WgXcQ?start=90]]',
      originalUrl: 'https://example.com/42',
      imageDimensions: undefined,
      suppressVideo: {
        platform: 'youtube',
        id: 'dQw4w9WgXcQ',
      },
    })
    expect(markdownMocks.findVideoAnchor).toHaveBeenCalledWith(
      '[[video:youtube:dQw4w9WgXcQ?start=90]]',
      { platform: 'youtube', id: 'dQw4w9WgXcQ' },
    )
    expect(playerCardMocks.render.mock.calls.at(-1)?.[0].articleAnchorID).toBe('article-section-001')
  })

  it('invalidates the cached detail after a partial article mutation', async () => {
    const fresh = deferred<ArticleDetailResponse>()
    apiMocks.getArticle.mockReturnValue(fresh.promise)
    putArticleDetail(detail(42))

    render(
      <MemoryRouter initialEntries={['/articles/42']}>
        <Routes>
          <Route path="/articles/:id" element={<ArticlePage />} />
        </Routes>
      </MemoryRouter>,
    )

    fireEvent.click(screen.getByRole('button', { name: '重新抓取' }))
    await waitFor(() => expect(apiMocks.fetchContent).toHaveBeenCalledWith(42))
    expect(peekArticleDetail(42)).toBeUndefined()
  })

  it.each([
    { name: 'newly extracted date', response: { content: 'Fresh body', published_at: '2026-09-20T08:30:00+08:00' }, expected: '2026-09-20T08:30:00+08:00' },
    { name: 'older endpoint without date', response: { content: 'Fresh body' }, expected: '2026-07-27T00:00:00Z' },
    { name: 'explicitly absent date', response: { content: 'Fresh body', published_at: null }, expected: null },
  ])('updates refetched content and publication display for $name', async ({ response, expected }) => {
    apiMocks.getArticle.mockReturnValue(new Promise(() => {}))
    apiMocks.fetchContent.mockResolvedValueOnce(response)
    putArticleDetail(detail(42))
    render(
      <MemoryRouter initialEntries={['/articles/42']}>
        <Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes>
      </MemoryRouter>,
    )

    const publicationDisplay = screen.getByRole('link', { name: '原文链接' }).parentElement!.querySelector('span')!
    const oldDisplay = publicationDisplay.textContent
    fireEvent.click(screen.getByRole('button', { name: '重新抓取' }))
    await waitFor(() => expect(screen.getByTestId('article-body').textContent).toBe('Fresh body'))
    expect(playerCardMocks.render.mock.calls.at(-1)?.[0].article.published_at).toBe(expected)
    if (expected === response.published_at) {
      expect(publicationDisplay.textContent).not.toBe(oldDisplay)
    } else {
      expect(publicationDisplay.textContent).toBe(oldDisplay)
    }
    expect(peekArticleDetail(42)).toBeUndefined()
  })
})

it.each([401, 403, 404])('removes cached private content when the server returns %s', async status => {
  resetArticleDetailCache()
  apiMocks.getArticle.mockRejectedValue({ response: { status } })
  putArticleDetail(detail(42))
  render(<MemoryRouter initialEntries={['/articles/42']}><Routes><Route path="/articles/:id" element={<ArticlePage />} /></Routes></MemoryRouter>)
  await waitFor(() => expect(screen.queryByTestId('article-body')).toBeNull())
  expect(screen.getByText('文章不存在或无权访问')).toBeTruthy()
  expect(peekArticleDetail(42)).toBeUndefined()
})
