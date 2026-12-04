import { StrictMode } from 'react'
import { render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { beforeEach, expect, it, vi } from 'vitest'
import AccountAuthComplete from '../src/pages/AccountAuthComplete'
const m = vi.hoisted(() => ({
  flow: vi.fn(),
  owner: vi.fn(),
  exchange: vi.fn(),
  persist: vi.fn(),
  clear: vi.fn(),
  funnel: vi.fn(),
}))
vi.mock('../src/api/accountAuth', () => ({
  readAccountFlow: m.flow,
  currentAccountID: m.owner,
  exchangeAccountTicket: m.exchange,
  persistAccountSession: m.persist,
  clearAccountFlow: m.clear,
  safeAccountReturn: (v: string) => (v.startsWith('/feeds') ? v : '/articles'),
}))
vi.mock('../src/utils/funnel', () => ({ emitFunnel: m.funnel }))
function Destination() {
  const l = useLocation()
  return <output>{l.pathname + l.search}</output>
}
function view(entry = '/auth/complete?ticket=one-use-ticket') {
  const onLogin = vi.fn()
  render(
    <StrictMode>
      <MemoryRouter initialEntries={[entry]}>
        <Routes>
          <Route
            path="/auth/complete"
            element={<AccountAuthComplete onLogin={onLogin} />}
          />
          <Route path="*" element={<Destination />} />
        </Routes>
      </MemoryRouter>
    </StrictMode>,
  )
  return onLogin
}
beforeEach(() => {
  vi.clearAllMocks()
  m.owner.mockReturnValue(null)
  m.flow.mockReturnValue({
    owner: null,
    binding: false,
    returnTo: '/feeds?add=1',
    createdAt: Date.now(),
  })
  m.exchange.mockResolvedValue({
    token: 'app-token',
    user: { id: 9, username: 'new', is_admin: false },
    return_to: '/feeds?add=1',
  })
})
it('finishes login and retains the post-login subscription destination', async () => {
  const login = view()
  expect(await screen.findByText('/feeds?add=1')).toBeTruthy()
  expect(login).toHaveBeenCalledWith(expect.objectContaining({ id: 9 }))
  expect(m.persist).toHaveBeenCalledTimes(1)
})
it('rejects a flow after the account changes before exchange', async () => {
  m.owner.mockReturnValue(7)
  view()
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(m.exchange).not.toHaveBeenCalled()
  expect(m.persist).not.toHaveBeenCalled()
})
it('does not replace a newly logged-in account while the exchange is in flight', async () => {
  let finish!: (v: unknown) => void
  m.exchange.mockReturnValue(
    new Promise((r) => {
      finish = r
    }),
  )
  const login = view()
  await waitFor(() => expect(m.exchange).toHaveBeenCalled())
  m.owner.mockReturnValue(7)
  finish({ token: 'old', user: { id: 9, username: 'new', is_admin: false } })
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(login).not.toHaveBeenCalled()
  expect(m.persist).not.toHaveBeenCalled()
})

it.each(['', '&ticket=must-not-exchange'])('reports provider callback failure without blaming an unchanged account (%s)', async (suffix) => {
  view('/auth/complete?error=oauth_failed' + suffix)
  expect((await screen.findByRole('alert')).textContent).toBe('第三方登录验证未完成，请返回重试；如持续失败，请联系支持。')
  expect(m.exchange).not.toHaveBeenCalled()
  expect(m.persist).not.toHaveBeenCalled()
})

it('notifies the original window after successfully exchanging a popup ticket', async () => {
 const postMessage=vi.fn(),closeChannel=vi.fn()
 vi.stubGlobal('BroadcastChannel',vi.fn(function(){return {postMessage,close:closeChannel}}))
 const close=vi.spyOn(window,'close').mockImplementation(()=>{})
 m.flow.mockReturnValue({owner:null,binding:false,returnTo:'/feeds',createdAt:Date.now(),popupChannel:'rsspal-qq-12345678-1234-1234-1234-123456789abc'})
 try {
  view()
  await waitFor(()=>expect(postMessage).toHaveBeenCalledWith('complete'))
  expect(m.persist.mock.invocationCallOrder[0]).toBeLessThan(postMessage.mock.invocationCallOrder[0])
  expect(close).toHaveBeenCalledOnce()
 } finally {close.mockRestore();vi.unstubAllGlobals()}
})

it.each([true, false, undefined])('counts OAuth registration only for a new user (%s)', async is_new_user => {
  m.exchange.mockResolvedValue({ token: 'app-token', user: { id: 9, username: 'reader', is_admin: false }, is_new_user })
  const login = view()
  await waitFor(() => expect(login).toHaveBeenCalledTimes(1))
  expect(m.funnel).toHaveBeenCalledTimes(is_new_user === true ? 1 : 0)
  if (is_new_user === true) expect(m.funnel).toHaveBeenCalledWith('register_success')
})
it('does not count account linking as registration', async () => {
  m.owner.mockReturnValue(9)
  m.flow.mockReturnValue({ owner: 9, binding: true, returnTo: '/feeds', createdAt: Date.now() })
  m.exchange.mockResolvedValue({ bound: true, is_new_user: false })
  const login = view()
  await waitFor(() => expect(m.clear).toHaveBeenCalledTimes(1))
  expect(login).not.toHaveBeenCalled()
  expect(m.funnel).not.toHaveBeenCalled()
})
