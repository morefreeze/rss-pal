import { act, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { MainSiteApp, type User } from '../src/App'
import { hasNoTrackCookie, resetTelemetryForTest, UMAMI_DISABLED_STORAGE_KEY } from '../src/utils/telemetry'

const mocks = vi.hoisted(() => ({ me: vi.fn() }))
vi.mock('../src/api/client', async importOriginal => ({
  ...await importOriginal<typeof import('../src/api/client')>(),
  getMe: mocks.me,
}))
vi.mock('../src/components/Layout', () => ({ default: ({ user, allowPreviews }: { user: User; allowPreviews: boolean }) => <>
  <p>{user.needs_password ? 'Password missing' : 'Password set'}</p>
  {allowPreviews && <p>Preview available</p>}
</> }))
vi.mock('../src/components/AccountOnboarding', () => ({ default: ({ user }: { user: User }) => <p>{user.needs_password ? 'Password guidance' : user.needs_nickname ? 'Nickname guidance' : 'Setup complete'}</p> }))
vi.mock('../src/hooks/useConnectionKeepAlive', () => ({ useConnectionKeepAlive: () => {} }))
const user = { id: 19, username: 'reader_auto', is_admin: false, needs_password: true }
const originalFetch = globalThis.fetch
beforeEach(() => {
  localStorage.clear()
  resetTelemetryForTest()
  localStorage.setItem('token', 'test-token')
  localStorage.setItem('user', JSON.stringify(user))
  window.history.replaceState({}, '', '/settings#account')
})
afterEach(() => {
  globalThis.fetch = originalFetch
  resetTelemetryForTest()
})
it('does not overwrite a newer persisted password state with delayed boot profile data', async () => {
  let finish!: (user: User) => void
  mocks.me.mockReturnValue(new Promise<User>(resolve => { finish = resolve }))
  render(<MainSiteApp />)
  expect(screen.getByText('Password missing')).toBeTruthy()
  const updated = { ...user, needs_password: false }
  localStorage.setItem('user', JSON.stringify(updated))
  await act(async () => { finish(user) })
  expect(JSON.parse(localStorage.getItem('user')!).needs_password).toBe(false)
})

it('waits for fresh onboarding eligibility before showing a nickname prompt from a stale cache', async () => {
  localStorage.setItem('user', JSON.stringify({ ...user, needs_password: undefined, needs_nickname: true }))
  let finish!: (user: User) => void
  mocks.me.mockReturnValue(new Promise<User>(resolve => { finish = resolve }))
  render(<MainSiteApp />)
  expect(screen.queryByText('Nickname guidance')).toBeNull()
  await act(async () => { finish({ ...user, needs_nickname: true }) })
  expect(screen.getByText('Password guidance')).toBeTruthy()
  expect(screen.queryByText('Nickname guidance')).toBeNull()
})

it('does not repeat nickname guidance that another device has acknowledged', async () => {
  localStorage.setItem('user', JSON.stringify({ ...user, needs_password: false, needs_nickname: true }))
  let finish!: (user: User) => void
  mocks.me.mockReturnValue(new Promise<User>(resolve => { finish = resolve }))
  render(<MainSiteApp />)
  expect(screen.queryByText('Nickname guidance')).toBeNull()
  await act(async () => { finish({ ...user, needs_password: false, needs_nickname: false }) })
  expect(screen.queryByText('Nickname guidance')).toBeNull()
  expect(screen.getByText('Setup complete')).toBeTruthy()
})

it.each([
  [false, true, '/explore'],
  [true, false, '/articles'],
])('waits for the current role before resolving a preview link', async (cachedAdmin, currentAdmin, destination) => {
  localStorage.setItem('user', JSON.stringify({ ...user, is_admin: cachedAdmin }))
  window.history.replaceState({}, '', '/explore')
  let finish!: (user: User) => void
  mocks.me.mockReturnValue(new Promise<User>(resolve => { finish = resolve }))
  render(<MainSiteApp />)
  expect(window.location.pathname).toBe('/explore')
  expect(screen.queryByText('Preview available')).toBeNull()
  await act(async () => { finish({ ...user, is_admin: currentAdmin }) })
  expect(window.location.pathname).toBe(destination)
  expect(Boolean(screen.queryByText('Preview available'))).toBe(currentAdmin)
})

it('disables and removes Umami automatically once getMe confirms admin status', async () => {
  globalThis.fetch = vi.fn().mockResolvedValue({
    ok: true,
    json: async () => ({
      umami: {
        enabled: true,
        website_id: '550e8400-e29b-41d4-a716-446655440000',
        script_url: '/u/s.js',
        host_url: '/u',
      },
      rum: { enabled: false },
    }),
  }) as unknown as typeof fetch

  let finish!: (user: User) => void
  mocks.me.mockReturnValue(new Promise<User>(resolve => { finish = resolve }))

  render(<MainSiteApp />)
  await vi.waitFor(() => {
    expect(document.querySelector('script[data-rsspal-umami="1"]')).not.toBeNull()
  })
  window.umami = { track: vi.fn() }

  await act(async () => { finish({ ...user, is_admin: true }) })

  expect(localStorage.getItem(UMAMI_DISABLED_STORAGE_KEY)).toBe('1')
  expect(hasNoTrackCookie()).toBe(true)
  expect(document.querySelector('script[data-rsspal-umami="1"]')).toBeNull()
  expect(window.umami).toBeUndefined()
})
