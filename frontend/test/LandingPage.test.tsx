import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { fireEvent, render, screen, within } from '@testing-library/react'
import axios from 'axios'
import { MemoryRouter, Outlet, useLocation } from 'react-router-dom'
import { beforeEach, expect, it, vi } from 'vitest'
import { AppRoutes } from '../src/App'
import { isLoggedIn } from '../src/api/client'
import { landingSamples } from '../src/data/landingSamples'
import { clearPendingTryArticle, readPendingTryArticle } from '../src/utils/tryArticleHandoff'

vi.mock('../src/api/client', async importOriginal => ({
  ...await importOriginal<typeof import('../src/api/client')>(),
  isLoggedIn: vi.fn(() => false),
}))
vi.mock('../src/hooks/useConnectionKeepAlive', () => ({ useConnectionKeepAlive: vi.fn() }))
vi.mock('../src/components/Layout', () => ({ default: () => <Outlet /> }))
vi.mock('../src/pages/ArticleListPage', () => ({ default: () => <p>Private articles</p> }))
vi.mock('../src/pages/LoginPage', () => ({ default: () => <p>Login required</p> }))

function Path() { return <output data-testid="path">{useLocation().pathname}</output> }
function view(path = '/') {
  render(<MemoryRouter initialEntries={[path]}><Path /><AppRoutes user={null} onLogin={vi.fn()} onLogout={vi.fn()} /></MemoryRouter>)
}
beforeEach(() => { clearPendingTryArticle(); vi.mocked(isLoggedIn).mockReturnValue(false) })

it('offers an anonymous showcase, working sample switches, original text and registration CTAs', () => {
  view()
  expect(screen.getByTestId('path').textContent).toBe('/')
  expect(screen.getByRole('heading', { level: 1 }).textContent).toContain('30 秒')
  expect(screen.getAllByRole('link', { name: /免费开始使用/ }).every(link => link.getAttribute('href') === '/register')).toBe(true)
  expect(screen.getByRole('link', { name: /浏览 6 组精选源/ }).getAttribute('href')).toBe('/packs')
  expect(screen.getByLabelText('输入文章链接')).toBeTruthy()
  const choices = within(screen.getByRole('group', { name: '选择样例文章' })).getAllByRole('button')
  expect(choices).toHaveLength(3)
  const preview = within(screen.getByRole('article', { name: '样例预览' }))
  for (const [index, sample] of landingSamples.entries()) {
    fireEvent.click(choices[index])
    expect(choices[index].getAttribute('aria-pressed')).toBe('true')
    expect(preview.getByRole('heading', { name: sample.title })).toBeTruthy()
    expect(preview.getByText(sample.conclusion)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '原文对照' }))
    expect(preview.getByText(sample.excerpt)).toBeTruthy()
    expect(preview.getByRole('link', { name: /阅读完整原文/ }).getAttribute('href')).toBe(sample.url)
    fireEvent.click(screen.getByRole('button', { name: 'AI 中文要点' }))
    expect(preview.getByText('适合谁读')).toBeTruthy()
  }
  expect(screen.getByRole('link', { name: /免费注册并添加来源/ }).getAttribute('href')).toBe('/register')
})

it('lets anonymous visitors try summarizing a live URL and hands off capture CTA + sessionStorage', async () => {
  const postSpy = vi.spyOn(axios, 'post').mockResolvedValueOnce({
    data: {
      url: 'https://paulgraham.com/read.html',
      title: 'The Need to Read',
      source_host: 'paulgraham.com',
      summary_brief: '阅读不仅获取信息，更塑造清晰思考的能力。',
      summary_detailed: '- 好写作来自好阅读\n- 挑自己真正关心的主题',
      word_count: 900,
      reading_minutes: 2,
      cached: false,
    },
  })
  view()
  fireEvent.click(screen.getByRole('button', { name: /Paul Graham · How to Read/ }))
  expect(await screen.findByRole('heading', { name: 'The Need to Read' })).toBeTruthy()
  expect(screen.getByText(/阅读不仅获取信息/)).toBeTruthy()
  expect(screen.getByRole('link', { name: /免费注册并保存这篇到阅读台/ }).getAttribute('href'))
    .toBe('/register?intent=capture&source=https%3A%2F%2Fpaulgraham.com%2Fread.html')
  expect(screen.getByRole('link', { name: '订阅此站点' }).getAttribute('href'))
    .toBe('/register?intent=subscribe&source=https%3A%2F%2Fpaulgraham.com%2Fread.html')
  expect(readPendingTryArticle()).toBe('https://paulgraham.com/read.html')
  postSpy.mockRestore()
})

it('redirects the authenticated root to articles', () => {
  vi.mocked(isLoggedIn).mockReturnValue(true)
  view()
  expect(screen.getByTestId('path').textContent).toBe('/articles')
  expect(screen.getByText('Private articles')).toBeTruthy()
  expect(screen.queryByRole('group', { name: '选择样例文章' })).toBeNull()
})

it.each(['/articles', '/feeds', '/settings', '/interests', '/stats', '/admin'])('keeps %s private', path => {
  view(path)
  expect(screen.getByTestId('path').textContent).toBe('/login')
  expect(screen.getByText('Login required')).toBeTruthy()
})

it('matches the logged-in ReadingWorkspace default theme palette tokens', () => {
  const workspaceCSS = readFileSync(resolve(process.cwd(), 'src/workspace/ReadingWorkspace.css'), 'utf8')
  const landingCSS = readFileSync(resolve(process.cwd(), 'src/pages/LandingPage.css'), 'utf8')
  const packsCSS = readFileSync(resolve(process.cwd(), 'src/pages/StarterPacksPage.css'), 'utf8')
  const workspaceBlock = workspaceCSS.match(/body\.reading-workspace-mounted\[data-theme\]\s*\{([^}]+)\}/)?.[1] ?? ''
  const landingBlock = landingCSS.match(/\.landing-page\s*\{([^}]+)\}/)?.[1] ?? ''
  const extractToken = (block: string, name: string) =>
    block.match(new RegExp(`${name}:\\s*([^;]+);`))?.[1]?.trim()

  for (const token of ['--bg', '--surface', '--surface-hover', '--fg', '--fg-muted', '--border', '--accent', '--accent-soft', '--accent-fg']) {
    expect(extractToken(landingBlock, token)).toBe(extractToken(workspaceBlock, token))
  }
  expect(landingCSS).not.toMatch(/#3a5a40|#24362b|#517357|#87a07c|#eef3ea/i)
  expect(packsCSS).not.toMatch(/#eaf0e5|#3f5546|#70836a|#edf1e9|#b9c6b4/i)
})
