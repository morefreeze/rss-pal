import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import Layout from '../src/components/Layout'

vi.mock('../src/api/client', async importOriginal => ({
  ...await importOriginal<typeof import('../src/api/client')>(),
  getServerHealth: vi.fn().mockResolvedValue({ status: 'ok', version: 'test-backend' }),
  getUnreadCount: vi.fn().mockResolvedValue(0),
}))

type MediaListener = (event: MediaQueryListEvent) => void

function mockViewport({ width = 1440, height = 900 }: { width?: number; height?: number }) {
  let currentWidth = width
  let currentHeight = height
  const entries: Array<{ query: string; listeners: Set<MediaListener>; mql: MediaQueryList }> = []

  const evaluate = (query: string) => {
    const maxW = query.match(/\(max-width:\s*(\d+)px\)/)
    if (maxW) return currentWidth <= Number(maxW[1])
    const minH = query.match(/\(min-height:\s*(\d+)px\)/)
    if (minH) return currentHeight >= Number(minH[1])
    return false
  }

  const originalMatchMedia = window.matchMedia
  Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: currentWidth })
  Object.defineProperty(window, 'innerHeight', { configurable: true, writable: true, value: currentHeight })

  window.matchMedia = vi.fn((query: string): MediaQueryList => {
    const listeners = new Set<MediaListener>()
    const mql: MediaQueryList = {
      get matches() { return evaluate(query) },
      media: query,
      onchange: null,
      addListener: fn => listeners.add(fn as MediaListener),
      removeListener: fn => listeners.delete(fn as MediaListener),
      addEventListener: (_type, fn) => listeners.add(fn as MediaListener),
      removeEventListener: (_type, fn) => listeners.delete(fn as MediaListener),
      dispatchEvent: () => false,
    }
    entries.push({ query, listeners, mql })
    return mql
  })

  return {
    resize(next: { width?: number; height?: number }) {
      const prevMatches = entries.map(e => evaluate(e.query))
      if (next.width !== undefined) {
        currentWidth = next.width
        Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: currentWidth })
      }
      if (next.height !== undefined) {
        currentHeight = next.height
        Object.defineProperty(window, 'innerHeight', { configurable: true, writable: true, value: currentHeight })
      }
      act(() => {
        entries.forEach((entry, idx) => {
          const nextMatch = evaluate(entry.query)
          if (nextMatch !== prevMatches[idx]) {
            const event = { matches: nextMatch, media: entry.query } as MediaQueryListEvent
            entry.listeners.forEach(fn => fn(event))
          }
        })
        window.dispatchEvent(new Event('resize'))
      })
    },
    restore() {
      window.matchMedia = originalMatchMedia
    },
  }
}

function renderLayout(isAdmin = false) {
  return render(
    <MemoryRouter initialEntries={['/feeds']}>
      <Routes>
        <Route element={<Layout user={{ id: 1, username: 'reader', is_admin: isAdmin }} onLogout={() => {}} />}>
          <Route path="/feeds" element={<div>Feeds</div>} />
        </Route>
      </Routes>
    </MemoryRouter>,
  )
}

describe('sidebar secondary navigation (更多)', () => {
  let vp: ReturnType<typeof mockViewport> | null = null

  afterEach(() => {
    vp?.restore()
    vp = null
    localStorage.clear()
  })

  it('renders secondary items inline without 更多 toggle on tall viewports with expanded sidebar', () => {
    vp = mockViewport({ width: 1440, height: 800 })
    renderLayout(false)

    expect(document.querySelector('details.workspace-more')).toBeNull()
    expect(screen.queryByText('更多')).toBeNull()

    const moreNav = screen.getByRole('navigation', { name: '更多导航' })
    expect(moreNav.classList.contains('workspace-more-inline')).toBe(true)
    expect(within(moreNav).getByRole('link', { name: /订阅/ }).getAttribute('href')).toBe('/feeds')
    expect(within(moreNav).getByRole('link', { name: /兴趣/ }).getAttribute('href')).toBe('/interests')
    expect(within(moreNav).getByRole('link', { name: /统计/ }).getAttribute('href')).toBe('/stats')
    expect(within(moreNav).queryByRole('link', { name: /后台管理/ })).toBeNull()
  })

  it('includes 后台管理 inline for admins on tall viewports', () => {
    vp = mockViewport({ width: 1440, height: 760 })
    renderLayout(true)

    expect(document.querySelector('details.workspace-more')).toBeNull()
    const moreNav = screen.getByRole('navigation', { name: '更多导航' })
    expect(moreNav.classList.contains('workspace-more-inline')).toBe(true)
    expect(within(moreNav).getByRole('link', { name: /后台管理/ }).getAttribute('href')).toBe('/admin')
  })

  it('collapses secondary items inside details.workspace-more on short viewports', () => {
    vp = mockViewport({ width: 1440, height: 759 })
    renderLayout(false)

    const details = document.querySelector('details.workspace-more')
    expect(details).not.toBeNull()
    expect(document.querySelector('.workspace-more-inline')).toBeNull()
    expect(screen.getByText('更多')).toBeTruthy()
    const moreNav = screen.getByRole('navigation', { name: '更多导航' })
    expect(details!.contains(moreNav)).toBe(true)
    expect(within(moreNav).getByRole('link', { name: /订阅/ })).toBeTruthy()
  })

  it('keeps details.workspace-more when desktop sidebar is collapsed to rail even on tall viewports', () => {
    localStorage.setItem('reading-workspace-sidebar-collapsed', 'true')
    vp = mockViewport({ width: 1440, height: 900 })
    renderLayout(false)

    expect(document.querySelector('details.workspace-more')).not.toBeNull()
    expect(document.querySelector('.workspace-more-inline')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '展开侧栏' }))
    expect(document.querySelector('details.workspace-more')).toBeNull()
    expect(document.querySelector('.workspace-more-inline')).not.toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '收起侧栏' }))
    expect(document.querySelector('details.workspace-more')).not.toBeNull()
    expect(document.querySelector('.workspace-more-inline')).toBeNull()
  })

  it('dynamically switches between inline and collapsed when viewport height crosses 760px', () => {
    vp = mockViewport({ width: 1440, height: 800 })
    renderLayout(false)

    expect(document.querySelector('.workspace-more-inline')).not.toBeNull()
    expect(document.querySelector('details.workspace-more')).toBeNull()

    vp.resize({ height: 680 })
    expect(document.querySelector('.workspace-more-inline')).toBeNull()
    expect(document.querySelector('details.workspace-more')).not.toBeNull()

    vp.resize({ height: 820 })
    expect(document.querySelector('.workspace-more-inline')).not.toBeNull()
    expect(document.querySelector('details.workspace-more')).toBeNull()
  })
})
