import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import AdminFeedbackPage from '../AdminFeedbackPage'
import * as api from '../../api/feedback'
vi.mock('../../api/feedback', async importOriginal => ({ ...await importOriginal<typeof import('../../api/feedback')>(), listAdminFeedback: vi.fn(), getAdminFeedback: vi.fn(), updateAdminFeedback: vi.fn(), deleteAdminFeedback: vi.fn() }))
const item: api.AdminFeedbackDTO = { id: 42, user_id: 7, username: 'alice', nickname: 'Alice', category: 'bug', title: '加载问题', content: '正文无法加载', contact: 'alice@example.com', page_url: '/articles/7', client_context: { viewport: '390x844' }, status: 'open', admin_reply: '', admin_note: '内部记录', replied_by: null, replied_at: null, resolved_at: null, created_at: '2026-12-10T11:00:00Z', updated_at: '2026-12-10T11:00:00Z', attachments: [] }
const counts = { total: 30, open: 12, in_progress: 8, resolved: 6, closed: 4 }
beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.listAdminFeedback).mockResolvedValue({ items: [item], total: 1, limit: 20, offset: 0, counts })
  vi.mocked(api.getAdminFeedback).mockResolvedValue(item)
  vi.mocked(api.updateAdminFeedback).mockResolvedValue({ ...item, status: 'resolved', admin_reply: '已修复', admin_note: '排查完成' })
  vi.mocked(api.deleteAdminFeedback).mockResolvedValue({ deleted: true })
})
const open = () => render(<AdminFeedbackPage user={{ is_admin: true }} />)
const detail = async () => { fireEvent.click(await screen.findByRole('button', { name: /#42 加载问题/ })); return screen.findByRole('region', { name: '反馈详情 #42' }) }
it('guards non-admin without making requests', () => {
  render(<AdminFeedbackPage user={{ is_admin: false }} />)
  expect(screen.getByText('仅管理员可访问用户反馈')).toBeTruthy()
  expect(api.listAdminFeedback).not.toHaveBeenCalled()
})
it('shows global counts and passes status/category/source/search to API', async () => {
  open()
  fireEvent.click(await screen.findByRole('button', { name: '待处理 12' }))
  await waitFor(() => expect(api.listAdminFeedback).toHaveBeenLastCalledWith(expect.objectContaining({ status: 'open', offset: 0 })))
  fireEvent.change(screen.getByLabelText('反馈类型筛选'), { target: { value: 'feature' } })
  fireEvent.change(screen.getByLabelText('反馈来源筛选'), { target: { value: 'anonymous' } })
  fireEvent.change(screen.getByLabelText('搜索反馈'), { target: { value: '#42' } })
  fireEvent.click(screen.getByRole('button', { name: '搜索' }))
  await waitFor(() => expect(api.listAdminFeedback).toHaveBeenLastCalledWith(expect.objectContaining({ status: 'open', category: 'feature', source: 'anonymous', q: '#42' })))
  expect(screen.getByRole('button', { name: '全部 30' })).toBeTruthy()
})
it('loads detail and saves public reply separately from private note', async () => {
  open(); const region = await detail()
  expect(api.getAdminFeedback).toHaveBeenCalledWith(42)
  expect(within(region).getByText('alice@example.com')).toBeTruthy()
  expect(within(region).getByRole('link', { name: '/articles/7' }).getAttribute('href')).toBe('/articles/7')
  expect(within(region).getByText(/390x844/)).toBeTruthy()
  fireEvent.change(within(region).getByLabelText('处理状态'), { target: { value: 'resolved' } })
  fireEvent.change(within(region).getByLabelText('管理员回复（登录用户可见）'), { target: { value: '已修复' } })
  fireEvent.change(within(region).getByLabelText('内部备注（仅管理员可见）'), { target: { value: '排查完成' } })
  fireEvent.click(within(region).getByRole('button', { name: '保存修改' }))
  await waitFor(() => expect(api.updateAdminFeedback).toHaveBeenCalledWith(42, { status: 'resolved', admin_reply: '已修复', admin_note: '排查完成' }))
  expect(await screen.findByText('反馈已更新')).toBeTruthy()
})
it.each(['javascript:alert(1)', 'data:text/html,x', '//evil.example', '/\\evil.example'])('never renders unsafe page_url as a link: %s', async page_url => {
  vi.mocked(api.getAdminFeedback).mockResolvedValue({ ...item, page_url })
  open(); const region = await detail()
  expect(within(region).queryByRole('link', { name: page_url })).toBeNull()
  expect(within(region).getByText(page_url)).toBeTruthy()
})
it('requires delete confirmation and refreshes the list after deleting', async () => {
  const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
  open(); const region = await detail()
  fireEvent.click(within(region).getByRole('button', { name: '删除反馈' }))
  expect(api.deleteAdminFeedback).not.toHaveBeenCalled()
  confirm.mockReturnValue(true)
  fireEvent.click(within(region).getByRole('button', { name: '删除反馈' }))
  await waitFor(() => expect(api.deleteAdminFeedback).toHaveBeenCalledWith(42))
  expect(await screen.findByText('反馈已删除')).toBeTruthy()
  expect(api.listAdminFeedback).toHaveBeenCalledTimes(2)
  confirm.mockRestore()
})
it('paginates, refreshes, handles errors without claiming success', async () => {
  vi.mocked(api.listAdminFeedback).mockResolvedValue({ items: [item], total: 21, limit: 20, offset: 0, counts })
  open(); await screen.findByRole('button', { name: /#42 加载问题/ })
  fireEvent.click(screen.getByRole('button', { name: '下一页' }))
  await waitFor(() => expect(api.listAdminFeedback).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 20 })))
  fireEvent.click(screen.getByRole('button', { name: '上一页' }))
  await waitFor(() => expect(api.listAdminFeedback).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 0 })))
  vi.mocked(api.listAdminFeedback).mockRejectedValueOnce(new Error('network'))
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  expect((await screen.findByRole('alert')).textContent).toContain('加载反馈失败')
})
it('ignores stale detail requests after selecting a different row', async () => {
  const other = { ...item, id: 43, title: '另一反馈' }
  vi.mocked(api.listAdminFeedback).mockResolvedValue({ items: [item, other], total: 2, limit: 20, offset: 0, counts })
  let resolve!: (v: api.AdminFeedbackDTO) => void
  vi.mocked(api.getAdminFeedback).mockReturnValueOnce(new Promise(r => { resolve = r })).mockResolvedValueOnce(other)
  open(); fireEvent.click(await screen.findByRole('button', { name: /#42 加载问题/ }))
  fireEvent.click(screen.getByRole('button', { name: /#43 另一反馈/ }))
  await screen.findByRole('region', { name: '反馈详情 #43' })
  await act(async () => resolve(item))
  expect(screen.queryByRole('region', { name: '反馈详情 #42' })).toBeNull()
})
