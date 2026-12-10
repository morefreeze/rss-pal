import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import axios from 'axios'
import { api } from '../../api/client'
import * as client from '../../api/client'
import * as feedback from '../../api/feedback'
import FeedbackModal from '../FeedbackModal'
import FeedbackAttachmentImage from '../FeedbackAttachmentImage'
import RegistrationChallenge from '../RegistrationChallenge'
import { MemoryRouter } from 'react-router-dom'
import { useState } from 'react'
import LandingPage from '../../pages/LandingPage'
import LoginPage from '../../pages/LoginPage'
import RegisterPage from '../../pages/RegisterPage'
import AccountAuthComplete from '../../pages/AccountAuthComplete'
import SettingsPage from '../../pages/SettingsPage'
import PublicArticleReader from '../PublicArticleReader'
import MobileTabBar from '../MobileTabBar'
import { getRoutePageTitle } from '../../utils/pageTitle'
import { verifyTencentCaptcha } from '../../utils/tencentCaptcha'

vi.mock('../../utils/tencentCaptcha', () => ({ verifyTencentCaptcha: vi.fn() }))
let challenge: Parameters<NonNullable<Window['turnstile']>['render']>[1]
const onClose = vi.fn()
const receipt = { id: 42, status: 'open', category: 'bug', attachments: [] }

beforeEach(() => {
  localStorage.clear()
  window.history.replaceState(null, '', '/')
  vi.spyOn(client, 'getRegistrationConfig').mockResolvedValue({ available: true, site_key: 'site-key', provider: 'turnstile' })
  vi.spyOn(api, 'post').mockResolvedValue({ data: receipt })
  vi.spyOn(axios, 'post').mockResolvedValue({ data: receipt })
  window.turnstile = { render: vi.fn((_el, options) => { challenge = options; return 'widget' }), remove: vi.fn() }
  Object.defineProperty(URL, 'createObjectURL', { configurable: true, value: vi.fn(() => 'blob:feedback') })
  Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, value: vi.fn() })
  onClose.mockClear()
})
afterEach(() => { vi.restoreAllMocks(); delete window.turnstile })

const open = (anonymous = false) => render(<FeedbackModal open onClose={onClose} anonymous={anonymous} />)
const fill = () => fireEvent.change(screen.getByLabelText('反馈内容'), { target: { value: '  无法加载文章 😀  ' } })
const send = () => fireEvent.click(screen.getByRole('button', { name: '提交反馈' }))

it('submits exact multipart fields with an authenticated 60s request and inline receipt', async () => {
  open(); fill()
  fireEvent.change(screen.getByLabelText('标题（选填）'), { target: { value: '  加载错误 ' } })
  fireEvent.change(screen.getByLabelText('联系方式（选填）'), { target: { value: ' reader@example.com ' } })
  const file = new File(['png'], 'screen.png', { type: 'image/png' })
  fireEvent.change(screen.getByLabelText('添加截图'), { target: { files: [file] } })
  send()
  expect(await screen.findByText('反馈已提交 #42')).toBeTruthy()
  const [path, data, config] = vi.mocked(api.post).mock.calls[0]
  expect(path).toBe('/feedback'); expect(config).toEqual({ timeout: 60000, signal: expect.any(AbortSignal) })
  const form = data as FormData
  expect(form.get('content')).toBe('无法加载文章 😀')
  expect(form.get('title')).toBe('加载错误')
  expect(form.get('contact')).toBe('reader@example.com')
  expect(form.get('category')).toBe('bug')
  expect(form.getAll('attachments')).toHaveLength(1)
  expect(form.has('attachments[]')).toBe(false)
  expect(Object.keys(JSON.parse(String(form.get('client_context')))).sort()).toEqual(['language', 'platform', 'theme', 'user_agent', 'viewport'])
  expect(axios.post).not.toHaveBeenCalled()
})

it('validates trimmed content and rune limits, and omits opt-out context', async () => {
  open()
  fireEvent.change(screen.getByLabelText('反馈内容'), { target: { value: '   ' } }); send()
  expect(await screen.findByRole('alert')).toBeTruthy(); expect(api.post).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('反馈内容'), { target: { value: '😀'.repeat(5001) } }); send()
  expect(api.post).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('反馈内容'), { target: { value: '😀'.repeat(5000) } })
  expect(screen.getByText('5000/5000')).toBeTruthy()
  fireEvent.click(screen.getByLabelText(/附带当前页面与环境信息/)); send()
  await screen.findByText('反馈已提交 #42')
  const form = vi.mocked(api.post).mock.calls[0][1] as FormData
  expect(form.has('page_url')).toBe(false); expect(form.has('client_context')).toBe(false)
})

it('pastes screenshots, validates MIME/size/count, removes previews and revokes URLs', async () => {
  const view = open()
  const input = screen.getByLabelText('添加截图')
  fireEvent.change(input, { target: { files: [new File(['svg'], 'x.svg', { type: 'image/svg+xml' })] } })
  expect(screen.getByRole('alert').textContent).toContain('PNG')
  fireEvent.change(input, { target: { files: [new File([new Uint8Array(5 * 1024 * 1024 + 1)], 'x.png', { type: 'image/png' })] } })
  expect(screen.getByRole('alert').textContent).toContain('5MB')
  const file = new File(['img'], 'x.png', { type: 'image/png' })
  fireEvent.paste(screen.getByLabelText('反馈内容'), { clipboardData: { items: [{ kind: 'file', getAsFile: () => file }] } })
  expect(screen.getByAltText('截图 1')).toBeTruthy()
  fireEvent.change(input, { target: { files: [file, file, file] } })
  expect(screen.getByRole('alert').textContent).toContain('3 张')
  fireEvent.click(screen.getByRole('button', { name: '移除截图 1' }))
  expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:feedback')
  fireEvent.change(input, { target: { files: [file] } })
  view.unmount()
  expect(URL.revokeObjectURL).toHaveBeenCalledTimes(2)
})

it('uses feedback Turnstile action, bare axios, header proof and no JWT', async () => {
  localStorage.setItem('token', 'must-not-send')
  open(true); fill()
  await waitFor(() => expect(window.turnstile?.render).toHaveBeenCalled())
  expect(challenge.action).toBe('feedback')
  act(() => challenge.callback('proof'))
  send(); await screen.findByText('反馈已提交 #42')
  expect(axios.post).toHaveBeenCalledWith('/api/public/feedback', expect.any(FormData), {
    timeout: 60000,
    headers: { 'X-Captcha-Response': 'proof' },
    signal: expect.any(AbortSignal),
  })
  expect(api.post).not.toHaveBeenCalled()
})

it('fails closed on unavailable captcha config', async () => {
  vi.mocked(client.getRegistrationConfig).mockResolvedValue({ available: false, site_key: '', provider: 'turnstile' })
  open(true); fill()
  expect((await screen.findByRole('alert')).textContent).toContain('验证服务暂时不可用')
  expect((screen.getByRole('button', { name: '提交反馈' }) as HTMLButtonElement).disabled).toBe(true)
})

it('resets rejected captcha and maps rate limits to Chinese without losing the draft', async () => {
  vi.mocked(axios.post).mockRejectedValueOnce({ response: { status: 403, data: { code: 'captcha_required' } } }).mockRejectedValueOnce({ response: { status: 429 } })
  open(true); fill()
  await waitFor(() => expect(window.turnstile?.render).toHaveBeenCalledTimes(1))
  act(() => challenge.callback('proof')); send()
  await waitFor(() => expect(window.turnstile?.render).toHaveBeenCalledTimes(2))
  expect(screen.getByRole('alert').textContent).toContain('重新完成人机验证')
  expect(window.turnstile?.remove).toHaveBeenCalled()
  act(() => challenge.callback('new-proof')); send()
  await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('提交过于频繁'))
  expect((screen.getByLabelText('反馈内容') as HTMLTextAreaElement).value).toContain('无法加载文章')
})

it('uses Tencent verification and prevents duplicate submissions', async () => {
  vi.mocked(client.getRegistrationConfig).mockResolvedValue({ available: true, site_key: 'app-id', provider: 'tencent' })
  vi.mocked(verifyTencentCaptcha).mockResolvedValue('{"ticket":"t","randstr":"r"}')
  open(true); fill()
  await waitFor(() => expect((screen.getByRole('button', { name: '提交反馈' }) as HTMLButtonElement).disabled).toBe(false))
  send(); fireEvent.submit(screen.getByLabelText('反馈表单'))
  await screen.findByText('反馈已提交 #42')
  expect(verifyTencentCaptcha).toHaveBeenCalledWith('app-id', expect.any(AbortSignal))
  expect(axios.post).toHaveBeenCalledTimes(1)
})

it('closes with Escape/overlay and restores focus, resets state on reopen', async () => {
  const trigger = document.createElement('button'); document.body.appendChild(trigger); trigger.focus()
  const view = open(); fill()
  fireEvent.keyDown(document, { key: 'Escape' }); expect(onClose).toHaveBeenCalledTimes(1)
  fireEvent.mouseDown(screen.getByRole('dialog').parentElement!); expect(onClose).toHaveBeenCalledTimes(2)
  view.rerender(<FeedbackModal open={false} onClose={onClose} anonymous={false} />)
  expect(document.activeElement).toBe(trigger)
  view.rerender(<FeedbackModal open onClose={onClose} anonymous={false} />)
  expect((screen.getByLabelText('反馈内容') as HTMLTextAreaElement).value).toBe('')
  trigger.remove()
})

it('maps 413 payload-too-large errors to Chinese without losing the draft', async () => {
  vi.mocked(api.post).mockRejectedValueOnce({ response: { status: 413, data: '<html>413 Request Entity Too Large</html>' } })
  open(); fill(); send()
  expect((await screen.findByRole('alert')).textContent).toBe('截图总大小超出服务器限制，请减少数量或压缩后重试')
  expect((screen.getByLabelText('反馈内容') as HTMLTextAreaElement).value).toContain('无法加载文章')
})

it('redacts /share/<token> and /s/<code> capability tokens from page_url', async () => {
  window.history.replaceState(null, '', '/share/secret-share-token')
  const first = open(); fill(); send()
  await screen.findByText('反馈已提交 #42')
  expect((vi.mocked(api.post).mock.calls[0][1] as FormData).get('page_url')).toBe('/share/:token')
  first.unmount()

  window.history.replaceState(null, '', '/s/AbCdEf123456')
  open(); fill(); send()
  await screen.findByText('反馈已提交 #42')
  expect((vi.mocked(api.post).mock.calls[1][1] as FormData).get('page_url')).toBe('/s/:code')
})

it('aborts in-flight uploads on close/unmount and silently ignores cancellation errors', async () => {
  let capturedSignal: AbortSignal | undefined
  let rejectUpload!: (err: unknown) => void
  vi.mocked(api.post).mockImplementationOnce((_url, _data, config) => {
    capturedSignal = config?.signal as AbortSignal | undefined
    return new Promise((_resolve, reject) => { rejectUpload = reject })
  })
  const view = open(); fill(); send()
  await waitFor(() => expect(capturedSignal).toBeDefined())
  expect(capturedSignal?.aborted).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: '取消' }))
  expect(capturedSignal?.aborted).toBe(true)
  expect(onClose).toHaveBeenCalledTimes(1)
  await act(async () => {
    rejectUpload(new axios.CanceledError('canceled'))
  })
  expect(screen.queryByRole('alert')).toBeNull()
  view.unmount()
})

it('forces anonymous mode on public pages even when a stale token remains in localStorage', async () => {
  localStorage.setItem('token', 'expired-token')
  const authMock = vi.spyOn(api, 'get').mockResolvedValue({ data: {} })
  try {
    const pages = [
      () => render(<MemoryRouter><LoginPage onLogin={vi.fn()} /></MemoryRouter>),
      () => render(<MemoryRouter><RegisterPage onLogin={vi.fn()} /></MemoryRouter>),
      () => render(<MemoryRouter initialEntries={['/auth/complete?error=oauth_failed']}><AccountAuthComplete onLogin={vi.fn()} /></MemoryRouter>),
      () => render(<PublicArticleReader article={{ title: 'Article', url: 'https://example.com/post', content: '', snapshotted_at: '' }} shareURL="https://rss.morefreeze.top/share/tok" />),
    ]
    for (const renderPage of pages) {
      vi.mocked(window.turnstile!.render).mockClear()
      const view = renderPage()
      const button = screen.queryByRole('button', { name: '意见反馈' }) || screen.getByRole('button', { name: '联系支持' })
      fireEvent.click(button)
      await waitFor(() => expect(window.turnstile?.render).toHaveBeenCalled())
      view.unmount()
    }
  } finally {
    authMock.mockRestore()
  }
})

it('preserves signup as the default challenge action', async () => {
  render(<RegistrationChallenge siteKey="key" onVerify={vi.fn()} />)
  await waitFor(() => expect(window.turnstile?.render).toHaveBeenCalled())
  expect(challenge.action).toBe('signup')
})

describe('feedback entry points', () => {
  it('auto-opens the landing-page query entry and removes only its own query on close', async () => {
    window.history.replaceState(null, '', '/?feedback=1&source=share#intro')
    render(<MemoryRouter initialEntries={['/?feedback=1&source=share#intro']}><LandingPage /></MemoryRouter>)
    expect(screen.getByRole('dialog', { name: '意见反馈' })).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '关闭反馈' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(window.location.search).not.toContain('feedback=')
    expect(window.location.search).toContain('source=share')
    expect(window.location.hash).toBe('#intro')
    fireEvent.click(screen.getByRole('button', { name: '意见反馈' }))
    expect(screen.getByRole('dialog', { name: '意见反馈' })).toBeTruthy()
  })
  it('opens feedback after the mobile MoreSheet closes', () => {
    function Harness() {
      const [opened, setOpened] = useState(false)
      return <><MobileTabBar unreadCount={0} onLogout={vi.fn()} onOpenFeedback={() => setOpened(true)} /><FeedbackModal open={opened} onClose={() => setOpened(false)} anonymous={false} /></>
    }
    render(<MemoryRouter><Harness /></MemoryRouter>)
    fireEvent.click(screen.getByRole('button', { name: '更多' }))
    fireEvent.click(screen.getByRole('button', { name: '意见反馈' }))
    expect(screen.queryByRole('dialog', { name: '更多' })).toBeNull()
    expect(screen.getByRole('dialog', { name: '意见反馈' })).toBeTruthy()
  })
  it.each(['rss.morefreeze.top', 'r.morefreeze.top'])('uses a modal on main host and main-site link on short host (%s)', async hostname => {
    const location = window.location
    vi.stubGlobal('location', { ...location, hostname, origin: `https://${hostname}` })
    try {
      render(<PublicArticleReader article={{ title: 'Article', url: 'https://example.com/post', content: '', snapshotted_at: '' }} shareURL={`https://${hostname}/s/token`} />)
      if (hostname === 'r.morefreeze.top') {
        expect(screen.getByRole('link', { name: '意见反馈' }).getAttribute('href')).toBe('https://rss.morefreeze.top/?feedback=1')
        expect(screen.queryByRole('button', { name: '意见反馈' })).toBeNull()
      } else {
        fireEvent.click(screen.getByRole('button', { name: '意见反馈' }))
        expect(screen.getByRole('dialog', { name: '意见反馈' })).toBeTruthy()
      }
    } finally { vi.unstubAllGlobals() }
  })
  it('supports #feedback settings, paginates personal feedback and displays administrator replies', async () => {
    window.history.replaceState(null, '', '/settings#feedback')
    vi.spyOn(client, 'getTemplates').mockResolvedValue([])
    const first = { ...receipt, title: '问题一', content: '问题详情', contact: '', page_url: '', admin_reply: '管理员已经修复', replied_at: '2026-12-10', created_at: '2026-12-10', updated_at: '2026-12-10', resolved_at: null } as feedback.UserFeedbackDTO
    vi.spyOn(feedback, 'listMyFeedback').mockResolvedValueOnce({ items: [first], total: 2, offset: 0, limit: 1 }).mockResolvedValueOnce({ items: [{ ...first, id: 43, title: '问题二', admin_reply: '' }], total: 2, offset: 1, limit: 1 })
    render(<MemoryRouter><SettingsPage /></MemoryRouter>)
    expect(await screen.findByText('管理员已经修复')).toBeTruthy()
    expect(screen.getByRole('tab', { name: '意见反馈' }).getAttribute('aria-selected')).toBe('true')
    expect(screen.getByText('管理员回复')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '加载更多' }))
    expect(await screen.findByText(/问题二/)).toBeTruthy()
    expect(feedback.listMyFeedback).toHaveBeenLastCalledWith({ limit: 20, offset: 1 })
    expect(screen.queryByRole('button', { name: '加载更多' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '提交反馈' }))
    expect(screen.getByRole('dialog', { name: '意见反馈' })).toBeTruthy()
    expect(getRoutePageTitle('/admin/feedback')).toBe('用户反馈')
  })
})

describe('authenticated attachments and client contracts', () => {
  it.each([false, true])('fetches blobs in the right scope and cleans up lightbox URLs (admin=%s)', async admin => {
    vi.spyOn(api, 'get').mockResolvedValue({ data: new Blob(['png'], { type: 'image/png' }) })
    const view = render(<FeedbackAttachmentImage feedbackId={42} attachment={{ id: 9, content_type: 'image/png', size_bytes: 3, created_at: '' }} admin={admin} />)
    fireEvent.click(await screen.findByRole('button', { name: '放大截图 9' }))
    expect(screen.getByRole('dialog', { name: '截图预览' })).toBeTruthy()
    expect(api.get).toHaveBeenCalledWith(`/${admin ? 'admin/' : ''}feedback/42/attachments/9`, { responseType: 'blob' })
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(screen.queryByRole('dialog')).toBeNull()
    view.unmount(); expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:feedback')
  })
  it('discards a blob that resolves after unmount', async () => {
    let resolve!: (v: {data: Blob}) => void
    vi.spyOn(api, 'get').mockReturnValue(new Promise(r => { resolve = r }))
    const view = render(<FeedbackAttachmentImage feedbackId={42} attachment={{ id: 9, content_type: 'image/png', size_bytes: 3, created_at: '' }} />)
    view.unmount()
    await act(async () => resolve({ data: new Blob(['png']) }))
    expect(URL.createObjectURL).not.toHaveBeenCalled()
  })
  it('calls pagination, admin detail/update/delete contracts', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({ data: receipt })
    vi.spyOn(api, 'patch').mockResolvedValue({ data: receipt })
    vi.spyOn(api, 'delete').mockResolvedValue({ data: { deleted: true } })
    await feedback.listMyFeedback({ limit: 20, offset: 40 })
    expect(api.get).toHaveBeenCalledWith('/feedback', { params: { limit: 20, offset: 40 } })
    await feedback.listAdminFeedback({ status: 'open', source: 'anonymous', q: '#42' })
    expect(api.get).toHaveBeenCalledWith('/admin/feedback', { params: { status: 'open', source: 'anonymous', q: '#42' } })
    await feedback.getAdminFeedback(42); expect(api.get).toHaveBeenCalledWith('/admin/feedback/42')
    await feedback.updateAdminFeedback(42, { admin_reply: '', status: 'closed' })
    expect(api.patch).toHaveBeenCalledWith('/admin/feedback/42', { admin_reply: '', status: 'closed' })
    await feedback.deleteAdminFeedback(42); expect(api.delete).toHaveBeenCalledWith('/admin/feedback/42')
  })
})
