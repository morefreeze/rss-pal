import { StrictMode } from 'react'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import StarterPacksPage from '../src/pages/StarterPacksPage'
import FeedListPage from '../src/pages/FeedListPage'
import { buildPacksOPML, starterPacks } from '../src/data/starterPacks'
import { importStarterPack, normalizeFeedURL } from '../src/utils/starterPackImport'
import { getRoutePageTitle } from '../src/utils/pageTitle'

const mocks = vi.hoisted(() => ({ getFeeds: vi.fn(), importFeedBatch: vi.fn(), fetchFeedNow: vi.fn(), getArticles: vi.fn(), emitFunnel: vi.fn(), emitFunnelOnce: vi.fn(), markCurrentUserActivated: vi.fn() }))
vi.mock('../src/api/client', async importOriginal => ({ ...await importOriginal<typeof import('../src/api/client')>(), ...mocks }))
vi.mock('../src/utils/funnel', () => mocks)
vi.mock('../src/utils/activationState', () => mocks)
vi.mock('../src/api/feedCatalog', () => ({ listFeedCatalog: vi.fn().mockResolvedValue([]) }))
vi.mock('../src/api/sourceDirectory', () => ({ getSourceDirectory: vi.fn().mockResolvedValue(null) }))
vi.mock('../src/components/OPMLTransfer', () => ({ default: () => null }))
vi.mock('../src/components/SourceDirectory', () => ({ default: () => null }))

const pack = starterPacks[1]
const existing = pack.feeds.map((feed, index) => ({ ...feed, id: index + 1, feed_type: 'rss', is_active: true, created_at: '2026-12-01', last_fetched_at: null }))
function signIn(id = 1) { localStorage.setItem('token', 'synthetic'); localStorage.setItem('user', JSON.stringify({ id })) }
function Location() {
  const location = useLocation(), navigate = useNavigate()
  return <><output data-testid="location">{location.pathname}{location.search}{location.hash}</output><button onClick={() => navigate('/feeds?view=other')}>change feed view</button><button onClick={() => navigate('/feeds')}>return to feeds</button></>
}
function renderPage(path = '/packs', strict = false) {
  const tree = <MemoryRouter initialEntries={[path]}><Location /><Routes>
    <Route path="/packs" element={<StarterPacksPage />} /><Route path="/packs/:slug" element={<StarterPacksPage />} />
    <Route path="/feeds" element={<FeedListPage />} /><Route path="/articles/:id" element={<p>first article destination</p>} />
    <Route path="/register" element={<p>registration destination</p>} />
  </Routes></MemoryRouter>
  return render(strict ? <StrictMode>{tree}</StrictMode> : tree)
}
beforeEach(() => {
  localStorage.clear(); vi.resetAllMocks()
  mocks.getFeeds.mockResolvedValue([])
  mocks.importFeedBatch.mockImplementation(async (entries: { url: string }[]) => entries.map(({ url }) => ({ status: 'success', feed: { id: pack.feeds.findIndex(feed => feed.url === url) + 1, url } })))
  mocks.fetchFeedNow.mockResolvedValue({ new_articles: 0 })
  mocks.getArticles.mockResolvedValue([])
})
afterEach(() => vi.unstubAllGlobals())

it('renders all six verified packs and twenty-four source previews publicly', () => {
  renderPage()
  expect(screen.getAllByRole('button', { name: '一键订阅这组源' })).toHaveLength(starterPacks.length)
  expect(screen.getAllByRole('link', { name: /查看详情/ }).map(link => link.getAttribute('href'))).toEqual(starterPacks.map(item => `/packs/${item.id}`))
  for (const item of starterPacks) for (const feed of item.feeds) expect(screen.getByText(feed.title)).toBeTruthy()
  expect(mocks.getFeeds).not.toHaveBeenCalled()
})

it('builds valid OPML 2.0 export for all curated packs without login', () => {
  const xml = buildPacksOPML(starterPacks)
  expect(xml).toContain('<opml version="2.0">')
  for (const item of starterPacks) {
    expect(xml).toContain(`text="${item.title}"`)
    for (const feed of item.feeds) {
      expect(xml).toContain(`xmlUrl="${feed.url}"`)
    }
  }
})

it.each(starterPacks)('preserves the public CTA and auth navigation intent for $id', async item => {
  renderPage(`/packs/${item.id}`)
  expect(getRoutePageTitle(`/packs/${item.id}`)).toBe(item.title)
  expect(screen.getByRole('link', { name: '登录' }).getAttribute('href')).toBe(`/login?intent=pack&pack=${item.id}`)
  fireEvent.click(screen.getByRole('button', { name: `一键订阅这组源（${item.feeds.length} 个来源）` }))
  expect(screen.getByTestId('location').textContent).toBe(`/register?intent=pack&pack=${item.id}`)
  expect(mocks.emitFunnel).toHaveBeenCalledWith('cta_click', 'landing')
  expect(mocks.importFeedBatch).not.toHaveBeenCalled()
})

it('copies a canonical pack URL with accessible feedback', async () => {
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
  renderPage('/packs/engineering')
  fireEvent.click(screen.getByRole('button', { name: '复制合集链接' }))
  await screen.findByText('合集链接已复制')
  expect(writeText).toHaveBeenCalledWith('https://rss.morefreeze.top/packs/engineering')
})

it('recovers from an unknown slug without offering an invalid subscription', () => {
  renderPage('/packs/unknown')
  expect(screen.getByRole('heading', { name: '未找到这个订阅合集' })).toBeTruthy()
  expect(screen.getByRole('link', { name: '浏览精选合集' }).getAttribute('href')).toBe('/packs')
  expect(screen.queryByRole('button', { name: /一键订阅/ })).toBeNull()
})

it('imports in place and makes repeated imports idempotent with normalized URLs', async () => {
  signIn(); renderPage('/packs/engineering')
  fireEvent.click(screen.getByRole('button', { name: `一键订阅这组源（${pack.feeds.length} 个来源）` }))
  await screen.findByText(`已订阅「AI 与工程前沿」中的 ${pack.feeds.length} 个来源，跳过 0 个已订阅来源`)
  expect(mocks.importFeedBatch).toHaveBeenCalledTimes(1)
  expect(mocks.emitFunnelOnce).toHaveBeenCalledWith('first_subscribe')
  expect(mocks.markCurrentUserActivated).toHaveBeenCalled()
  mocks.getFeeds.mockResolvedValue(existing.map(feed => ({ ...feed, url: feed.url.replace(/\/$/, '') + '#ignored' })))
  fireEvent.click(screen.getByRole('button', { name: `一键订阅这组源（${pack.feeds.length} 个来源）` }))
  await screen.findByText('这组来源你已全部订阅')
  expect(mocks.importFeedBatch).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('link', { name: '进入阅读台 →' }).getAttribute('href')).toBe('/articles')
})

it('skips existing sources, isolates failures, and does not activate existing subscribers', async () => {
  signIn(); mocks.getFeeds.mockResolvedValue([existing[0]])
  mocks.importFeedBatch.mockResolvedValueOnce([{ status: 'failed' }, ...existing.slice(2).map(feed => ({ status: 'success', feed }))])
  const result = await importStarterPack(pack)
  expect(result).toMatchObject({ added: 2, skipped: 1, failed: 1, cancelled: false })
  expect(mocks.importFeedBatch.mock.calls[0][0].map(({ url }: { url: string }) => url)).toEqual(pack.feeds.slice(1).map(feed => feed.url))
  expect(mocks.emitFunnelOnce).not.toHaveBeenCalled()
  expect(normalizeFeedURL(' HTTPS://GITHUB.BLOG:443/feed/#fragment ')).toBe('https://github.blog/feed')
})

it('reconciles a concurrent subscription instead of reporting duplicate failure', async () => {
  signIn(); mocks.getFeeds.mockResolvedValueOnce([]).mockResolvedValue(existing)
  mocks.importFeedBatch.mockRejectedValue(new Error('already subscribed'))
  expect(await importStarterPack(pack)).toMatchObject({ added: 0, skipped: pack.feeds.length, failed: 0 })
})

it('serializes concurrent imports and re-reads server subscriptions', async () => {
  signIn()
  const feeds: typeof existing = []
  mocks.getFeeds.mockImplementation(async () => [...feeds])
  mocks.importFeedBatch.mockImplementation(async (entries: { url: string }[]) => entries.map(({ url }) => { const feed = existing.find(item => item.url === url)!; feeds.push(feed); return { status: 'success', feed } }))
  const results = await Promise.all([importStarterPack(pack), importStarterPack(pack)])
  expect(results.map(result => [result.added, result.skipped])).toEqual([[pack.feeds.length, 0], [0, pack.feeds.length]])
  expect(mocks.importFeedBatch).toHaveBeenCalledTimes(1)
})

it.each(['list', 'add', 'fetch'])('stops requests and UI side effects after account switch during %s', async stage => {
  signIn()
  let release!: (value: unknown) => void
  const deferred = new Promise(resolve => { release = resolve })
  const target = stage === 'list' ? mocks.getFeeds : stage === 'add' ? mocks.importFeedBatch : mocks.fetchFeedNow
  target.mockReturnValueOnce(deferred)
  const job = importStarterPack(pack)
  await waitFor(() => expect(target).toHaveBeenCalled())
  signIn(2)
  release(stage === 'list' ? [] : existing[0])
  expect((await job).cancelled).toBe(true)
  if (stage === 'list') expect(mocks.importFeedBatch).not.toHaveBeenCalled()
  if (stage === 'add') { expect(mocks.importFeedBatch).toHaveBeenCalledTimes(1); expect(mocks.markCurrentUserActivated).not.toHaveBeenCalled() }
  expect(mocks.getArticles).not.toHaveBeenCalled()
})

it('does not continue a batch after the page unmounts', async () => {
  signIn(); let release!: (value: unknown) => void
  mocks.importFeedBatch.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
  const view = renderPage('/packs/engineering')
  fireEvent.click(screen.getByRole('button', { name: `一键订阅这组源（${pack.feeds.length} 个来源）` }))
  await waitFor(() => expect(mocks.importFeedBatch).toHaveBeenCalledTimes(1))
  view.unmount()
  await act(async () => release(existing[0]))
  expect(mocks.importFeedBatch).toHaveBeenCalledTimes(1)
  expect(mocks.fetchFeedNow).not.toHaveBeenCalled()
})

it('clears a cancelled import after same-route navigation and allows retry', async () => {
  signIn(); let release!: (value: unknown) => void
  mocks.importFeedBatch.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
  renderPage('/packs')
  const subscribe = screen.getAllByRole('button', { name: '一键订阅这组源' })[1] as HTMLButtonElement
  fireEvent.click(subscribe)
  await waitFor(() => expect(mocks.importFeedBatch).toHaveBeenCalledTimes(1))
  fireEvent.click(screen.getByRole('link', { name: '精选订阅合集' }))
  await act(async () => release(existing[0]))
  await waitFor(() => expect(subscribe.disabled).toBe(false))
  expect(subscribe.textContent).toBe('一键订阅这组源')
  expect(screen.queryByText(/已订阅「/)).toBeNull()
  expect(mocks.importFeedBatch).toHaveBeenCalledTimes(1)
  expect(mocks.fetchFeedNow).not.toHaveBeenCalled()
  mocks.getFeeds.mockResolvedValue([existing[0]])
  fireEvent.click(subscribe)
  await screen.findByText(`已订阅「AI 与工程前沿」中的 ${pack.feeds.length - 1} 个来源，跳过 1 个已订阅来源`)
  expect(mocks.importFeedBatch).toHaveBeenCalledTimes(2)
})

it('keeps partial import feedback with retry and article links on the feed page', async () => {
  signIn()
  mocks.importFeedBatch.mockResolvedValueOnce([{ status: 'success', feed: existing[0] }, { status: 'failed' }, ...existing.slice(2).map(feed => ({ status: 'success', feed }))])
  mocks.getArticles.mockResolvedValue([{ id: 42 }])
  renderPage('/feeds?pack=engineering')
  await screen.findByText(`已订阅「AI 与工程前沿」中的 ${pack.feeds.length - 1} 个来源，跳过 0 个已订阅来源；1 个来源暂未成功，请重试。`)
  await waitFor(() => expect(mocks.getArticles).toHaveBeenCalled())
  expect(screen.getByTestId('location').textContent).toBe('/feeds')
  expect(screen.getByRole('link', { name: '重试这个合集' }).getAttribute('href')).toBe('/packs/engineering')
  expect(screen.getByRole('link', { name: '进入阅读台 →' }).getAttribute('href')).toBe('/articles/42')
})

it('consumes post-auth pack intent once in StrictMode and opens an article even when fetch adds zero', async () => {
  signIn(); mocks.getArticles.mockResolvedValue([{ id: 42 }])
  renderPage('/feeds?pack=engineering', true)
  await screen.findByText('first article destination')
  expect(screen.getByTestId('location').textContent).toBe('/articles/42')
  expect(mocks.importFeedBatch).toHaveBeenCalledTimes(1)
})

it('strips the intent while preserving other URL state and shows a slow-fetch success summary', async () => {
  signIn(); renderPage('/feeds?pack=engineering&view=all#opml')
  await screen.findByText(`已订阅「AI 与工程前沿」中的 ${pack.feeds.length} 个来源，跳过 0 个已订阅来源`)
  expect(screen.getByTestId('location').textContent).toBe('/feeds?view=all#opml')
  expect(screen.getByRole('link', { name: '进入阅读台 →' }).getAttribute('href')).toBe('/articles')
})

it('does not resume an old import or redirect after leaving and returning to the same feed URL', async () => {
  signIn(); let release!: (value: unknown) => void
  mocks.fetchFeedNow.mockReturnValueOnce(new Promise(resolve => { release = resolve }))
  mocks.getArticles.mockResolvedValue([{ id: 42 }])
  renderPage('/feeds?pack=engineering')
  await waitFor(() => expect(mocks.fetchFeedNow).toHaveBeenCalledTimes(1))
  fireEvent.click(screen.getByRole('button', { name: 'change feed view' }))
  fireEvent.click(screen.getByRole('button', { name: 'return to feeds' }))
  await act(async () => release({ new_articles: 1 }))
  expect(mocks.getArticles).not.toHaveBeenCalled()
  expect(screen.getByTestId('location').textContent).toBe('/feeds')
})

it.each(['unknown', 'engineering&pack=product', '%ZZ'])('rejects invalid post-auth pack input %s', async query => {
  signIn(); renderPage(`/feeds?pack=${query}`)
  await screen.findByText('未找到这个订阅合集，请浏览精选合集重新选择。')
  expect(mocks.importFeedBatch).not.toHaveBeenCalled()
  expect(screen.getByTestId('location').textContent).toBe('/feeds')
})
