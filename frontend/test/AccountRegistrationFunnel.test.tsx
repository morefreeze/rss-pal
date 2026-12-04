import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'
import { beforeEach, expect, it, vi } from 'vitest'
import LoginPage from '../src/pages/LoginPage'
import RegisterPage from '../src/pages/RegisterPage'

const m = vi.hoisted(() => ({ verify: vi.fn(), funnel: vi.fn(), methods: vi.fn(), register: vi.fn() }))
vi.mock('../src/api/accountAuth', async importOriginal => ({
  ...await importOriginal<typeof import('../src/api/accountAuth')>(),
  getAuthMethods: m.methods,
  requestEmailCode: vi.fn(async () => ({ challenge_id: 'challenge', retry_after: 60 })),
  verifyEmailCode: m.verify,
}))
vi.mock('../src/api/client', () => ({
  api: { post: vi.fn().mockRejectedValue(new Error('already initialized')) },
  login: vi.fn(),
  register: m.register,
  getRegistrationConfig: vi.fn(async () => ({ available: true, provider: 'tencent', site_key: 'test' })),
}))
vi.mock('../src/utils/tencentCaptcha', () => ({ verifyTencentCaptcha: vi.fn(async () => 'proof') }))
vi.mock('../src/utils/funnel', () => ({ emitFunnel: m.funnel, rememberFunnelEntry: vi.fn() }))

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  sessionStorage.clear()
  m.methods.mockResolvedValue({ public_registration: true, legacy_password: true, email: true, google: false, github: false, qq: false, apple: false })
})

it.each([
  ['register', false], ['login', true], ['register', true], ['login', false], ['register', undefined],
] as const)('counts email registration on /%s only for new users (%s)', async (page, is_new_user) => {
  const user = { id: 9, username: 'reader', is_admin: false }
  m.verify.mockResolvedValue({ token: 'session-token', user, is_new_user })
  const onLogin = vi.fn()
  render(<MemoryRouter initialEntries={[`/${page}`]}><Routes>
    <Route path="/login" element={<LoginPage onLogin={onLogin} />} />
    <Route path="/register" element={<RegisterPage onLogin={onLogin} />} />
    <Route path="/articles" element={<p>Signed in</p>} />
  </Routes></MemoryRouter>)
  fireEvent.change(await screen.findByLabelText('邮箱'), { target: { value: 'reader@example.com' } })
  await waitFor(() => expect(screen.getByRole('button', { name: '发送验证码' }).hasAttribute('disabled')).toBe(false))
  fireEvent.click(screen.getByRole('button', { name: '发送验证码' }))
  await screen.findByText('验证码已发送，请检查收件箱和垃圾邮件。')
  fireEvent.change(screen.getByLabelText('邮箱验证码'), { target: { value: '123456' } })
  fireEvent.click(screen.getByRole('button', { name: page === 'register' ? '验证并注册' : '验证并登录' }))
  await screen.findByText('Signed in')
  expect(onLogin).toHaveBeenCalledWith(user)
  expect(m.funnel).toHaveBeenCalledTimes(is_new_user === true ? 1 : 0)
  if (is_new_user === true) expect(m.funnel).toHaveBeenCalledWith('register_success')
})
