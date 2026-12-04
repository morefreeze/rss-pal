// @vitest-environment-options { "url": "https://rss.example/articles/42" }
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ShareDialog } from '../src/components/ShareDialog'
import type { ArticleShareListItem } from '../src/api/client'

const apiMocks = vi.hoisted(() => ({
  listArticleShares: vi.fn(),
  createArticleShare: vi.fn(),
  revokeArticleShare: vi.fn(),
}))

vi.mock('../src/api/client', () => apiMocks)

function share(
  id: string,
  status: ArticleShareListItem['status'] = 'active',
  overrides: Partial<ArticleShareListItem> = {},
): ArticleShareListItem {
  return {
    id,
    url: `/share/signed-${id}`,
    created_at: '2026-09-08T12:00:00Z',
    expires_at: status === 'expired' ? '2026-09-09T12:00:00Z' : null,
    status,
    legacy: false,
    ...overrides,
  }
}

const activeShare = (id: string, url = `/share/signed-${id}`) => share(id, 'active', { url })
const expiredShare = (id: string) => share(id, 'expired')
const revokedShare = (id: string) => share(id, 'revoked')
const legacyShare = (id: string) => share(id, 'active', { legacy: true })

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((resolvePromise, rejectPromise) => {
    resolve = resolvePromise
    reject = rejectPromise
  })
  return { promise, resolve, reject }
}

function renderShareDialog(overrides: Partial<React.ComponentProps<typeof ShareDialog>> = {}) {
  const props: React.ComponentProps<typeof ShareDialog> = {
    articleId: 42,
    articleTitle: 'A useful article',
    open: true,
    onClose: vi.fn(),
    onCopyXiaohongshu: vi.fn(),
    onExportMarkdown: vi.fn(),
    ...overrides,
  }
  return { ...render(<ShareDialog {...props} />), props }
}

describe('ShareDialog', () => {
  beforeEach(() => {
    window.history.replaceState({}, '', '/articles/42')
    apiMocks.listArticleShares.mockReset().mockResolvedValue([])
    apiMocks.createArticleShare.mockReset()
    apiMocks.revokeArticleShare.mockReset()
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: vi.fn().mockResolvedValue(undefined) },
    })
  })

  afterEach(() => vi.useRealTimers())

  it('uses named share icons while preserving the independent link-copy action', async () => {
    apiMocks.listArticleShares.mockResolvedValue([activeShare('icons')])
    renderShareDialog()
    const row = (await screen.findByText('icons')).closest('li')!
    expect(within(row).getAllByRole('button', { name: '复制链接', exact: true })).toHaveLength(1)
    for (const name of ['复制分享文案', '分享到 X', '分享到微信', '更多分享']) {
      const control = within(row).getByRole('button', { name, exact: true })
      expect(control.getAttribute('aria-label')).toBe(name)
      expect(control.getAttribute('title')).toBe(name)
      expect(control.querySelector('svg[aria-hidden="true"]')).not.toBeNull()
      expect(control.textContent).toBe('')
    }
  })

  it('loads only while open, shows loading, and loads again after reopening', async () => {
    const first = deferred<ArticleShareListItem[]>()
    apiMocks.listArticleShares.mockReturnValueOnce(first.promise).mockResolvedValueOnce([])
    const view = renderShareDialog({ open: false })
    expect(apiMocks.listArticleShares).not.toHaveBeenCalled()
    expect(screen.queryByRole('dialog')).toBeNull()

    view.rerender(<ShareDialog {...view.props} open />)
    expect(screen.getByText('正在加载分享链接…')).toBeTruthy()
    expect(apiMocks.listArticleShares).toHaveBeenCalledWith(42)
    first.resolve([activeShare('first')])
    expect(await screen.findByText('first')).toBeTruthy()

    view.rerender(<ShareDialog {...view.props} open={false} />)
    view.rerender(<ShareDialog {...view.props} open />)
    await waitFor(() => expect(apiMocks.listArticleShares).toHaveBeenCalledTimes(2))
  })

  it('disables creation until the initial list request finishes', async () => {
    const listPending = deferred<ArticleShareListItem[]>()
    apiMocks.listArticleShares.mockReturnValue(listPending.promise)
    apiMocks.createArticleShare.mockResolvedValue(activeShare('after-load'))
    const user = userEvent.setup()
    renderShareDialog()

    const create = screen.getByRole('button', { name: '创建新链接' }) as HTMLButtonElement
    expect(create.disabled).toBe(true)
    await user.click(create)
    expect(apiMocks.createArticleShare).not.toHaveBeenCalled()

    listPending.resolve([])
    await waitFor(() => expect(create.disabled).toBe(false))
    await user.click(create)
    expect(apiMocks.createArticleShare).toHaveBeenCalledTimes(1)
  })

  it('ignores a stale list response after close and reopen, and reports list errors', async () => {
    const stale = deferred<ArticleShareListItem[]>()
    apiMocks.listArticleShares
      .mockReturnValueOnce(stale.promise)
      .mockRejectedValueOnce({ response: { data: { error: '列表服务不可用' } } })
    const view = renderShareDialog()
    view.rerender(<ShareDialog {...view.props} open={false} />)
    view.rerender(<ShareDialog {...view.props} open />)
    expect(await screen.findByText('列表服务不可用')).toBeTruthy()
    stale.resolve([activeShare('stale')])
    await Promise.resolve()
    expect(screen.queryByText('stale')).toBeNull()
  })

  it('creates a permanent short-domain link, copies it unchanged, and keeps it for the owner X intent', async () => {
    const shortURL = 'https://r.morefreeze.top/Aa0000000000'
    const created = activeShare('new-id', shortURL)
    apiMocks.createArticleShare.mockResolvedValue(created)
    const user = userEvent.setup()
    const writeText = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue(undefined)
    const open = vi.spyOn(window, 'open').mockImplementation(() => null)
    renderShareDialog()

    await user.click(await screen.findByRole('button', { name: '创建新链接' }))
    expect(apiMocks.createArticleShare).toHaveBeenCalledWith(42, null)
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('A useful article\n\n' + shortURL))
    expect(screen.getByText('new-id')).toBeTruthy()
    expect(screen.getByRole('dialog')).toBeTruthy()
    await user.click(screen.getByRole('button', { name: '分享到 X' }))

    const intent = new URL(String(open.mock.calls[0][0]))
    expect(intent.searchParams.get('text')).toContain(shortURL)
    open.mockRestore()
  })

  it('creates 7-day and 30-day links with future ISO expiries', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(new Date('2026-09-08T12:00:00Z').getTime())
    apiMocks.createArticleShare
      .mockResolvedValueOnce(activeShare('seven'))
      .mockResolvedValueOnce(activeShare('thirty'))
    const user = userEvent.setup()
    renderShareDialog()
    await screen.findByText('还没有分享链接')

    await user.click(screen.getByRole('radio', { name: '7 天' }))
    await user.click(screen.getByRole('button', { name: '创建新链接' }))
    expect(apiMocks.createArticleShare).toHaveBeenNthCalledWith(1, 42, '2026-09-15T12:00:00.000Z')
    await user.click(screen.getByRole('radio', { name: '30 天' }))
    await user.click(screen.getByRole('button', { name: '创建新链接' }))
    expect(apiMocks.createArticleShare).toHaveBeenNthCalledWith(2, 42, '2026-10-08T12:00:00.000Z')
  })

  it('converts a datetime-local custom expiry to ISO and rejects missing, invalid, or past values', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(new Date('2026-09-08T12:00:00Z').getTime())
    apiMocks.createArticleShare.mockResolvedValue(activeShare('custom'))
    const user = userEvent.setup()
    const writeText = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue(undefined)
    renderShareDialog()
    await screen.findByText('还没有分享链接')

    await user.click(screen.getByRole('radio', { name: '自定义' }))
    const submit = screen.getByRole('button', { name: '创建新链接' })
    expect((submit as HTMLButtonElement).disabled).toBe(true)
    const input = screen.getByLabelText('到期时间')
    await user.type(input, '2026-09-08T11:59')
    expect((submit as HTMLButtonElement).disabled).toBe(true)
    await user.clear(input)
    await user.type(input, '2026-09-10T09:30')
    expect((submit as HTMLButtonElement).disabled).toBe(false)
    await user.click(submit)
    expect(apiMocks.createArticleShare).toHaveBeenCalledWith(42, new Date('2026-09-10T09:30').toISOString())
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('A useful article\n\nhttps://rss.example/share/signed-custom'))
  })

  it('rejects a custom expiry exactly equal to now', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-08T12:00:00'))
    renderShareDialog()

    fireEvent.click(screen.getByRole('radio', { name: '自定义' }))
    const input = screen.getByLabelText('到期时间')
    fireEvent.change(input, { target: { value: '2026-09-08T12:00' } })
    expect((screen.getByRole('button', { name: '创建新链接' }) as HTMLButtonElement).disabled).toBe(true)
    expect(apiMocks.createArticleShare).not.toHaveBeenCalled()
  })

  it('disables create while pending and prevents duplicate submissions', async () => {
    const pending = deferred<ArticleShareListItem>()
    apiMocks.createArticleShare.mockReturnValue(pending.promise)
    const user = userEvent.setup()
    renderShareDialog()
    const create = await screen.findByRole('button', { name: '创建新链接' })

    await user.dblClick(create)
    expect(apiMocks.createArticleShare).toHaveBeenCalledTimes(1)
    expect((screen.getByRole('button', { name: '创建中…' }) as HTMLButtonElement).disabled).toBe(true)
    pending.resolve(activeShare('created-once'))
    expect(await screen.findByText('created-once')).toBeTruthy()
  })

  it('retains the created row and dialog when its automatic clipboard copy fails', async () => {
    apiMocks.createArticleShare.mockResolvedValue(activeShare('created-but-not-copied'))
    const user = userEvent.setup()
    vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValueOnce(new Error('denied'))
    renderShareDialog()

    await user.click(await screen.findByRole('button', { name: '创建新链接' }))
    expect(await screen.findByText('链接已创建，但复制失败，请手动复制分享文案')).toBeTruthy()
    expect(screen.getByText('created-but-not-copied')).toBeTruthy()
    expect(screen.getByRole('dialog')).toBeTruthy()
  })

  it('lists all statuses, allows legacy revocation, and reserves copy and X for current active rows', async () => {
    apiMocks.listArticleShares.mockResolvedValue([
      activeShare('active'), expiredShare('expired'), revokedShare('revoked'), legacyShare('legacy'),
    ])
    apiMocks.revokeArticleShare.mockResolvedValue(share('legacy', 'revoked', { legacy: true }))
    const user = userEvent.setup()
    const open = vi.spyOn(window, 'open').mockImplementation(() => null)
    renderShareDialog()

    expect(await screen.findByText('已过期')).toBeTruthy()
    expect(screen.getByText('已撤销')).toBeTruthy()
    expect(screen.getByText('旧版链接')).toBeTruthy()
    expect(screen.getAllByRole('button', { name: '复制链接' })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: '分享到 X' })).toHaveLength(1)
    expect(screen.getAllByRole('button', { name: '撤销' })).toHaveLength(2)

    const legacyRow = screen.getByText('legacy').closest('li')!
    expect(within(legacyRow).queryByRole('button', { name: '复制链接' })).toBeNull()
    expect(within(legacyRow).queryByRole('button', { name: '分享到 X' })).toBeNull()
    await user.click(within(legacyRow).getByRole('button', { name: '撤销' }))
    expect(apiMocks.revokeArticleShare).toHaveBeenCalledWith(42, 'legacy')
    expect(await within(legacyRow).findByText('已撤销')).toBeTruthy()

    await user.click(screen.getByRole('button', { name: '分享到 X' }))
    const intent = new URL(String(open.mock.calls[0][0]))
    expect(intent.origin + intent.pathname).toBe('https://x.com/intent/post')
    expect(intent.searchParams.get('text')).toContain('A useful article')
    expect(intent.searchParams.get('text')).toContain('https://rss.example/share/signed-active')
    expect(open).toHaveBeenCalledWith(expect.any(String), '_blank', 'noopener,noreferrer')
  })

  it('revokes only one row and prevents duplicate requests while it is pending', async () => {
    const pending = deferred<ArticleShareListItem>()
    apiMocks.listArticleShares.mockResolvedValue([activeShare('a'), activeShare('b')])
    apiMocks.revokeArticleShare.mockReturnValue(pending.promise)
    const user = userEvent.setup()
    renderShareDialog()

    const firstRow = (await screen.findByText('a')).closest('li')!
    const revoke = within(firstRow).getByRole('button', { name: '撤销' })
    await user.dblClick(revoke)
    expect(apiMocks.revokeArticleShare).toHaveBeenCalledTimes(1)
    expect(apiMocks.revokeArticleShare).toHaveBeenCalledWith(42, 'a')
    pending.resolve(revokedShare('a'))
    expect(await within(firstRow).findByText('已撤销')).toBeTruthy()
    expect(screen.getByText('b')).toBeTruthy()
    expect(screen.getAllByRole('button', { name: '撤销' })).toHaveLength(1)
  })

  it('keeps the dialog open for 409 and reports create, revoke, and clipboard failures', async () => {
    apiMocks.createArticleShare.mockRejectedValueOnce({ response: { status: 409 } })
    const user = userEvent.setup()
    const firstView = renderShareDialog()
    await user.click(await screen.findByRole('button', { name: '创建新链接' }))
    expect(await screen.findByText('文章正文尚未准备完成')).toBeTruthy()
    expect(screen.getByRole('dialog')).toBeTruthy()

    apiMocks.createArticleShare.mockRejectedValueOnce({ response: { data: { error: '创建被拒绝' } } })
    await user.click(screen.getByRole('button', { name: '创建新链接' }))
    expect(await screen.findByText('创建被拒绝')).toBeTruthy()
    firstView.unmount()

    apiMocks.listArticleShares.mockResolvedValueOnce([activeShare('copy'), activeShare('revoke')])
    const view = renderShareDialog()
    const rows = await screen.findAllByRole('listitem')
    vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValueOnce(new Error('denied'))
    await user.click(within(rows[0]).getByRole('button', { name: '复制链接' }))
    expect(await screen.findByText('复制失败，请手动复制链接')).toBeTruthy()
    apiMocks.revokeArticleShare.mockRejectedValueOnce({ response: { data: { error: '撤销被拒绝' } } })
    await user.click(within(rows[1]).getByRole('button', { name: '撤销' }))
    expect(await screen.findByText('撤销被拒绝')).toBeTruthy()
    view.unmount()
  })

  it('shows and selects the absolute URL when the Clipboard API is unavailable', async () => {
    apiMocks.createArticleShare.mockResolvedValue(activeShare('no-clipboard', '/share/manual-copy'))
    const user = userEvent.setup()
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    renderShareDialog()

    await user.click(await screen.findByRole('button', { name: '创建新链接' }))
    const fallback = await screen.findByLabelText('手动复制分享文案') as HTMLInputElement
    expect(fallback.value).toBe('A useful article\n\nhttps://rss.example/share/manual-copy')
    expect(document.activeElement).toBe(fallback)
    expect(fallback.selectionStart).toBe(0)
    expect(fallback.selectionEnd).toBe(fallback.value.length)
    expect(screen.getByText('链接已创建，但复制失败，请手动复制分享文案')).toBeTruthy()
    expect(screen.getByText('no-clipboard')).toBeTruthy()
  })

  it('shows a selectable fallback after rejection and clears it after a successful retry', async () => {
    apiMocks.createArticleShare.mockResolvedValue(activeShare('retry-copy', '/share/retry-copy'))
    const user = userEvent.setup()
    const writeText = vi.spyOn(navigator.clipboard, 'writeText')
      .mockRejectedValueOnce(new Error('denied'))
      .mockResolvedValueOnce(undefined)
    renderShareDialog()

    await user.click(await screen.findByRole('button', { name: '创建新链接' }))
    const fallback = await screen.findByLabelText('手动复制分享文案') as HTMLInputElement
    expect(fallback.value).toBe('A useful article\n\nhttps://rss.example/share/retry-copy')
    expect(fallback.selectionStart).toBe(0)
    expect(fallback.selectionEnd).toBe(fallback.value.length)

    const row = screen.getByText('retry-copy').closest('li')!
    await user.click(within(row).getByRole('button', { name: '复制链接' }))
    expect(writeText).toHaveBeenCalledTimes(2)
    expect(screen.queryByLabelText('手动复制分享文案')).toBeNull()
  })

  it('preserves Xiaohongshu and Markdown callbacks and exposes accessible close controls', async () => {
    const user = userEvent.setup()
    const { props } = renderShareDialog()
    const dialog = screen.getByRole('dialog', { name: '管理分享链接' })
    expect(dialog.getAttribute('aria-modal')).toBe('true')
    await user.click(screen.getByRole('button', { name: '小红书复制' }))
    await user.click(screen.getByRole('button', { name: '导出 Markdown' }))
    await user.click(screen.getByRole('button', { name: '关闭' }))
    expect(props.onCopyXiaohongshu).toHaveBeenCalledTimes(1)
    expect(props.onExportMarkdown).toHaveBeenCalledTimes(1)
    expect(props.onClose).toHaveBeenCalledTimes(1)
  })

  it('moves focus into the dialog, traps Tab, closes with Escape, and restores the opener', async () => {
    const onClose = vi.fn()
    function Harness() {
      const [open, setOpen] = useState(false)
      return (
        <>
          <button type="button" onClick={() => setOpen(true)}>打开分享</button>
          <a href="/outside">背景链接</a>
          <ShareDialog
            articleId={42}
            articleTitle="A useful article"
            open={open}
            onClose={() => {
              onClose()
              setOpen(false)
            }}
            onCopyXiaohongshu={vi.fn()}
            onExportMarkdown={vi.fn()}
          />
        </>
      )
    }
    const user = userEvent.setup()
    render(<Harness />)
    const opener = screen.getByRole('button', { name: '打开分享' })
    await user.click(opener)

    const close = screen.getByRole('button', { name: '关闭' })
    await waitFor(() => expect(document.activeElement).toBe(close))
    await user.tab({ shift: true })
    expect(document.activeElement).toBe(screen.getByRole('button', { name: '导出 Markdown' }))
    await user.tab()
    expect(document.activeElement).toBe(close)
    await user.keyboard('{Escape}')
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(document.activeElement).toBe(opener)
  })

  it('restores the external opener across reopen after clipboard fallback autofocus', async () => {
    apiMocks.createArticleShare.mockResolvedValue(activeShare('focus-fallback', '/share/focus-fallback'))
    const user = userEvent.setup()
    vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValueOnce(new Error('denied'))

    function Harness() {
      const [open, setOpen] = useState(false)
      const [closeRequested, setCloseRequested] = useState(false)
      return (
        <>
          <button type="button" onClick={() => {
            setCloseRequested(false)
            setOpen(true)
          }}>外部分享按钮</button>
          {closeRequested && (
            <button type="button" onClick={() => setOpen(false)}>父级确认关闭</button>
          )}
          <ShareDialog
            articleId={42}
            articleTitle="A useful article"
            open={open}
            onClose={() => setCloseRequested(true)}
            onCopyXiaohongshu={vi.fn()}
            onExportMarkdown={vi.fn()}
          />
        </>
      )
    }

    render(<Harness />)
    const opener = screen.getByRole('button', { name: '外部分享按钮' })
    opener.focus()
    await user.click(opener)
    await user.click(await screen.findByRole('button', { name: '创建新链接' }))
    expect(document.activeElement).toBe(await screen.findByLabelText('手动复制分享文案'))

    await user.click(screen.getByRole('button', { name: '关闭' }))
    expect(screen.queryByLabelText('手动复制分享文案')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: '父级确认关闭' }))
    expect(document.activeElement).toBe(opener)
    await user.click(opener)
    expect(await screen.findByRole('dialog')).toBeTruthy()
    expect(screen.queryByLabelText('手动复制分享文案')).toBeNull()
    await user.click(screen.getByRole('button', { name: '关闭' }))
    fireEvent.click(screen.getByRole('button', { name: '父级确认关闭' }))
    expect(document.activeElement).toBe(opener)
  })

  it('ignores pending create and revoke results from a previous open generation', async () => {
    const createPending = deferred<ArticleShareListItem>()
    apiMocks.createArticleShare.mockReturnValue(createPending.promise)
    const user = userEvent.setup()
    const createView = renderShareDialog()
    await user.click(await screen.findByRole('button', { name: '创建新链接' }))
    createView.rerender(<ShareDialog {...createView.props} open={false} />)
    createView.rerender(<ShareDialog {...createView.props} open />)
    await screen.findByText('还没有分享链接')
    createPending.resolve(activeShare('stale-created'))
    await Promise.resolve()
    expect(screen.queryByText('stale-created')).toBeNull()
    createView.unmount()

    const revokePending = deferred<ArticleShareListItem>()
    apiMocks.listArticleShares
      .mockResolvedValueOnce([activeShare('old-row')])
      .mockResolvedValueOnce([activeShare('fresh-row')])
    apiMocks.revokeArticleShare.mockReturnValue(revokePending.promise)
    const revokeView = renderShareDialog()
    const oldRow = (await screen.findByText('old-row')).closest('li')!
    await user.click(within(oldRow).getByRole('button', { name: '撤销' }))
    revokeView.rerender(<ShareDialog {...revokeView.props} open={false} />)
    revokeView.rerender(<ShareDialog {...revokeView.props} open />)
    expect(await screen.findByText('fresh-row')).toBeTruthy()
    revokePending.resolve(revokedShare('old-row'))
    await Promise.resolve()
    expect(screen.queryByText('old-row')).toBeNull()
    expect(within(screen.getByText('fresh-row').closest('li')!).getByRole('button', { name: '撤销' })).toBeTruthy()
  })
})
