import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, useNavigate } from 'react-router-dom'
import { beforeEach, expect, it, vi } from 'vitest'
import SiteTraffic from '../src/components/SiteTraffic'

beforeEach(() => localStorage.clear())

function Navigation() {
  const navigate = useNavigate()
  return <>
    <button onClick={() => navigate('/articles/42?token=private')}>Article</button>
    <button onClick={() => navigate('/articles/42?sort=recent')}>Filter</button>
    <button onClick={() => navigate('/admin/monitoring')}>Admin</button>
  </>
}

it('counts route views with one anonymous visitor and no URL payload', async () => {
  localStorage.removeItem('rsspal.traffic.visitor')
  localStorage.setItem('token', 'local-test-session')
  const fetch = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', fetch)
  try {
    render(<MemoryRouter initialEntries={['/register?utm_source=private']}><SiteTraffic /><Navigation /></MemoryRouter>)
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1))
    fireEvent.click(screen.getByText('Article'))
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(3))
    fireEvent.click(screen.getByText('Filter'))
    fireEvent.click(screen.getByText('Admin'))
    const events = fetch.mock.calls.filter(([url]) => url === '/api/traffic/page-view').map(([url, options]) => {
      expect(url).toBe('/api/traffic/page-view')
      expect(options.credentials).toBe('omit')
      return JSON.parse(options.body)
    })
    expect(events[0]).toEqual({ event: expect.any(String), visitor: expect.any(String), source: 'campaign' })
    expect(events[1]).toEqual({ event: expect.any(String), visitor: events[0].visitor, source: 'internal' })
    expect(events[1].event).not.toBe(events[0].event)
  } finally {
    localStorage.removeItem('token')
    vi.unstubAllGlobals()
  }
})

it('excludes private route arrivals when the visitor has no session', async () => {
  localStorage.removeItem('token')
  const fetch = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', fetch)
  try {
    render(<MemoryRouter initialEntries={['/articles/42']}><SiteTraffic /></MemoryRouter>)
    expect(fetch).not.toHaveBeenCalled()
  } finally {
    vi.unstubAllGlobals()
  }
})

it.each(['/', '/share/token', '/packs', '/packs/chinese', '/packs/engineering', '/packs/product'])('records public page view and funnel on %s', path => {
  const request = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', request)
  try {
    render(<MemoryRouter initialEntries={[path]}><SiteTraffic /></MemoryRouter>)
    expect(request.mock.calls.map(([url]) => url)).toEqual(['/api/traffic/funnel', '/api/traffic/page-view'])
    expect(JSON.parse(request.mock.calls[0][1].body)).toMatchObject({ step: 'public_view', entry: path.startsWith('/share/') ? 'share' : 'landing' })
  } finally { vi.unstubAllGlobals() }
})

it('still classifies utm params accidentally placed after a URL hash as campaign', () => {
  const request = vi.fn().mockResolvedValue(new Response(null, { status: 204 }))
  vi.stubGlobal('fetch', request)
  try {
    render(<MemoryRouter initialEntries={['/#try-now?utm_source=github_opml']}><SiteTraffic /></MemoryRouter>)
    const pageView = request.mock.calls.find(([url]) => url === '/api/traffic/page-view')
    expect(pageView).toBeTruthy()
    expect(JSON.parse(pageView![1].body)).toMatchObject({ source: 'campaign' })
  } finally { vi.unstubAllGlobals() }
})
