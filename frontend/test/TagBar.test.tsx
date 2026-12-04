import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import TagBar from '../src/components/TagBar'
import ArticleNote from '../src/components/ArticleNote'

const api = vi.hoisted(() => ({
  getArticleTags: vi.fn(), listTags: vi.fn(async () => []),
  addArticleTag: vi.fn(async () => {}), dismissSuggestion: vi.fn(async () => {}), removeArticleTag: vi.fn(),
}))
vi.mock('../src/api/client', () => api)
beforeEach(() => {
  vi.clearAllMocks()
  api.getArticleTags.mockResolvedValue({ source: { title: 'Feed' }, manual: [], suggestions: ['AI', '阅读'] })
})

describe('compact article tags', () => {
  it('collapses suggestions behind one pill and keeps adoption and dismissal available', async () => {
    render(<TagBar articleId={42} compact><button>记下想法</button></TagBar>)
    const toggle = await screen.findByRole('button', { name: 'AI 建议标签 (2)' })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText('AI', { exact: true })).toBeNull()
    expect(screen.queryByText('全部忽略')).toBeNull()
    expect(screen.getByRole('button', { name: '记下想法' }).parentElement).toBe(toggle.parentElement)
    fireEvent.click(toggle)
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    fireEvent.click(screen.getByText('AI', { exact: true }))
    await waitFor(() => expect(api.addArticleTag).toHaveBeenCalledWith(42, 'AI'))
    fireEvent.click(screen.getAllByTitle('忽略此建议')[0])
    await waitFor(() => expect(api.dismissSuggestion).toHaveBeenCalledWith(42, 'AI'))
    fireEvent.click(screen.getByRole('button', { name: '全部忽略' }))
    await waitFor(() => expect(api.dismissSuggestion).toHaveBeenCalledWith(42, '阅读'))
    fireEvent.click(toggle)
    expect(screen.queryByText('全部忽略')).toBeNull()
  })

  it('preserves the inline note if fetching tags fails', async () => {
    api.getArticleTags.mockRejectedValue(new Error('offline'))
    render(<TagBar articleId={42} compact><button>记下想法</button></TagBar>)
    await waitFor(() => expect(api.getArticleTags).toHaveBeenCalled())
    expect(screen.getByRole('button', { name: '记下想法' })).toBeTruthy()
  })

  it('preserves an open note draft when tags finish loading', async () => {
    let resolve!: (value: unknown) => void
    api.getArticleTags.mockReturnValue(new Promise(done => { resolve = done }))
    render(<TagBar articleId={42} compact><ArticleNote articleId={42} note="" onSaved={vi.fn()} /></TagBar>)
    fireEvent.click(screen.getByRole('button', { name: '记下想法' }))
    const input = screen.getByRole('textbox', { name: '我的随手记' }) as HTMLTextAreaElement
    fireEvent.change(input, { target: { value: '尚未保存的想法' } })
    await act(async () => resolve({ source: { title: 'Feed' }, manual: [], suggestions: ['AI'] }))
    expect(screen.getByRole('textbox', { name: '我的随手记' })).toBe(input)
    expect(input.value).toBe('尚未保存的想法')
  })
})
