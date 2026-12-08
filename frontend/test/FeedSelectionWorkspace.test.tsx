import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { Link, MemoryRouter, Outlet, Route, Routes, useLocation } from 'react-router-dom'
import { beforeEach, expect, it, vi } from 'vitest'
import ReadingWorkspace from '../src/workspace/ReadingWorkspace'
import FeedListPage from '../src/pages/FeedListPage'

const api = vi.hoisted(() => ({ getArticles: vi.fn(), getFeeds: vi.fn(), getTagSidebar: vi.fn(), searchArticles: vi.fn() }))
vi.mock('../src/api/client', async original => ({ ...await original<typeof import('../src/api/client')>(), ...api }))
vi.mock('../src/api/feedCatalog', () => ({ listFeedCatalog: async () => [] }))
vi.mock('../src/api/sourceDirectory', () => ({ getSourceDirectory: async () => null }))
vi.mock('../src/components/OPMLTransfer', () => ({ default: () => <p>OPML controls</p> }))
vi.mock('../src/player/PlayerContext', () => ({ usePlayer: () => ({ playArticle: vi.fn() }) }))
vi.mock('../src/hooks/useInfiniteScrollTrigger', () => ({ useInfiniteScrollTrigger: () => {} }))
vi.mock('../src/hooks/useArticleDetailPrefetch', () => ({ useArticleDetailPrefetch: () => ({ promote: () => {}, registerCard: () => {} }) }))
vi.mock('../src/hooks/useExposureTracking', () => ({ useExposureTracking: () => ({ current: null }), reportClick: vi.fn() }))
vi.mock('../src/pages/ClipPage', () => ({ default: ({ restrictToFeedId }: { restrictToFeedId?: number }) => <output data-testid="clip-feed">{restrictToFeedId}</output> }))
vi.mock('../src/pages/ExplorePage', () => ({ default: () => null }))
vi.mock('../src/pages/DailyPage', () => ({ default: () => null }))
vi.mock('../src/pages/WeeklyPage', () => ({ default: () => null }))

const feeds = [1, 2].map(id => ({ id, title: `Source ${id}`, url: `https://example.com/${id}`, feed_type: 'rss', is_active: true, article_count: 1, unread_count: 1 }))
const rows = feeds.map(feed => ({ id: feed.id, feed_id: feed.id, feed_title: feed.title, title: `Article ${feed.id}`, url: feed.url, published_at: null, fetched_at: '2026-12-01T00:00:00Z', summary_brief: '', manual_tags: [] }))
function Location() { const l = useLocation(); return <output data-testid="location">{l.pathname}{l.search}</output> }
function viewport(width: number) {
  Object.defineProperty(window, 'innerWidth', { value: width, configurable: true })
  window.matchMedia = vi.fn().mockImplementation(query => ({ matches: width <= Number(query.match(/\d+/)?.[0]), media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }))
}
function harness(path = '/articles') {
  return render(<MemoryRouter initialEntries={[path]}><Location /><Routes><Route element={<ReadingWorkspace navigation={<Link to="/feeds">manage feeds</Link>} account={null} footer={null}><Outlet /></ReadingWorkspace>}>
    <Route path="/articles" element={null} /><Route path="/articles/:id" element={<p>Reader detail</p>} /><Route path="/feeds" element={<FeedListPage />} />
  </Route></Routes></MemoryRouter>)
}
beforeEach(() => {
  vi.clearAllMocks(); localStorage.clear(); sessionStorage.clear()
  viewport(1440)
  window.scrollTo = vi.fn(); HTMLElement.prototype.scrollTo = vi.fn(); HTMLElement.prototype.scrollIntoView = vi.fn()
  api.getFeeds.mockResolvedValue(feeds)
  api.getArticles.mockImplementation(async (params: { feed_id?: number; saved?: boolean }) => params.saved ? [] : rows.filter(row => !params.feed_id || row.feed_id === params.feed_id))
  api.getTagSidebar.mockResolvedValue({ total_count: 2, untagged_count: 2, tags: [] })
  api.searchArticles.mockResolvedValue([])
})
async function expectFeed(id: number) {
  await waitFor(() => expect(screen.getByTestId('location').textContent).toBe(`/articles?feed_id=${id}`))
  await screen.findByRole('link', { name: `Article ${id}`, exact: true })
  await waitFor(() => expect(screen.queryByRole('link', { name: `Article ${id === 1 ? 2 : 1}`, exact: true })).toBeNull())
  expect(screen.getByRole('button', { name: '已保存', exact: true }).getAttribute('aria-pressed')).toBe('false')
  expect(api.getArticles).toHaveBeenLastCalledWith(expect.objectContaining({ feed_id: id, saved: undefined }))
}
it.each([390, 1440].flatMap(width => ['card', 'title'].map(target => ({ width, target }))))('filters the retained list after management $target navigation at $width and leaves saved mode', async ({ width, target }) => {
  viewport(width)
  harness()
  await screen.findByRole('link', { name: 'Article 1', exact: true })
  fireEvent.click(screen.getByRole('button', { name: '已保存', exact: true }))
  fireEvent.click(screen.getByRole('link', { name: 'manage feeds' }))
  const title = await screen.findByRole('link', { name: 'Source 2', exact: true })
  expect(title.getAttribute('href')).toBe('/articles?feed_id=2')
  fireEvent.click(target === 'card' ? title.closest('.card-clickable')! : title)
  await expectFeed(2)
})
it.each([900, 1440].flatMap(width => ['sidebar', 'picker', 'source'].map(target => ({ width, target }))))('switches feed with the reader open via $target at $width without resetting to all', async ({ width, target }) => {
  viewport(width)
  harness('/articles?feed_id=1')
  fireEvent.click(await screen.findByRole('link', { name: 'Article 1', exact: true }))
  await screen.findByText('Reader detail')
  if (target === 'sidebar') fireEvent.click(screen.getByRole('button', { name: /Source 2/ }))
  if (target === 'picker') {
    fireEvent.click(screen.getByRole('button', { name: '列表选项' }))
    fireEvent.click(screen.getByRole('button', { name: /订阅筛选/ }))
    fireEvent.click(screen.getByRole('option', { name: /Source 2/ }))
  }
  if (target === 'source') fireEvent.click(screen.getByRole('link', { name: '查看 Source 1 的文章' }))
  await expectFeed(target === 'source' ? 1 : 2)
  expect(screen.queryByText('Reader detail')).toBeNull()
})
it('leaves saved mode for sidebar selection, then allows all and the same feed again', async () => {
  harness()
  await screen.findByRole('button', { name: /Source 1/ })
  fireEvent.click(screen.getByRole('button', { name: '已保存', exact: true }))
  fireEvent.click(screen.getByRole('button', { name: /Source 1/ }))
  await expectFeed(1)
  fireEvent.click(screen.getByRole('button', { name: '全部文章', exact: true }))
  await screen.findByRole('link', { name: 'Article 2', exact: true })
  fireEvent.click(screen.getByRole('button', { name: /Source 1/ }))
  await expectFeed(1)
})
it('puts collapsed OPML after the subscriptions and renders muted visibility copy', async () => {
  const view = harness('/feeds')
  const title = await screen.findByRole('link', { name: 'Source 2', exact: true })
  const opml = view.container.querySelector<HTMLDetailsElement>('#opml')!
  expect(opml.open).toBe(false)
  expect(title.compareDocumentPosition(opml) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  const visibility = screen.getByLabelText('订阅可见范围')
  expect(visibility.classList.contains('card')).toBe(false)
  expect(visibility.classList.contains('text-muted')).toBe(true)
})
it('opens OPML for the anchor and lets the reader close it manually', async () => {
  const view = harness('/feeds#opml')
  await screen.findByRole('heading', { name: '订阅管理' })
  const opml = view.container.querySelector<HTMLDetailsElement>('#opml')!
  expect(opml.open).toBe(true)
  fireEvent.click(screen.getByText('导入 / 导出 OPML'))
  expect(opml.open).toBe(false)
})
it('persists directory disclosure and both onboarding links expand it', async () => {
  api.getFeeds.mockResolvedValue([])
  let view = harness('/feeds')
  const directory = (await screen.findByRole('heading', { name: '推荐源分类目录' })).closest('section')!
  fireEvent.click(within(directory).getByRole('button', { name: /收起/ }))
  view.unmount()
  view = harness('/feeds')
  await screen.findByRole('button', { name: /展开/ })
  expect(view.container.querySelector<HTMLElement>('#popular-feeds-groups')!.hidden).toBe(true)
  fireEvent.click(screen.getByRole('link', { name: '浏览精选推荐' }))
  expect(view.container.querySelector<HTMLElement>('#popular-feeds-groups')!.hidden).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: '收起', exact: true }))
  fireEvent.click(screen.getByRole('button', { name: '查看推荐目录' }))
  expect(view.container.querySelector<HTMLElement>('#popular-feeds-groups')!.hidden).toBe(false)
  expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalled()
  expect(screen.queryByLabelText('订阅可见范围')?.hasAttribute('hidden')).toBe(true)
})
it('uses the clipping route for a clip subscription', async () => {
  api.getFeeds.mockResolvedValue([...feeds, { ...feeds[0], id: 3, title: 'Clips', feed_type: 'clip' }])
  harness('/feeds')
  const link = await screen.findByRole('link', { name: /Clips/ })
  expect(link.getAttribute('href')).toBe('/articles?feed_id=3&view=clip')
  fireEvent.click(link)
  await waitFor(() => expect(screen.getByTestId('clip-feed').textContent).toBe('3'))
})
it('clears persisted saved mode before the first feed request', async () => {
  localStorage.setItem('savedOnly', 'true')
  harness('/articles?feed_id=1')
  await expectFeed(1)
  expect(api.getArticles.mock.calls.every(([params]) => !params.saved)).toBe(true)
})
it('resets saved mode on reentry even when the cached feed URL has not changed', async () => {
  harness('/articles?feed_id=1')
  await expectFeed(1)
  fireEvent.click(screen.getByRole('checkbox', { name: '已保存' }))
  await waitFor(() => expect(localStorage.getItem('savedOnly')).toBe('true'))
  fireEvent.click(screen.getByRole('link', { name: 'manage feeds' }))
  await screen.findByRole('heading', { name: '订阅管理' })
  expect(localStorage.getItem('savedOnly')).toBe('true')
  fireEvent.click(await screen.findByRole('link', { name: 'Source 1', exact: true }))
  await expectFeed(1)
})
it('preserves an explicit saved filter when searching and clearing q within the same subscription', async () => {
  harness('/articles?feed_id=1')
  await expectFeed(1)
  const saved = screen.getByRole<HTMLInputElement>('checkbox', { name: '已保存' })
  fireEvent.click(saved)
  await waitFor(() => expect(api.getArticles).toHaveBeenLastCalledWith(expect.objectContaining({ feed_id: 1, saved: true })))
  const search = screen.getByPlaceholderText('搜索文章... ( / 聚焦)')
  fireEvent.change(search, { target: { value: 'needle' } })
  await waitFor(() => expect(api.searchArticles).toHaveBeenCalledWith('needle', 30))
  expect(saved.checked).toBe(true)
  fireEvent.change(search, { target: { value: '' } })
  await waitFor(() => expect(screen.getByTestId('location').textContent).toBe('/articles?feed_id=1'))
  expect(saved.checked).toBe(true)
  expect(localStorage.getItem('savedOnly')).toBe('true')
  expect(api.getArticles).toHaveBeenLastCalledWith(expect.objectContaining({ feed_id: 1, saved: true }))
})
