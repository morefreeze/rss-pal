import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ClipPage from '../src/pages/ClipPage'
const mocks = vi.hoisted(() => ({
  getClip: vi.fn(),
  listTags: vi.fn(),
  markReadRange: vi.fn(),
  invalidateArticleDetail: vi.fn(),
}))
vi.mock('../src/api/client', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  getClip: mocks.getClip,
  listTags: mocks.listTags,
  markReadRange: mocks.markReadRange,
}))
vi.mock('../src/api/articleDetailCache', () => ({
  invalidateArticleDetail: mocks.invalidateArticleDetail,
}))
vi.mock('../src/hooks/useExposureTracking', () => ({
  useExposureTracking: () => ({ current: null }),
  reportClick: vi.fn(),
}))
vi.mock('../src/player/PlayerContext', () => ({
  usePlayer: () => ({ playArticle: vi.fn() }),
}))
const clip = {
  id: 10,
  feed_id: 4,
  title: '测试网摘',
  url: 'https://blog.example/10',
  published_at: null,
  fetched_at: '2026-10-26T00:00:00Z',
  manual_tags: [],
  effective_source: {
    kind: 'host',
    key: 'host:blog.example',
    title: 'blog.example',
  },
}
beforeEach(() => {
  vi.clearAllMocks()
  Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', { configurable: true, value: vi.fn() })
  sessionStorage.clear()
  mocks.listTags.mockResolvedValue([])
  mocks.getClip.mockResolvedValue({ items: [clip], total: 100 })
  mocks.markReadRange.mockResolvedValue({ count: 80, article_ids: [10, 90] })
})
describe('clip range reading', () => {
  it('keeps a continuation from a loaded later clip page through refresh', async () => {
    const clips = Array.from({length:40}, (_, i) => ({...clip, id:i+1, title:`Clip ${i+1}`}))
    mocks.getClip.mockImplementation(({limit, offset}:{limit:number;offset:number}) => Promise.resolve({items:clips.slice(offset, offset+limit), total:40}))
    mocks.markReadRange.mockResolvedValue({count:25, article_ids:clips.slice(0,25).map(a => a.id)})
    render(<MemoryRouter><ClipPage /></MemoryRouter>)
    fireEvent.click(await screen.findByRole('button', {name:/加载更多/}))
    await screen.findByText('Clip 26')
    const anchor = screen.getByText('Clip 25').closest('[data-article-card]')!
    fireEvent.click(anchor.closest('.article-read-surface')!.querySelector('button[aria-label="文章已读操作"]')!)
    fireEvent.click(screen.getByRole('menuitem', {name:'这篇及以上标记已读'}))
    await waitFor(() => expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalledTimes(1))
    expect(vi.mocked(HTMLElement.prototype.scrollIntoView).mock.instances[0]).toBe(screen.getByText('Clip 26').closest('[data-article-card]'))
    expect(screen.getByText('Clip 40')).toBeTruthy()
  })

  it('forwards the embedded feed and sort/checkbox scope and reloads after server range mutation', async () => {
    render(
      <MemoryRouter>
        <ClipPage
          restrictToFeedId={4}
          sortField="captured"
          sortDir="asc"
          unreadOnly
          savedOnly
        />
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByRole('button', { name: '文章已读操作' }))
    fireEvent.click(
      screen.getByRole('menuitem', { name: '这篇及以下标记已读' }),
    )
    await waitFor(() =>
      expect(mocks.markReadRange).toHaveBeenCalledWith({
        anchor_id: 10,
        direction: 'below',
        sort: 'captured',
        order: 'asc',
        feed_id: 4,
        clip: true,
        source: 'feed:4',
        tag_id: undefined,
        untagged: false,
        unread: true,
        saved: true,
      }),
    )
    await waitFor(() =>
      expect(
        mocks.getClip.mock.calls.filter(
          ([q]) => q.limit === 20 && q.offset === 0,
        ).length,
      ).toBe(2),
    )
    expect(mocks.invalidateArticleDetail).toHaveBeenCalledWith(90)
  })
  it('leaves the list in place and shows a failure message when marking fails', async () => {
    mocks.markReadRange.mockRejectedValue(new Error('offline'))
    const messages: string[] = []
    const listener = (e: Event) => messages.push((e as CustomEvent).detail.msg)
    window.addEventListener('show-toast', listener)
    try {
      render(
        <MemoryRouter>
          <ClipPage restrictToFeedId={4} />
        </MemoryRouter>,
      )
      fireEvent.click(
        await screen.findByRole('button', { name: '文章已读操作' }),
      )
      fireEvent.click(screen.getByRole('menuitem', { name: '这篇标记已读' }))
      await waitFor(() => expect(messages).toContain('标记已读失败，请重试'))
      expect(await screen.findByText('测试网摘')).toBeTruthy()
      expect(sessionStorage.getItem('readArticles')).toBeNull()
    } finally {
      window.removeEventListener('show-toast', listener)
    }
  })
})

it('shows zero-clip onboarding only for an unfiltered empty list', async () => {
  mocks.getClip.mockResolvedValue({items: [], total: 0})
  render(<MemoryRouter><ClipPage emptyState={<p>还没有网摘</p>} sortField="captured" sortDir="desc" /></MemoryRouter>)
  expect(await screen.findByText('还没有网摘')).toBeTruthy()
  expect(screen.queryByText('当前筛选条件下暂无网摘')).toBeNull()
})
it.each([{unreadOnly: true}, {savedOnly: true}, {restrictToFeedId: 4}])('shows filtered-empty for %j', async props => {
  mocks.getClip.mockResolvedValue({items: [], total: 0})
  render(<MemoryRouter><ClipPage {...props} emptyState={<p>还没有网摘</p>} /></MemoryRouter>)
  expect(await screen.findByText('当前筛选条件下暂无网摘')).toBeTruthy()
  expect(screen.queryByText('还没有网摘')).toBeNull()
})
it.each(['tag', 'untagged', 'source'])('does not show zero-clip onboarding for an empty %s selection', async kind => {
  mocks.listTags.mockResolvedValue([{id: 3, name: 'Empty tag', article_count: 0}])
  mocks.getClip.mockImplementation((params: {tag_ids?: number[]; untagged?: boolean; source?: string}) => Promise.resolve(
    params.tag_ids || params.untagged || params.source ? {items: [], total: 0} : {items: [clip], total: 1}
  ))
  render(<MemoryRouter><ClipPage emptyState={<p>还没有网摘</p>} /></MemoryRouter>)
  await screen.findByText('测试网摘')
  const name = kind === 'tag' ? /Empty tag/ : kind === 'untagged' ? /无 tag/ : /blog.example/
  fireEvent.click(await screen.findByRole('button', {name}))
  expect(await screen.findByText('当前筛选条件下暂无网摘')).toBeTruthy()
  expect(screen.queryByText('还没有网摘')).toBeNull()
})
