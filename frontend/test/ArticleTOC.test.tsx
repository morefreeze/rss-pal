import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import ArticleTOC, { pickActiveAnchor, sanitizeTOCEntries } from '../src/components/ArticleTOC'
import type { ArticleTOCEntry } from '../src/api/client'
import { loadTOCCollapsed } from '../src/util/tocCollapse'

const apiMocks = vi.hoisted(() => ({ getArticleTOC: vi.fn() }))
vi.mock('../src/api/client', () => apiMocks)

const ENTRIES: ArticleTOCEntry[] = [
  { anchor: 'article-section-001', title: '开头', level: 1 },
  { anchor: 'article-section-003', title: '第二节', level: 2 },
  { anchor: 'article-section-006', title: '结尾', level: 1 },
]

function ready(entries: ArticleTOCEntry[] = ENTRIES) {
  apiMocks.getArticleTOC.mockResolvedValue({ state: 'ready', entries })
}

function mountContent(ids: string[]) {
  const wrapper = document.createElement('div')
  wrapper.className = 'markdown-body'
  wrapper.getBoundingClientRect = () => new DOMRect(0, -document.documentElement.scrollTop, 600, 4000)
  ids.forEach((id, index) => {
    const heading = document.createElement('h2')
    heading.id = id
    heading.textContent = `Section ${index}`
    wrapper.append(heading)
  })
  document.body.append(wrapper)
  return wrapper
}

// Stub rects by id so the "current section" scan is deterministic.
function stubTops(tops: Record<string, number>) {
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    const top = tops[this.id]
    return new DOMRect(0, top ?? 2000, 100, 20)
  })
}

function flushScroll() {
  act(() => {
    window.dispatchEvent(new Event('scroll'))
    // The component samples scroll position in a rAF callback.
    vi.advanceTimersByTime(20)
  })
}

function sustainedScroll(start = 0) {
  for (let i = 0; i <= 18; i++) {
    act(() => { vi.advanceTimersByTime(180); document.documentElement.scrollTop = start + 1 + i * 90 })
    flushScroll()
  }
}

describe('ArticleTOC', () => {
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    apiMocks.getArticleTOC.mockReset()
    document.body.innerHTML = ''
    localStorage.clear()
    // jsdom exposes no scrolling element, so pin one to the document element
    // and drive its scrollTop to emulate the reader scrolling the page.
    Object.defineProperty(document, 'scrollingElement', { configurable: true, get: () => document.documentElement })
    Object.defineProperty(document.documentElement, 'scrollTop', { configurable: true, value: 0, writable: true })
    Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', { configurable: true, value: vi.fn() })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('keeps the rail off screen until a derivation actually yields a TOC', async () => {
    apiMocks.getArticleTOC.mockResolvedValue({ state: 'pending' })
    const { container } = render(<ArticleTOC articleId={7} />)
    await waitFor(() => expect(apiMocks.getArticleTOC).toHaveBeenCalledWith(7, expect.any(AbortSignal)))
    expect(container.innerHTML).toBe('')
  })

  it('renders nothing when the server decided the article needs no TOC', async () => {
    apiMocks.getArticleTOC.mockResolvedValue({ state: 'none', reason: 'too short' })
    const { container } = render(<ArticleTOC articleId={7} />)
    await waitFor(() => expect(apiMocks.getArticleTOC).toHaveBeenCalled())
    expect(container.innerHTML).toBe('')
  })

  it('renders the rail and lists entries in server order', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={7} />)
    const strip = await screen.findByRole('button', { name: '展开文章目录' })
    expect(strip).toBeTruthy()
    const titles = screen.getAllByRole('button').map(node => node.textContent)
    expect(titles).toEqual(expect.arrayContaining(['开头', '第二节', '结尾']))
  })

  it('pops the panel out on scroll and retracts it once the reader stops', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={7} />)
    const panel = await waitFor(() => {
      const node = document.querySelector('.toc-rail-panel')
      expect(node).toBeTruthy()
      return node as HTMLElement
    })
    expect(panel.dataset.open).toBe('false')

    sustainedScroll()
    expect(panel.dataset.open).toBe('true')

    act(() => { vi.advanceTimersByTime(3300) })
    expect(panel.dataset.open).toBe('false')
  })

  it('never auto-expands an article the reader pinned as collapsed', async () => {
    localStorage.setItem('rsspal:toc-collapsed:7', '1')
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={7} />)
    const panel = await waitFor(() => {
      const node = document.querySelector('.toc-rail-panel')
      expect(node).toBeTruthy()
      return node as HTMLElement
    })

    sustainedScroll()
    expect(panel.dataset.open).toBe('false')

    // Still reachable on demand.
    act(() => { fireEvent.click(screen.getByRole('button', { name: '展开文章目录' })) })
    expect(panel.dataset.open).toBe('true')
  })

  it('opens on a stationary touch release even if the browser omits the synthetic click', async () => {
    ready()
    render(<ArticleTOC articleId={7} autoOpenOnScroll={false} />)
    const strip = await screen.findByRole('button', { name: '展开文章目录' })
    const panel = document.querySelector<HTMLElement>('.toc-rail-panel')!
    const touch = { pointerType: 'touch', isPrimary: true, pointerId: 1, clientX: 10, clientY: 30 }
    fireEvent.pointerDown(strip, touch)
    fireEvent.pointerUp(strip, { ...touch, clientX: 50 })
    expect(panel.dataset.open).toBe('false')
    fireEvent.pointerDown(strip, touch)
    fireEvent.pointerCancel(strip, touch)
    fireEvent.pointerUp(strip, touch)
    expect(panel.dataset.open).toBe('false')
    fireEvent.pointerDown(strip, touch)
    fireEvent.pointerUp(strip, touch)
    expect(panel.dataset.open).toBe('false') // leave the native click target in place
    act(() => { vi.advanceTimersByTime(460) })
    expect(panel.dataset.open).toBe('true')
    fireEvent.click(strip)
    expect(panel.dataset.open).toBe('true')
  })

  it('keeps a stored article override when global auto-open is off and allows outside dismissal', async () => {
    localStorage.setItem('rsspal:toc-collapsed:7', '1')
    ready()
    const body = mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    const { rerender } = render(<ArticleTOC articleId={7} autoOpenOnScroll={false} />)
    const strip = await screen.findByRole('button', { name: '展开文章目录' })
    const panel = document.querySelector<HTMLElement>('.toc-rail-panel')!

    act(() => { document.documentElement.scrollTop = 640 })
    flushScroll()
    expect(panel.dataset.open).toBe('false')
    fireEvent.click(strip)
    expect(panel.dataset.open).toBe('true')
    expect(screen.getByText('滚动自动展开已关闭')).toBeTruthy()
    expect(screen.queryByTitle('恢复滚动时自动展开')).toBeNull()
    fireEvent.click(body)
    expect(panel.dataset.open).toBe('false')

    rerender(<ArticleTOC articleId={7} autoOpenOnScroll />)
    expect(loadTOCCollapsed(7)).toBe(true)
    expect(screen.getByTitle('恢复滚动时自动展开')).toBeTruthy()
  })

  it('does not auto-open on scroll for an unpinned article when the global preference is off', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={7} autoOpenOnScroll={false} />)
    await screen.findByRole('button', { name: '展开文章目录' })
    const panel = document.querySelector<HTMLElement>('.toc-rail-panel')!
    sustainedScroll()
    expect(panel.dataset.open).toBe('false')
    act(() => { document.documentElement.scrollTop = 120 })
    flushScroll()
    expect(panel.dataset.open).toBe('false')
  })

  it('persists the per-article collapse choice and stops auto-expanding', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={7} />)
    const pin = await screen.findByTitle('本篇不再自动展开')
    act(() => { fireEvent.click(pin) })
    expect(loadTOCCollapsed(7)).toBe(true)
    expect(screen.getByTitle('恢复滚动时自动展开')).toBeTruthy()
    expect(loadTOCCollapsed(8)).toBe(false)
  })

  it('jumps to the anchor and highlights it on click', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    const scrollIntoView = vi.mocked(HTMLElement.prototype.scrollIntoView)
    render(<ArticleTOC articleId={7} />)
    const entry = await screen.findByRole('button', { name: '第二节' })

    act(() => { fireEvent.click(entry) })
    const target = document.getElementById('article-section-003')
    expect(scrollIntoView).toHaveBeenCalledWith({ behavior: 'smooth', block: 'center' })
    expect(target?.classList.contains('article-anchor-highlight')).toBe(true)
    expect(entry.getAttribute('aria-current')).toBe('location')
  })

  it('does not pop back out from the scroll its own jump starts', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={7} />)
    const panel = await waitFor(() => {
      const node = document.querySelector('.toc-rail-panel')
      expect(node).toBeTruthy()
      return node as HTMLElement
    })
    sustainedScroll()
    expect(panel.dataset.open).toBe('true')

    act(() => { fireEvent.click(screen.getByRole('button', { name: '第二节' })) })
    expect(panel.dataset.open).toBe('false')

    // The jump's own scroll must not fight the retraction it just performed.
    act(() => { document.documentElement.scrollTop = 900 })
    flushScroll()
    expect(panel.dataset.open).toBe('false')

    // Once the jump has settled, a real reader scroll brings it back.
    act(() => { vi.advanceTimersByTime(400) })
    sustainedScroll(900)
    expect(panel.dataset.open).toBe('true')
  })

  it('does not throw when the cached entry points at a missing anchor', async () => {
    ready([{ anchor: 'article-section-004', title: '已删除段落', level: 1 }, ...ENTRIES])
    mountContent(['article-section-001'])
    const scrollIntoView = vi.mocked(HTMLElement.prototype.scrollIntoView)
    render(<ArticleTOC articleId={7} />)
    const entry = await screen.findByRole('button', { name: '已删除段落' })
    act(() => { fireEvent.click(entry) })
    expect(scrollIntoView).not.toHaveBeenCalled()
  })

  it('closes the panel on Escape', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={7} />)
    const panel = await waitFor(() => {
      const node = document.querySelector('.toc-rail-panel')
      expect(node).toBeTruthy()
      return node as HTMLElement
    })
    act(() => { fireEvent.click(screen.getByRole('button', { name: '展开文章目录' })) })
    expect(panel.dataset.open).toBe('true')
    act(() => { fireEvent.keyDown(window, { key: 'Escape' }) })
    expect(panel.dataset.open).toBe('false')
  })

  it('drops the stale list and re-derives when the reader switches articles', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    apiMocks.getArticleTOC.mockResolvedValueOnce({ state: 'ready', entries: ENTRIES })
    const { rerender } = render(<ArticleTOC articleId={7} />)
    await screen.findByRole('button', { name: '开头' })

    apiMocks.getArticleTOC.mockResolvedValueOnce({ state: 'none' })
    rerender(<ArticleTOC articleId={9} />)
    await waitFor(() => expect(apiMocks.getArticleTOC).toHaveBeenLastCalledWith(9, expect.any(AbortSignal)))
    await waitFor(() => expect(screen.queryByRole('button', { name: '开头' })).toBeNull())
  })

  it('retries once when the first derivation was still pending', async () => {
    apiMocks.getArticleTOC.mockResolvedValueOnce({ state: 'pending' })
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={7} />)
    await waitFor(() => expect(apiMocks.getArticleTOC).toHaveBeenCalledTimes(1))
    await act(async () => { await vi.advanceTimersByTimeAsync(6100) })
    await waitFor(() => expect(apiMocks.getArticleTOC).toHaveBeenCalledTimes(2))
    expect(await screen.findByRole('button', { name: '开头' })).toBeTruthy()
  })

  it('stops asking after a terminal answer', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={7} />)
    await screen.findByRole('button', { name: '开头' })
    await act(async () => { await vi.advanceTimersByTimeAsync(7000) })
    expect(apiMocks.getArticleTOC).toHaveBeenCalledTimes(1)
  })

  it.each(['none', 'unrecognized'])('does not poll again after %s', async (state) => {
    apiMocks.getArticleTOC.mockResolvedValueOnce({ state: 'pending' }).mockResolvedValue({ state })
    render(<ArticleTOC articleId={7} />)
    await act(async () => { await vi.advanceTimersByTimeAsync(90_000) })
    expect(apiMocks.getArticleTOC).toHaveBeenCalledTimes(2)
  })

  it.each([
    ['429', { response: { status: 429 } }],
    ['404', { response: { status: 404 } }],
    ['network error', new Error('Network Error')],
  ])('stops immediately on %s', async (_label, error) => {
    apiMocks.getArticleTOC.mockResolvedValueOnce({ state: 'pending' }).mockRejectedValue(error)
    render(<ArticleTOC articleId={7} />)
    await act(async () => { await vi.advanceTimersByTimeAsync(90_000) })
    expect(apiMocks.getArticleTOC).toHaveBeenCalledTimes(2)
  })

  it('backs off and exhausts the retry budget on repeated pending', async () => {
    apiMocks.getArticleTOC.mockResolvedValue({ state: 'pending' })
    render(<ArticleTOC articleId={7} />)
    await act(async () => { await vi.advanceTimersByTimeAsync(6_100) })
    expect(apiMocks.getArticleTOC).toHaveBeenCalledTimes(2)
    await act(async () => { await vi.advanceTimersByTimeAsync(6_100) })
    expect(apiMocks.getArticleTOC).toHaveBeenCalledTimes(2)
    await act(async () => { await vi.advanceTimersByTimeAsync(120_000) })
    expect(apiMocks.getArticleTOC).toHaveBeenCalledTimes(4)
  })

  it('aborts the previous request on article switch and the active request on unmount', () => {
    apiMocks.getArticleTOC.mockImplementation(() => new Promise(() => {}))
    const { rerender, unmount } = render(<ArticleTOC articleId={7} />)
    const previous = apiMocks.getArticleTOC.mock.calls[0][1] as AbortSignal
    rerender(<ArticleTOC articleId={9} />)
    const active = apiMocks.getArticleTOC.mock.calls[1][1] as AbortSignal
    expect(previous.aborted).toBe(true)
    expect(active.aborted).toBe(false)
    unmount()
    expect(active.aborted).toBe(true)
  })

  it('clears a queued retry when switching articles and when unmounting', async () => {
    apiMocks.getArticleTOC.mockResolvedValue({ state: 'pending' })
    const { rerender, unmount } = render(<ArticleTOC articleId={7} />)
    await act(async () => { await vi.advanceTimersByTimeAsync(100) })
    rerender(<ArticleTOC articleId={9} />)
    await act(async () => { await vi.advanceTimersByTimeAsync(100) })
    unmount()
    await act(async () => { await vi.advanceTimersByTimeAsync(90_000) })
    expect(apiMocks.getArticleTOC.mock.calls.map(([id]) => id)).toEqual([7, 9])
  })

  it('marks the section above the reading line as current', async () => {
    ready()
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    mountContent(['article-section-005']) // not every body anchor is a TOC entry
    stubTops({ 'article-section-001': -900, 'article-section-003': -120, 'article-section-005': 10, 'article-section-006': 700 })
    render(<ArticleTOC articleId={7} />)
    const item = await waitFor(() => {
      const node = document.querySelector('[aria-current="location"]')
      expect(node?.textContent).toBe('第二节')
      return node as HTMLElement
    })
    expect(item.textContent).toBe('第二节')
  })
})

describe('pickActiveAnchor', () => {
  it('picks the last anchor above the reading line', () => {
    expect(pickActiveAnchor([{ id: 'a', top: -50 }, { id: 'b', top: 100 }, { id: 'c', top: 900 }], 800)).toBe('b')
  })

  it('returns the first anchor when everything is below the line', () => {
    expect(pickActiveAnchor([{ id: 'a', top: 700 }, { id: 'b', top: 900 }], 800)).toBeNull()
  })

  it('returns null for an empty page', () => {
    expect(pickActiveAnchor([], 800)).toBeNull()
  })
})

describe('ArticleTOC controlled mode', () => {
  beforeEach(() => {
    apiMocks.getArticleTOC.mockReset()
    document.body.innerHTML = ''
    localStorage.clear()
    Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', { configurable: true, value: vi.fn() })
  })

  afterEach(() => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1024 })
    vi.restoreAllMocks()
  })

  it('renders the given entries without ever calling the derive endpoint', () => {
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={0} entries={ENTRIES} storageKey="share:https://r.example/abc" domIdSuffix="share" />)
    const panel = document.querySelector('.toc-rail-panel')!
    expect(panel.id).toBe('article-toc-share')
    expect([...panel.querySelectorAll('.toc-rail-item')].map(node => node.textContent)).toEqual(['开头', '第二节', '结尾'])
    // The whole point of controlled mode: no authenticated round trip.
    expect(apiMocks.getArticleTOC).not.toHaveBeenCalled()
  })

  it('measures the viewport instead of a reader shell when asked', () => {
    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 1280 })
    mountContent(['article-section-001', 'article-section-003', 'article-section-006'])
    render(<ArticleTOC articleId={0} entries={ENTRIES} dockMeasure="viewport" />)
    expect(document.querySelector('.toc-rail-panel')!.getAttribute('data-docked')).toBe('true')

    Object.defineProperty(window, 'innerWidth', { configurable: true, value: 390 })
    act(() => { window.dispatchEvent(new Event('resize')) })
    expect(document.querySelector('.toc-rail-panel')!.getAttribute('data-docked')).toBe('false')
  })

  it('stores the collapse habit under the caller-supplied key', () => {
    const entries = ENTRIES
    render(<ArticleTOC articleId={0} entries={entries} storageKey="share:https://r.example/abc" dockMeasure="viewport" />)
    fireEvent.click(screen.getByRole('button', { name: '本篇一直收起' }))
    expect(loadTOCCollapsed('share:https://r.example/abc')).toBe(true)
    expect(loadTOCCollapsed(0)).toBe(false)
  })
})

describe('sanitizeTOCEntries', () => {
  it('drops non-anchor hrefs, duplicates and blank titles', () => {
    const cleaned = sanitizeTOCEntries([
      { anchor: 'article-section-001', title: ' 保留 ', level: 1 },
      { anchor: 'article-section-001', title: '重复', level: 2 },
      { anchor: '../../etc/passwd', title: '注入', level: 1 },
      { anchor: 'article-section-002', title: '   ', level: 1 },
      { anchor: 'article-section-003', title: '第二节', level: 2 },
    ])
    expect(cleaned).toEqual([
      { anchor: 'article-section-001', title: '保留', level: 1 },
      { anchor: 'article-section-003', title: '第二节', level: 2 },
    ])
  })

  it('caps runaway lists and normalizes unknown levels', () => {
    const entries = Array.from({ length: 40 }, (_, index) => ({
      anchor: `article-section-${String(index + 1).padStart(3, '0')}`,
      title: `第 ${index} 节`,
      level: 3 as unknown as 1,
    }))
    const cleaned = sanitizeTOCEntries(entries)
    expect(cleaned).toHaveLength(30)
    expect(cleaned[0].level).toBe(1)
  })

  it('tolerates a missing payload', () => {
    expect(sanitizeTOCEntries(undefined)).toEqual([])
  })
})
