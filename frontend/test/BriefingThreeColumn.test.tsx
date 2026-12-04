import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Outlet, Route, Routes, useParams } from 'react-router-dom'
import ReadingWorkspace from '../src/workspace/ReadingWorkspace'
import DailyPage from '../src/pages/DailyPage'
import WeeklyPage from '../src/pages/WeeklyPage'

const api = vi.hoisted(() => ({
  getDailyDigest: vi.fn(),
  getWeeklyDigest: vi.fn(),
  getBriefingIndex: vi.fn(),
  setBriefingLastTab: vi.fn().mockResolvedValue(undefined),
}))
vi.mock('../src/api/client', async original => ({ ...(await original<object>()), ...api }))

function viewport(width: number) {
  Object.defineProperty(window, 'innerWidth', { value: width, configurable: true })
  window.matchMedia = vi.fn().mockImplementation(query => ({
    matches: width <= Number(query.match(/\d+/)?.[0]),
    media: query,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }))
}

function MockArticleReader() {
  const { id } = useParams()
  return <article data-testid="mock-reader">正文 #{id}</article>
}

function renderWorkspace(initialPath: string) {
  return render(
    <MemoryRouter initialEntries={[initialPath]}>
      <Routes>
        <Route
          element={
            <ReadingWorkspace navigation={<nav />} account={null} footer={null}>
              <Outlet />
            </ReadingWorkspace>
          }
        >
          <Route path="/daily" element={<DailyPage />} />
          <Route path="/weekly" element={<WeeklyPage />} />
          <Route path="/articles/:id" element={<MockArticleReader />} />
        </Route>
      </Routes>
    </MemoryRouter>,
  )
}

const dailyDigest = (date: string, firstId: number) => ({
  requested_date: date,
  shown_date: date,
  mode: 'cached' as const,
  pending: false,
  intro_text: `这是 ${date} 的 AI 导语内容。`,
  articles: [
    {
      id: firstId,
      feed_id: 1,
      title: `${date} 第一篇精选`,
      url: `https://example.com/${firstId}`,
      content: '',
      published_at: `${date}T08:00:00Z`,
      summary_brief: `**核心观点**：${date} 第一篇摘要`,
      summary_detailed: '',
      fetched_at: `${date}T08:00:00Z`,
      feed_title: '技术周刊',
      word_count: 1200,
      reading_minutes: 5,
      manual_tags: [],
    },
    {
      id: firstId + 1,
      feed_id: 2,
      title: `${date} 第二篇精选`,
      url: `https://example.com/${firstId + 1}`,
      content: '',
      published_at: `${date}T09:00:00Z`,
      summary_brief: `${date} 第二篇摘要`,
      summary_detailed: '',
      fetched_at: `${date}T09:00:00Z`,
      feed_title: '工程博客',
      word_count: 800,
      reading_minutes: 3,
      manual_tags: [],
    },
  ],
})

const weeklyDigest = (weekStart: string, firstId: number) => ({
  week_start: weekStart,
  intro_text: `这是 ${weekStart} 当周的周报导语。`,
  pending: false,
  articles: [
    {
      id: firstId,
      feed_id: 1,
      title: `${weekStart} 周报第一篇`,
      url: `https://example.com/${firstId}`,
      content: '',
      published_at: `${weekStart}T08:00:00Z`,
      summary_brief: '周报文章摘要',
      summary_detailed: '',
      fetched_at: `${weekStart}T08:00:00Z`,
      feed_title: '深度评论',
      word_count: 2400,
      reading_minutes: 9,
      manual_tags: [],
    },
  ],
})

beforeEach(() => {
  vi.clearAllMocks()
  sessionStorage.clear()
  localStorage.clear()
  window.scrollTo = vi.fn()
  viewport(1440)
  api.getBriefingIndex.mockImplementation((type: 'daily' | 'weekly') => {
    if (type === 'daily') {
      return Promise.resolve({
        type: 'daily',
        today_label: '2026-12-04',
        pending_window_start: '2026-12-01',
        cached: ['2026-12-02', '2026-12-03'],
      })
    }
    return Promise.resolve({
      type: 'weekly',
      this_week_start: '2026-11-30',
      pending_window_start: '2026-11-23',
      cached: ['2026-11-16', '2026-11-23'],
    })
  })
  api.getDailyDigest.mockImplementation((date?: string) => {
    if (date === '2026-12-02') return Promise.resolve(dailyDigest('2026-12-02', 201))
    return Promise.resolve(dailyDigest('2026-12-03', 101))
  })
  api.getWeeklyDigest.mockImplementation((week?: string) => {
    if (week === '2026-11-16') return Promise.resolve(weeklyDigest('2026-11-16', 401))
    return Promise.resolve(weeklyDigest('2026-11-23', 301))
  })
})

afterEach(cleanup)

describe('Briefing three-column workspace', () => {
  it('auto-opens the first article on desktop, embeds inline calendar in left sidebar, and switches back to overview via 本期导语', async () => {
    renderWorkspace('/daily')

    // Auto-opens first article in the right reader column.
    expect((await screen.findByTestId('mock-reader')).textContent).toBe('正文 #101')

    // Left sidebar holds segmented tabs and inline calendar (no popover dialog).
    const sidebar = document.querySelector('.workspace-sidebar') as HTMLElement
    expect(within(sidebar).getByRole('tab', { name: '日报' }).getAttribute('aria-selected')).toBe('true')
    expect(within(sidebar).getByRole('region', { name: '选择日期' })).toBeTruthy()

    // Middle column highlights article #101 and shows pinned 本期导语 entry.
    const list = document.querySelector('.workspace-list') as HTMLElement
    const firstRow = within(list).getByText('2026-12-03 第一篇精选').closest('a')
    expect(firstRow?.getAttribute('data-selected')).toBe('true')

    // Clicking pinned 本期导语 switches right column to the magazine overview without bouncing back.
    fireEvent.click(within(list).getByRole('button', { name: /本期导语/ }))
    const overview = await screen.findByRole('article', { name: '本期简报概览' })
    expect(within(overview).getByText('这是 2026-12-03 的 AI 导语内容。')).toBeTruthy()
    expect(within(overview).getByRole('heading', { name: '本期精选目录' })).toBeTruthy()
    expect(screen.queryByTestId('mock-reader')).toBeNull()
  })

  it('returns to the briefing overview when clicking 返回本期简报 in the reader toolbar', async () => {
    renderWorkspace('/daily')
    expect((await screen.findByTestId('mock-reader')).textContent).toBe('正文 #101')

    fireEvent.click(screen.getByRole('button', { name: /返回本期简报/ }))
    const overview = await screen.findByRole('article', { name: '本期简报概览' })
    expect(within(overview).getByText('这是 2026-12-03 的 AI 导语内容。')).toBeTruthy()
    expect(screen.queryByTestId('mock-reader')).toBeNull()
  })

  it('switches to the previous issue from the middle stepper while reading and opens its first article', async () => {
    renderWorkspace('/daily')
    expect((await screen.findByTestId('mock-reader')).textContent).toBe('正文 #101')

    const prevBtn = screen.getByRole('button', { name: '上一期' }) as HTMLButtonElement
    await waitFor(() => expect(prevBtn.disabled).toBe(false))
    fireEvent.click(prevBtn)

    await waitFor(() => expect(screen.getByTestId('mock-reader').textContent).toBe('正文 #201'))
    expect(screen.getByText('2026-12-02 第一篇精选')).toBeTruthy()
  })

  it('renders a vertical newest-first week archive in the left sidebar for weekly briefings', async () => {
    renderWorkspace('/weekly')
    expect((await screen.findByTestId('mock-reader')).textContent).toBe('正文 #301')

    const sidebar = document.querySelector('.workspace-sidebar') as HTMLElement
    const weekList = within(sidebar).getByRole('list', { name: '近期周报' })
    const items = within(weekList).getAllByRole('listitem')
    expect(items.length).toBe(8)
    expect(items[0].textContent).toContain('本周')

    // Click an earlier cached week (2026-11-16 -> 11.16–11.22).
    const olderWeek = within(weekList).getByText('11.16–11.22').closest('button') as HTMLButtonElement
    await waitFor(() => expect(olderWeek.disabled).toBe(false))
    fireEvent.click(olderWeek)

    await waitFor(() => expect(screen.getByTestId('mock-reader').textContent).toBe('正文 #401'))
  })

  it('does not auto-open the reader on phone and exposes a popover calendar trigger', async () => {
    viewport(390)
    renderWorkspace('/daily')

    await screen.findByText('2026-12-03 第一篇精选')
    expect(screen.queryByTestId('mock-reader')).toBeNull()
    expect(screen.getByText('这是 2026-12-03 的 AI 导语内容。')).toBeTruthy()

    const calBtn = screen.getByRole('button', { name: '选择日期' })
    fireEvent.click(calBtn)
    expect(screen.getByRole('dialog', { name: '选择日期' })).toBeTruthy()
  })
})
