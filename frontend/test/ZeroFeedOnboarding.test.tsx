import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { Link, MemoryRouter, useLocation } from 'react-router-dom'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import ZeroFeedOnboarding from '../src/components/ZeroFeedOnboarding'
import StarterSamplePreview from '../src/components/StarterSamplePreview'
import { starterPacks } from '../src/data/starterPacks'
const api = vi.hoisted(() => ({ addFeed: vi.fn(), importFeedBatch: vi.fn(), fetchFeedNow: vi.fn(), getArticles: vi.fn() }))
vi.mock('../src/api/client', () => api)
function Location() { return <output>{useLocation().pathname}</output> }
function view() { return render(<MemoryRouter initialEntries={['/articles']}><Location /><Link to="/settings">离开</Link><ZeroFeedOnboarding /></MemoryRouter>) }
beforeEach(() => {
  vi.resetAllMocks(); localStorage.clear()
  localStorage.setItem('token', 'test'); localStorage.setItem('user', JSON.stringify({ id: 19 }))
  api.importFeedBatch.mockImplementation(async (entries: { url: string }[]) => entries.map(({ url }) => ({ status: 'success', feed: { id: starterPacks.flatMap(pack => pack.feeds).findIndex(feed => feed.url === url) + 1 } })))
  api.fetchFeedNow.mockResolvedValue({ new_articles: 1 })
  api.getArticles.mockResolvedValue([{ id: 42 }])
})
afterEach(() => vi.useRealTimers())
it('shows all curated packs and changes selection without subscribing', () => {
  view()
  for (const pack of starterPacks) expect(screen.getByRole('button', { name: pack.title })).toBeTruthy()
  expect(screen.getAllByRole('checkbox').every(box => (box as HTMLInputElement).checked)).toBe(true)
  fireEvent.click(screen.getByLabelText(/少数派/))
  expect(screen.getByRole('button', { name: '确认订阅所选来源 (3)' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'AI 与工程前沿' }))
  expect(screen.getByRole('button', { name: '确认订阅所选来源 (4)' })).toBeTruthy()
  expect(screen.getByLabelText(/The GitHub Blog/)).toBeTruthy()
  expect(api.importFeedBatch).not.toHaveBeenCalled()
})
it('subscribes only checked sources on explicit confirmation and opens the first article once', async () => {
  view()
  fireEvent.click(screen.getByLabelText(/少数派/))
  fireEvent.click(screen.getByRole('button', { name: '确认订阅所选来源 (3)' }))
  await screen.findByText('/articles/42')
  expect(api.importFeedBatch).toHaveBeenCalledTimes(1)
  expect(api.importFeedBatch.mock.calls[0][0]).toHaveLength(3)
  expect(api.importFeedBatch.mock.calls[0][0]).not.toContainEqual({ url: 'https://sspai.com/feed' })
  expect(api.addFeed).not.toHaveBeenCalled()
  expect(api.fetchFeedNow).toHaveBeenCalledTimes(3)
  expect(api.getArticles).toHaveBeenCalledWith({ feed_id: 1, limit: 1 })
  expect(localStorage.getItem('rsspal:activated:19')).toBe('1')
})
it('keeps a persistent actionable fallback when fetch returns no articles', async () => {
  vi.useFakeTimers()
  api.fetchFeedNow.mockResolvedValue({ new_articles: 0 }); api.getArticles.mockResolvedValue([])
  view()
  fireEvent.click(screen.getByRole('button', { name: '确认订阅所选来源 (4)' }))
  await act(async () => { await vi.advanceTimersByTimeAsync(0) })
  expect(screen.getByText('已为你添加 4 个订阅，正在后台抓取首篇文章…')).toBeTruthy()
  await act(async () => { await vi.advanceTimersByTimeAsync(60000) })
  expect(screen.getByRole('link', { name: '查看文章列表' })).toBeTruthy()
  expect(screen.getByRole('link', { name: '去订阅管理添加其他源' })).toBeTruthy()
})
it('opens a fast source without waiting for a slow or failed source', async () => {
  api.importFeedBatch.mockResolvedValueOnce([{ status: 'failed' }, ...[2, 3, 4].map(id => ({ status: 'success', feed: { id } }))])
  api.fetchFeedNow.mockImplementation(id => id === 2 ? new Promise(() => {}) : Promise.resolve({ new_articles: 1 }))
  view()
  fireEvent.click(screen.getByRole('button', { name: '确认订阅所选来源 (4)' }))
  await screen.findByText('/articles/42')
})
it('falls back after a stalled fetch and does not navigate after leaving the flow', async () => {
  vi.useFakeTimers()
  api.fetchFeedNow.mockReturnValue(new Promise(() => {}))
  api.getArticles.mockResolvedValue([])
  view()
  fireEvent.click(screen.getByRole('button', { name: '确认订阅所选来源 (4)' }))
  await act(async () => { await vi.advanceTimersByTimeAsync(12001) })
  expect(screen.getByText('已为你添加 4 个订阅，正在后台抓取首篇文章…')).toBeTruthy()
})
it('does not redirect after the user navigates elsewhere', async () => {
  let resolve!: (result: { new_articles: number }) => void
  api.fetchFeedNow.mockReturnValue(new Promise(done => { resolve = done }))
  view()
  fireEvent.click(screen.getByRole('button', { name: '确认订阅所选来源 (4)' }))
  await waitFor(() => expect(api.fetchFeedNow).toHaveBeenCalledTimes(4))
  fireEvent.click(screen.getByText('离开'))
  await act(async () => resolve({ new_articles: 1 }))
  expect(screen.getByText('/settings')).toBeTruthy()
})
it('switches the built-in sample between Chinese points and the original excerpt', () => {
  render(<StarterSamplePreview />)
  expect(screen.getByText(/注意力机制让模型/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '原文摘录' }))
  expect(screen.getByText(/Attention is, to some extent/)).toBeTruthy()
  expect(screen.queryByText(/注意力机制让模型/)).toBeNull()
})
