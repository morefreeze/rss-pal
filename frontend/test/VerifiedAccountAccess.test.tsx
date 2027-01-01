import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import VerifiedAccountAccess from '../src/components/VerifiedAccountAccess'
const mocks = vi.hoisted(() => ({
  send: vi.fn(),
  verify: vi.fn(),
  start: vi.fn(),
  persist: vi.fn(),
  captcha: vi.fn(),
  owner: vi.fn(),
}))
vi.mock('../src/api/accountAuth', () => ({
  requestEmailCode: mocks.send,
  verifyEmailCode: mocks.verify,
  startAccountOAuth: mocks.start,
  persistAccountSession: mocks.persist,
  currentAccountID: mocks.owner,
}))
vi.mock('../src/api/client', () => ({
  getRegistrationConfig: vi.fn(async () => ({
    available: true,
    provider: 'tencent',
    site_key: 'test',
  })),
}))
vi.mock('../src/utils/tencentCaptcha', () => ({
  verifyTencentCaptcha: mocks.captcha,
}))
const methods = {
  public_registration: true,
  legacy_password: true,
  email: true,
  google: true,
  apple: false,
}
beforeEach(() => {
  vi.clearAllMocks()
  vi.spyOn(window, 'open').mockReturnValue({opener:null, close:vi.fn(), sessionStorage:{setItem:vi.fn()}, location:{replace:vi.fn()}} as unknown as Window)
  mocks.owner.mockReturnValue(null)
  localStorage.clear()
  sessionStorage.clear()
  mocks.captcha.mockResolvedValue('proof')
  mocks.send.mockResolvedValue({ challenge_id: 'challenge', retry_after: 60 })
  mocks.verify.mockResolvedValue({
    token: 'application-token',
    user: { id: 9, username: 'new', is_admin: false },
  })
})
it('registers with an emailed code without requiring invite or password', async () => {
  const done = vi.fn()
  render(
    <VerifiedAccountAccess
      methods={methods}
      mode="register"
      returnTo="/articles"
      onSuccess={done}
    />,
  )
  fireEvent.change(screen.getByLabelText('邮箱'), {
    target: { value: 'reader@example.com' },
  })
  await waitFor(() =>
    expect(
      screen
        .getByRole('button', { name: '发送验证码' })
        .hasAttribute('disabled'),
    ).toBe(false),
  )
  fireEvent.click(screen.getByRole('button', { name: '发送验证码' }))
  await waitFor(() =>
    expect(mocks.send).toHaveBeenCalledWith(
      'reader@example.com',
      'proof',
      false,
    ),
  )
  fireEvent.change(screen.getByLabelText('邮箱验证码'), {
    target: { value: '123456' },
  })
  fireEvent.click(screen.getByRole('button', { name: '验证并注册' }))
  await waitFor(() =>
    expect(done).toHaveBeenCalledWith(expect.objectContaining({ id: 9 })),
  )
  expect(mocks.verify).toHaveBeenCalledWith('challenge', '123456', true, false)
  expect(mocks.persist).toHaveBeenCalled()
  expect(screen.queryByPlaceholderText('邀请码')).toBeNull()
  expect(screen.queryByLabelText('密码')).toBeNull()
})
it('does not render an unavailable Apple login and preserves the return destination', async () => {
  render(
    <VerifiedAccountAccess
      methods={methods}
      mode="login"
      returnTo="/feeds?add=1&source=https%3A%2F%2Fexample.com%2Frss"
      onSuccess={vi.fn()}
    />,
  )
  expect(screen.queryByRole('button', { name: '使用 Apple 继续' })).toBeNull()
  mocks.start.mockRejectedValue(new Error('offline'))
  fireEvent.click(screen.getByRole('button', { name: '使用 Google 继续' }))
  await waitFor(() =>
    expect(mocks.start).toHaveBeenCalledWith(
      'google',
      expect.stringContaining('/feeds?'),
      true,
      false,
    ),
  )
  expect(await screen.findByRole('alert')).toBeTruthy()
})
it('invalidates a challenge when the address changes and keeps errors retryable', async () => {
  render(
    <VerifiedAccountAccess
      methods={methods}
      mode="login"
      returnTo="/articles"
      onSuccess={vi.fn()}
    />,
  )
  fireEvent.change(screen.getByLabelText('邮箱'), {
    target: { value: 'one@example.com' },
  })
  await waitFor(() =>
    expect(
      screen
        .getByRole('button', { name: '发送验证码' })
        .hasAttribute('disabled'),
    ).toBe(false),
  )
  fireEvent.click(screen.getByRole('button', { name: '发送验证码' }))
  await waitFor(() => expect(mocks.send).toHaveBeenCalled())
  fireEvent.change(screen.getByLabelText('邮箱'), {
    target: { value: 'two@example.com' },
  })
  fireEvent.change(screen.getByLabelText('邮箱验证码'), {
    target: { value: '123456' },
  })
  fireEvent.click(screen.getByRole('button', { name: '验证并登录' }))
  expect(mocks.verify).not.toHaveBeenCalled()
})

it('lets OAuth-only users opt out of remembered sessions', async () => {
  render(
    <VerifiedAccountAccess
      methods={{ ...methods, email: false }}
      mode="login"
      returnTo="/articles"
    />,
  )
  fireEvent.click(screen.getByLabelText('记住此设备 90 天'))
  mocks.start.mockRejectedValue(new Error('offline'))
  fireEvent.click(screen.getByRole('button', { name: '使用 Google 继续' }))
  await waitFor(() =>
    expect(mocks.start).toHaveBeenCalledWith(
      'google',
      '/articles',
      false,
      false,
    ),
  )
})
it('binds the existing owner without replacing their session and allows retry after wrong code', async () => {
  mocks.owner.mockReturnValue(7)
  const bound = vi.fn()
  render(
    <VerifiedAccountAccess
      methods={methods}
      mode="bind"
      returnTo="/settings#account"
      onBound={bound}
    />,
  )
  fireEvent.change(screen.getByLabelText('邮箱'), {
    target: { value: 'owner@example.com' },
  })
  fireEvent.click(screen.getByRole('button', { name: '发送验证码' }))
  await waitFor(() =>
    expect(mocks.send).toHaveBeenCalledWith('owner@example.com', '', true),
  )
  fireEvent.change(screen.getByLabelText('邮箱验证码'), {
    target: { value: '123456' },
  })
  mocks.verify.mockRejectedValueOnce({
    response: { status: 400, data: { error: '验证码无效或已过期' } },
  })
  fireEvent.click(screen.getByRole('button', { name: '验证并绑定' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(mocks.verify).toHaveBeenCalledTimes(1)
  expect(mocks.persist).not.toHaveBeenCalled()
  mocks.verify.mockResolvedValue({ bound: true })
  fireEvent.click(screen.getByRole('button', { name: '验证并绑定' }))
  await waitFor(() => expect(bound).toHaveBeenCalledTimes(1))
  expect(mocks.persist).not.toHaveBeenCalled()
})
it('shows the server conflict when requesting a binding code', async () => {
  mocks.owner.mockReturnValue(7)
  mocks.send.mockRejectedValueOnce({
    response: { status: 409, data: { code: 'email_already_bound', error: '该邮箱已被其他账号绑定' } },
  })
  render(<VerifiedAccountAccess methods={methods} mode="bind" returnTo="/settings" />)
  fireEvent.change(screen.getByLabelText('邮箱'), { target: { value: 'owner@example.com' } })
  fireEvent.click(screen.getByRole('button', { name: '发送验证码' }))
  expect((await screen.findByRole('alert')).textContent).toBe('该邮箱已被其他账号绑定')
})

it.each([
  [409, 'email_already_bound_self', '当前账号已绑定该邮箱'],
  [409, 'email_account_already_bound', '当前账号已绑定其他邮箱'],
  [400, 'email_code_incorrect', '验证码错误'],
  [400, 'email_code_expired', '验证码已过期或失效'],
  [429, 'email_code_rate_limited', '操作过于频繁，请在 60 秒后重试'],
  [500, undefined, '暂时无法绑定邮箱，请稍后重试'],
])('shows the binding verification failure for %s (%s)', async (status, code, message) => {
  mocks.owner.mockReturnValue(7)
  mocks.verify.mockRejectedValueOnce({
    response: { status, headers: { 'retry-after': '60' }, data: code && { code, error: message } },
  })
  render(<VerifiedAccountAccess methods={methods} mode="bind" returnTo="/settings" />)
  fireEvent.change(screen.getByLabelText('邮箱'), { target: { value: 'owner@example.com' } })
  fireEvent.click(screen.getByRole('button', { name: '发送验证码' }))
  await screen.findByRole('button', { name: /秒后重发/ })
  fireEvent.change(screen.getByLabelText('邮箱验证码'), { target: { value: '123456' } })
  fireEvent.click(screen.getByRole('button', { name: '验证并绑定' }))
  expect((await screen.findByRole('alert')).textContent).toBe(message)
})

it('rejects email binding after switching accounts between send and verify', async () => {
  mocks.owner.mockReturnValue(7)
  render(
    <VerifiedAccountAccess
      methods={methods}
      mode="bind"
      returnTo="/settings#account"
    />,
  )
  fireEvent.change(screen.getByLabelText('邮箱'), {
    target: { value: 'owner@example.com' },
  })
  fireEvent.click(screen.getByRole('button', { name: '发送验证码' }))
  await waitFor(() => expect(mocks.send).toHaveBeenCalled())
  mocks.owner.mockReturnValue(8)
  fireEvent.change(screen.getByLabelText('邮箱验证码'), {
    target: { value: '123456' },
  })
  fireEvent.click(screen.getByRole('button', { name: '验证并绑定' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(mocks.verify).not.toHaveBeenCalled()
})

it('offers GitHub login without enabling email or unrelated providers', () => {
 render(<VerifiedAccountAccess methods={{...methods, email:false, google:false, github:true}} mode="login" returnTo="/articles" />)
 expect(screen.getByRole('button', {name:'使用 GitHub 继续'})).toBeTruthy()
 expect(screen.queryByLabelText('邮箱')).toBeNull()
})

it('offers QQ as an independent login provider', () => {
 render(<VerifiedAccountAccess methods={{...methods,email:false,google:false,github:false,qq:true}} mode="login" returnTo="/articles" />)
 expect(screen.getByRole('button',{name:'QQ登录'})).toBeTruthy()
 expect(screen.queryByLabelText('邮箱')).toBeNull()
})

for (const mode of ['login', 'register'] as const) {
 it(`shows a visible QQ label and review restriction on ${mode}`, async () => {
  mocks.start.mockRejectedValue(new Error('fixture stop'))
  render(<VerifiedAccountAccess methods={{...methods, github:false, qq:true, qq_review_pending:true}} mode={mode} returnTo="/articles" />)
  const button = screen.getByRole('button', {name:'QQ登录'})
  expect(button.textContent).toBe('QQ登录')
  expect(screen.getByText('QQ 登录审核中，目前仅支持开发者或调试账号。')).toBeTruthy()
  fireEvent.click(button)
  await waitFor(() => expect(mocks.start).toHaveBeenCalledWith('qq', '/articles', true, false))
 })
}
it('omits the QQ review notice after approval or when unavailable', () => {
 const {rerender} = render(<VerifiedAccountAccess methods={{...methods,qq:true}} mode="login" returnTo="/articles" />)
 expect(screen.queryByText('QQ 登录审核中，目前仅支持开发者或调试账号。')).toBeNull()
 rerender(<VerifiedAccountAccess methods={{...methods,qq:false,qq_review_pending:true}} mode="login" returnTo="/articles" />)
 expect(screen.queryByRole('button',{name:'QQ登录'})).toBeNull()
 expect(screen.queryByText('QQ 登录审核中，目前仅支持开发者或调试账号。')).toBeNull()
})

it('does not start QQ authorization when popup opening is blocked', async () => {
 vi.mocked(window.open).mockReturnValue(null)
 render(<VerifiedAccountAccess methods={{...methods,qq:true}} mode="login" returnTo="/articles" />)
 fireEvent.click(screen.getByRole('button',{name:'QQ登录'}))
 expect((await screen.findByRole('alert')).textContent).toBe('请允许弹出窗口后重试 QQ 登录')
 expect(mocks.start).not.toHaveBeenCalled()
})

for (const mode of ['login', 'register'] as const) {
  it(`places the styled remember checkbox below email inputs in ${mode} mode`, () => {
    render(<VerifiedAccountAccess methods={methods} mode={mode} returnTo="/articles" />)
    const checkbox = screen.getByRole('checkbox', { name: '记住此设备 90 天' })
    expect(checkbox.closest('label')?.className).toBe('account-remember')
    expect(screen.getByLabelText('邮箱验证码').compareDocumentPosition(checkbox) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getByRole('region', { name: mode === 'register' ? '验证注册' : '验证登录' })).toBeTruthy()
    expect(screen.getByText(mode === 'register' ? '其他注册方式' : '其他登录方式')).toBeTruthy()
    expect(screen.getByRole('group', { name: mode === 'register' ? '第三方注册' : '第三方登录' })).toBeTruthy()
  })
}

it('shows sending feedback on the code button while keeping registration action explicit', async () => {
  let finishSend!: (result: { challenge_id: string; retry_after: number }) => void
  mocks.send.mockImplementationOnce(() => new Promise(resolve => { finishSend = resolve }))
  render(<VerifiedAccountAccess methods={methods} mode="register" returnTo="/articles" />)
  fireEvent.change(screen.getByLabelText('邮箱'), { target: { value: 'reader@example.com' } })
  await waitFor(() => expect(screen.getByRole<HTMLButtonElement>('button', { name: '发送验证码' }).disabled).toBe(false))
  fireEvent.click(screen.getByRole('button', { name: '发送验证码' }))
  expect(await screen.findByRole('button', { name: '发送中…' })).toBeTruthy()
  expect(screen.getByRole<HTMLButtonElement>('button', { name: '验证并注册' }).disabled).toBe(true)
  expect(screen.queryByText('处理中…')).toBeNull()
  await waitFor(() => expect(mocks.send).toHaveBeenCalled())
  await act(async () => finishSend({ challenge_id: 'new-code', retry_after: 60 }))
  expect(screen.getByRole('button', { name: '60 秒后重发' })).toBeTruthy()
  expect(screen.getByRole('status').textContent).toContain('验证码已发送')
})

it('keeps the remember choice available for OAuth-only registration', async () => {
  mocks.start.mockRejectedValueOnce(new Error('fixture stop'))
  render(<VerifiedAccountAccess methods={{ ...methods, email: false }} mode="register" returnTo="/articles" />)
  fireEvent.click(screen.getByRole('checkbox', { name: '记住此设备 90 天' }))
  fireEvent.click(screen.getByRole('button', { name: '使用 Google 继续' }))
  await waitFor(() => expect(mocks.start).toHaveBeenCalledWith('google', '/articles', false, false))
})
