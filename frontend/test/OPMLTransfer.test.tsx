import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import OPMLTransfer from '../src/components/OPMLTransfer'

const api = vi.hoisted(() => ({ importFeedBatch: vi.fn(), exportOPML: vi.fn() }))
vi.mock('../src/api/client', () => api)
beforeEach(() => vi.resetAllMocks())
function upload(text: string) {
  fireEvent.change(screen.getByLabelText('导入 OPML 文件'), { target: { files: [{ size: text.length, text: async () => text }] } })
}
it('submits one batch, preserves titles, and retries only failed entries', async () => {
  let finish!: (value: unknown) => void
  api.importFeedBatch.mockImplementationOnce(() => new Promise(resolve => { finish = resolve }))
    .mockResolvedValueOnce([{ status: 'success' }])
  const changed = vi.fn().mockResolvedValue(undefined)
  render(<OPMLTransfer onImported={changed} />)
  upload('<opml><body><outline xmlUrl="https://existing.test/feed"/><outline title="My title" xmlUrl="https://new.test/feed"/><outline xmlUrl="https://new.test/feed"/><outline text="Retry" xmlUrl="https://retry.test/feed"/></body></opml>')
  await waitFor(() => expect(api.importFeedBatch).toHaveBeenCalledTimes(1))
  expect(screen.getByRole('progressbar')).toBeTruthy()
  expect(api.importFeedBatch.mock.calls[0][0]).toEqual([
    expect.objectContaining({ url: 'https://existing.test/feed' }),
    { url: 'https://new.test/feed', feed_type: 'rss', title: 'My title' },
    expect.objectContaining({ url: 'https://retry.test/feed' }),
  ])
  await act(async () => finish([{ status: 'duplicate' }, { status: 'success' }, { status: 'failed', reason: '额度不足' }]))
  await screen.findByText('成功 1 · 重复 2 · 失败 1')
  expect(screen.getByText(/额度不足/)).toBeTruthy()
  expect(screen.getByText(/最近 7 天.*300 篇/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '重试失败项' }))
  await screen.findByText('成功 2 · 重复 2 · 失败 0')
  expect(api.importFeedBatch).toHaveBeenCalledTimes(2)
  expect(api.importFeedBatch.mock.calls[1][0]).toEqual([expect.objectContaining({ url: 'https://retry.test/feed' })])
})
it('rejects malformed input without submitting subscriptions', async () => {
  render(<OPMLTransfer onImported={vi.fn()} />)
  upload('<opml><body><outline xmlUrl="https://x.test"/>')
  await screen.findByRole('alert')
  expect(api.importFeedBatch).not.toHaveBeenCalled()
})
it('exposes invalid URLs without sending them', async () => {
  api.importFeedBatch.mockResolvedValue([{ status: 'duplicate' }])
  render(<OPMLTransfer onImported={vi.fn()} />)
  upload('<opml><body><outline xmlUrl="https://race.test"/><outline xmlUrl="file:///etc/passwd"/></body></opml>')
  await screen.findByText('成功 0 · 重复 1 · 失败 1')
  expect(api.importFeedBatch.mock.calls[0][0]).toHaveLength(1)
  expect(screen.queryByRole('button', { name: '重试失败项' })).toBeNull()
})
it('retries an uncertain whole batch atomically', async () => {
  api.importFeedBatch.mockRejectedValueOnce(new Error('网络中断')).mockResolvedValueOnce([{ status: 'duplicate' }])
  render(<OPMLTransfer onImported={vi.fn()} />)
  upload('<opml><body><outline xmlUrl="https://uncertain.test/feed"/><outline xmlUrl="https://uncertain.test/feed"/></body></opml>')
  await screen.findByText('成功 0 · 重复 1 · 失败 1')
  fireEvent.click(screen.getByRole('button', { name: '重试失败项' }))
  await screen.findByText('成功 0 · 重复 2 · 失败 0')
  expect(api.importFeedBatch).toHaveBeenCalledTimes(2)
})
it('rejects an oversized file before reading it', async () => {
  render(<OPMLTransfer onImported={vi.fn()} />)
  const text = vi.fn()
  fireEvent.change(screen.getByLabelText('导入 OPML 文件'), { target: { files: [{ size: 6 * 1024 * 1024, text }] } })
  await screen.findByRole('alert')
  expect(text).not.toHaveBeenCalled()
  expect(api.importFeedBatch).not.toHaveBeenCalled()
})
