import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import { Link, MemoryRouter, useLocation } from 'react-router-dom'
import PostReadPushNudge from './PostReadPushNudge'
import { supportsMobilePush } from '../utils/mobilePushDevice'
vi.mock('../utils/mobilePushDevice', async importOriginal => ({ ...await importOriginal<object>(), supportsMobilePush: vi.fn(() => false) }))
beforeEach(() => {
  localStorage.clear()
  vi.mocked(supportsMobilePush).mockReturnValue(false)
  vi.spyOn(window, 'matchMedia').mockImplementation(query => ({ matches: true, media: query, addEventListener: vi.fn(), removeEventListener: vi.fn() }) as unknown as MediaQueryList)
})
function Location() { const l = useLocation(); return <span data-testid="location">{l.pathname}{l.hash}</span> }
function view(path = '/articles', userID: number | undefined = 7) {
  return render(<MemoryRouter initialEntries={[path]}><Link to="/articles">返回列表</Link><Link to="/articles/42">阅读</Link><PostReadPushNudge userID={userID} /><Location /></MemoryRouter>)
}
function activated() { localStorage.setItem('rsspal:activated:7', '1') }
function read() { activated(); localStorage.setItem('rsspal:push-nudge-read:7', '1') }
it('appears only after an activated reader returns to the list', () => {
  activated(); view('/articles/42')
  expect(screen.queryByLabelText('新文章提醒')).toBeNull()
  fireEvent.click(screen.getByText('返回列表'))
  expect(screen.getByLabelText('新文章提醒')).toBeTruthy()
  fireEvent.click(screen.getByText('阅读'))
  expect(screen.queryByLabelText('新文章提醒')).toBeNull()
})
it.each(['/settings', '/settings/account', '/articles/42', '/feeds'])('never interrupts %s', path => {
  read(); view(path)
  expect(screen.queryByLabelText('新文章提醒')).toBeNull()
})
it('requires both activation and an article visit', () => {
  activated(); const first = view()
  expect(screen.queryByLabelText('新文章提醒')).toBeNull()
  first.unmount(); localStorage.clear(); localStorage.setItem('rsspal:push-nudge-read:7', '1'); view()
  expect(screen.queryByLabelText('新文章提醒')).toBeNull()
})
it('hides for anonymous and already enrolled devices', () => {
  read(); const first = render(<MemoryRouter><PostReadPushNudge /></MemoryRouter>)
  expect(screen.queryByLabelText('新文章提醒')).toBeNull()
  first.unmount(); localStorage.setItem('rsspal:mobile-push-user', '7'); view()
  expect(screen.queryByLabelText('新文章提醒')).toBeNull()
})
it('dismissal persists across remounts and stays scoped to the user', () => {
  read(); const first = view()
  fireEvent.click(screen.getByText('暂不需要'))
  expect(localStorage.getItem('rsspal:push-nudge-dismissed:7')).toBe('1')
  expect(localStorage.getItem('rsspal:push-nudge-dismissed:8')).toBeNull()
  first.unmount(); view()
  expect(screen.queryByLabelText('新文章提醒')).toBeNull()
})
it('opens account settings and dismisses without requesting permission', () => {
  read(); view(); fireEvent.click(screen.getByText('去开启提醒'))
  expect(screen.getByTestId('location').textContent).toBe('/settings#account')
  expect(localStorage.getItem('rsspal:push-nudge-dismissed:7')).toBe('1')
})
it('does not show on unsupported desktop but allows supported installed apps', () => {
  vi.spyOn(window, 'matchMedia').mockReturnValue({ matches: false } as MediaQueryList)
  read(); const first = view()
  expect(screen.queryByLabelText('新文章提醒')).toBeNull()
  first.unmount(); vi.mocked(supportsMobilePush).mockReturnValue(true); view()
  expect(screen.getByLabelText('新文章提醒')).toBeTruthy()
})
