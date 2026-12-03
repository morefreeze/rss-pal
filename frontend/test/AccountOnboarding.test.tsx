import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { Link, MemoryRouter, useLocation, useNavigate } from 'react-router-dom'
import { beforeEach, expect, it, vi } from 'vitest'
import AccountOnboarding from '../src/components/AccountOnboarding'

import { markUserActivated } from '../src/utils/activationState'
const getFeeds = vi.hoisted(() => vi.fn())
vi.mock('../src/api/client', () => ({ getFeeds }))

vi.mock('../src/components/NicknameSetup', () => ({
  NicknameOnboarding: () => <p>Nickname onboarding</p>,
  AccountSetupModal: ({ title, children }: { title: string; children: React.ReactNode }) => <div role="dialog"><h3>{title}</h3>{children}</div>,
}))
const user = { id: 19, username: 'reader_auto', is_admin: false, needs_nickname: true, needs_password: true }
function Location() { const l = useLocation(); const navigate = useNavigate(); return <><output>{l.pathname + l.hash}</output><button onClick={() => navigate('/articles/42')}>阅读</button><button onClick={() => navigate(-1)}>浏览器返回</button></> }
function view(current = user, entry = '/articles') {
  return render(<MemoryRouter initialEntries={[entry]}><Location /><Link to="/articles">返回列表</Link><Link to="/feeds">下一页</Link><AccountOnboarding user={current} onSaved={vi.fn()} /></MemoryRouter>)
}
beforeEach(() => { sessionStorage.clear(); localStorage.clear(); getFeeds.mockReset().mockResolvedValue([]); localStorage.setItem('rsspal:activated:19', '1'); localStorage.setItem('rsspal:activated:20', '1') })

it('prioritizes setting a password when both password and nickname are missing', () => {
  view()
  expect(screen.getByRole('dialog').textContent).toContain('设置登录密码')
  expect(screen.queryByText('Nickname onboarding')).toBeNull()
})
it('opens account settings without following up with a nickname prompt in the same login', () => {
  const { rerender } = view()
  fireEvent.click(screen.getByRole('button', { name: '去设置密码' }))
  expect(screen.getByText('/settings#account')).toBeTruthy()
  expect(screen.queryByRole('dialog')).toBeNull()
  rerender(<MemoryRouter><AccountOnboarding user={{ ...user, needs_password: false }} onSaved={vi.fn()} /></MemoryRouter>)
  expect(screen.queryByText('Nickname onboarding')).toBeNull()
})
it('suppresses repeated password prompts during a session while keeping accounts independent', () => {
  const { unmount } = view()
  fireEvent.click(screen.getByRole('button', { name: '稍后设置' }))
  expect(screen.queryByRole('dialog')).toBeNull()
  unmount()
  const next = view()
  expect(screen.queryByRole('dialog')).toBeNull()
  next.unmount()
  view({ ...user, id: 20 })
  expect(screen.getByRole('dialog')).toBeTruthy()
})
it('lets users work in account settings without an extra prompt', () => {
  view(user, '/settings#account')
  expect(screen.queryByRole('dialog')).toBeNull()
})
it('keeps password priority after first setup begins directly on account settings', () => {
  const { unmount } = view(user, '/settings#account')
  unmount()
  view({ ...user, needs_password: false })
  expect(screen.queryByText('Nickname onboarding')).toBeNull()
})

it('suppresses new users with no feeds and waits for navigation after activation', async () => {
  localStorage.clear()
  view()
  await waitFor(() => expect(getFeeds).toHaveBeenCalledTimes(1))
  expect(screen.queryByRole('dialog')).toBeNull()
  act(() => markUserActivated(20))
  fireEvent.click(screen.getByText('下一页'))
  expect(screen.queryByRole('dialog')).toBeNull()
  act(() => markUserActivated(user.id))
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.click(screen.getByText('返回列表'))
  expect(screen.getByRole('dialog')).toBeTruthy()
})
it('keeps first reading uninterrupted until the reader returns to the list', async () => {
  localStorage.clear()
  view(user, '/articles/42')
  await waitFor(() => expect(getFeeds).toHaveBeenCalledTimes(1))
  act(() => markUserActivated(user.id))
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.click(screen.getByText('返回列表'))
  expect(screen.getByRole('dialog')).toBeTruthy()
})
it('recognizes existing subscriptions and retains the usual prompt', async () => {
  localStorage.clear()
  getFeeds.mockResolvedValue([{ id: 3 }])
  view()
  expect(await screen.findByRole('dialog')).toBeTruthy()
  expect(localStorage.getItem('rsspal:activated:19')).toBe('1')
})
it('also defers nickname-only setup until activation', async () => {
  localStorage.clear()
  view({ ...user, needs_password: false })
  await waitFor(() => expect(getFeeds).toHaveBeenCalledTimes(1))
  expect(screen.queryByText('Nickname onboarding')).toBeNull()
  act(() => markUserActivated(user.id))
  fireEvent.click(screen.getByText('下一页'))
  expect(screen.getByText('Nickname onboarding')).toBeTruthy()
})

it('allows account setup after browser Back returns to the original activation entry', async () => {
  localStorage.clear()
  view()
  await waitFor(() => expect(getFeeds).toHaveBeenCalledTimes(1))
  act(() => markUserActivated(user.id))
  fireEvent.click(screen.getByText('阅读'))
  expect(screen.queryByRole('dialog')).toBeNull()
  fireEvent.click(screen.getByText('浏览器返回'))
  expect(screen.getByRole('dialog')).toBeTruthy()
})
it('does not let a stale initial feed check interrupt the subscription flow', async () => {
  localStorage.clear()
  let resolve!: (feeds: { id: number }[]) => void
  getFeeds.mockReturnValue(new Promise(done => { resolve = done }))
  view()
  act(() => markUserActivated(user.id))
  await act(async () => resolve([{ id: 5 }]))
  expect(screen.queryByRole('dialog')).toBeNull()
})
