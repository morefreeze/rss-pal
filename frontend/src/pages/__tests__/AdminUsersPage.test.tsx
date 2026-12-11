import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, expect, it, vi } from 'vitest'
import AdminUsersPage from '../AdminUsersPage'
import * as users from '../../api/adminUsers'
import { api } from '../../api/client'
vi.mock('../../api/adminUsers', async original => ({ ...await original<typeof import('../../api/adminUsers')>(), getAdminUsersOverview: vi.fn(), listAdminUsers: vi.fn() }))
const overview: users.AdminUsersOverview = {
  generated_at: '2026-12-11T10:50:00Z', timezone: 'Asia/Shanghai', days: 30, exclude_admins: false,
  summary: { total_users: 2, regular_users: 1, admin_users: 1, scoped_users: 2, new_today: 1, new_yesterday: 0, new_7d: 2, new_prev_7d: 0, new_30d: 2, dau: 1, wau: 1, mau: 1 },
  daily_series: [{ day: '2026-12-10', new_users: 1, cumulative_users: 1, active_users: 0 }, { day: '2026-12-11', new_users: 1, cumulative_users: 2, active_users: 1 }],
  retention: { cohort_window_days: 30, d1_eligible: 2, d1_retained: 1, w1_eligible: 0, w1_retained: 0, d7_eligible: 0, d7_retained: 0 },
  milestones: [{ key: 'registered', label: '累计注册', users: 2 }], identity_breakdown: [{ provider: 'qq', users: 1 }],
  adoption: { total_personal_feeds: 3, active_personal_feeds: 2, invite_code_users: 1, share_users: 0, mobile_push_users: 0 },
}
const directory: users.AdminUsersList = { total: 41, limit: 20, offset: 0, items: [{ id: 42, username: 'alice', display_name: 'Alice', is_admin: false, providers: [], created_at: '2026-12-01T08:12:00Z', last_active_at: null, feed_count: 3, active_feed_count: 2, read_count: 4 }] }
beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(users.getAdminUsersOverview).mockResolvedValue(overview)
  vi.mocked(users.listAdminUsers).mockImplementation(async params => ({ ...directory, offset: params.offset }))
})
const open = () => render(<AdminUsersPage user={{ is_admin: true }} />)
it('guards non-admins and null users without requests', () => {
  const view = render(<AdminUsersPage user={null} />)
  expect(screen.getByText('仅管理员可访问用户数据')).toBeTruthy()
  view.rerender(<AdminUsersPage user={{ is_admin: false }} />)
  expect(users.getAdminUsersOverview).not.toHaveBeenCalled()
  expect(users.listAdminUsers).not.toHaveBeenCalled()
})
it('shows live 403 permission denial for each panel', async () => {
  vi.mocked(users.getAdminUsersOverview).mockRejectedValue({ response: { status: 403 } })
  vi.mocked(users.listAdminUsers).mockRejectedValue({ response: { status: 403 } })
  open()
  await waitFor(() => expect(screen.getAllByRole('alert')).toHaveLength(2))
  expect(screen.getAllByRole('alert').every(x => x.textContent?.includes('仅管理员可访问用户数据'))).toBe(true)
})
it('passes range, exclusions, segment, sort and resets pagination for filters', async () => {
  open(); await screen.findByText('Alice')
  fireEvent.click(screen.getByRole('button', { name: '近 7 天' }))
  await waitFor(() => expect(users.getAdminUsersOverview).toHaveBeenLastCalledWith({ days: 7, exclude_admins: false }, expect.any(AbortSignal)))
  for (const action of [
    () => fireEvent.click(screen.getByLabelText('排除管理员')),
    () => fireEvent.click(screen.getByRole('button', { name: '近7天活跃' })),
    () => fireEvent.change(screen.getByLabelText('用户排序'), { target: { value: 'feeds_desc' } }),
  ]) {
    fireEvent.click(screen.getByRole('button', { name: '下一页' }))
    await waitFor(() => expect(users.listAdminUsers).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 20 }), expect.any(AbortSignal)))
    action()
    await waitFor(() => expect(users.listAdminUsers).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 0 }), expect.any(AbortSignal)))
  }
  expect(users.listAdminUsers).toHaveBeenLastCalledWith(expect.objectContaining({ exclude_admins: true, segment: 'active_7d', sort: 'feeds_desc', limit: 20 }), expect.any(AbortSignal))
})
it('debounces search for 300ms and resets offset', async () => {
  open(); await screen.findByText('Alice')
  fireEvent.click(screen.getByRole('button', { name: '下一页' }))
  await waitFor(() => expect(users.listAdminUsers).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 20 }), expect.any(AbortSignal)))
  vi.useFakeTimers()
  try {
    const count = vi.mocked(users.listAdminUsers).mock.calls.length
    fireEvent.change(screen.getByLabelText('搜索用户'), { target: { value: ' alice ' } })
    await act(async () => { vi.advanceTimersByTime(299) })
    expect(users.listAdminUsers).toHaveBeenCalledTimes(count)
    await act(async () => { vi.advanceTimersByTime(1) })
    expect(users.listAdminUsers).toHaveBeenLastCalledWith(expect.objectContaining({ q: 'alice', offset: 0 }), expect.any(AbortSignal))
  } finally { vi.useRealTimers() }
})
it('safely renders zero denominators, small cohorts and no activity', async () => {
  vi.mocked(users.getAdminUsersOverview).mockResolvedValue({ ...overview, summary: { ...overview.summary, scoped_users: 0, mau: 0 } })
  open(); await screen.findByText('Alice')
  expect(await screen.findByText('样本较小')).toBeTruthy()
  expect(screen.getByText('暂无记录')).toBeTruthy()
  expect(screen.getByText('纯密码')).toBeTruthy()
  expect(document.body.textContent).not.toMatch(/NaN|Infinity/)
  expect(document.body.textContent).toContain('+2（前7天为0）')
})
it.each(['overview', 'list'] as const)('isolates %s failure and retries only that panel', async side => {
  if (side === 'overview') vi.mocked(users.getAdminUsersOverview).mockRejectedValueOnce(new Error('network'))
  else vi.mocked(users.listAdminUsers).mockRejectedValueOnce(new Error('network'))
  open(); const alert = await screen.findByRole('alert')
  if (side === 'overview') expect(await screen.findByText('Alice')).toBeTruthy()
  else expect(await screen.findByText('全站 2 · 普通 1 · 管理员 1')).toBeTruthy()
  fireEvent.click(within(alert).getByRole('button', { name: '重试' }))
  await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
  expect(users.getAdminUsersOverview).toHaveBeenCalledTimes(side === 'overview' ? 2 : 1)
  expect(users.listAdminUsers).toHaveBeenCalledTimes(side === 'list' ? 2 : 1)
})
it('refreshes both independently and supports chart roving focus, tooltip and Escape', async () => {
  open(); const group = await screen.findByRole('group', { name: '每日用户趋势' })
  const bars = within(group).getAllByRole('button')
  expect(bars[0].tabIndex).toBe(0); expect(bars[1].tabIndex).toBe(-1)
  act(() => bars[0].focus())
  expect(screen.getByRole('tooltip').textContent).toContain('累计用户')
  fireEvent.keyDown(bars[0], { key: 'ArrowRight' })
  expect(document.activeElement).toBe(bars[1])
  expect(bars[1].getAttribute('aria-describedby')).toBe(screen.getByRole('tooltip').id)
  fireEvent.keyDown(bars[1], { key: 'Escape' })
  expect(screen.queryByRole('tooltip')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await waitFor(() => expect(users.getAdminUsersOverview).toHaveBeenCalledTimes(2))
  expect(users.listAdminUsers).toHaveBeenCalledTimes(2)
})
it('aborts superseded requests and ignores stale results from both APIs', async () => {
  let resolveOverview!: (data: users.AdminUsersOverview) => void
  let resolveList!: (data: users.AdminUsersList) => void
  vi.mocked(users.getAdminUsersOverview).mockReturnValueOnce(new Promise(resolve => { resolveOverview = resolve }))
  vi.mocked(users.listAdminUsers).mockReturnValueOnce(new Promise(resolve => { resolveList = resolve }))
  open()
  const firstOverviewSignal = vi.mocked(users.getAdminUsersOverview).mock.calls[0][1]!
  const firstListSignal = vi.mocked(users.listAdminUsers).mock.calls[0][1]!
  fireEvent.click(screen.getByLabelText('排除管理员'))
  await screen.findByText('Alice')
  expect(firstOverviewSignal.aborted).toBe(true); expect(firstListSignal.aborted).toBe(true)
  await act(async () => { resolveOverview({ ...overview, summary: { ...overview.summary, scoped_users: 999 } }); resolveList({ ...directory, items: [{ ...directory.items[0], display_name: 'Stale' }] }) })
  expect(screen.queryByText('999')).toBeNull(); expect(screen.queryByText('Stale')).toBeNull()
})
it('distinguishes empty directory and resets filtered empty state', async () => {
  vi.mocked(users.listAdminUsers).mockResolvedValue({ ...directory, total: 0, items: [] })
  open(); expect(await screen.findByText('暂无用户')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '未订阅' }))
  expect(await screen.findByText('当前筛选条件下无匹配用户')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '重置筛选' }))
  await waitFor(() => expect(users.listAdminUsers).toHaveBeenLastCalledWith(expect.objectContaining({ segment: 'all', offset: 0 }), expect.any(AbortSignal)))
})
it.each([20, 0])('recovers shrinking trailing pages when total becomes %i', async total => {
  let currentTotal = 21
  vi.mocked(users.listAdminUsers).mockImplementation(async params => ({ ...directory, total: currentTotal, offset: params.offset, items: params.offset >= currentTotal ? [] : directory.items }))
  open(); await screen.findByText('Alice')
  fireEvent.click(screen.getByRole('button', { name: '已订阅' }))
  await waitFor(() => expect(users.listAdminUsers).toHaveBeenLastCalledWith(expect.objectContaining({ segment: 'subscribed', offset: 0 }), expect.any(AbortSignal)))
  await screen.findByText('Alice')
  fireEvent.click(screen.getByRole('button', { name: '下一页' }))
  await screen.findByText('第 21–21 条，共 21 位用户')
  currentTotal = total
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await waitFor(() => expect(users.listAdminUsers).toHaveBeenLastCalledWith(expect.objectContaining({ segment: 'subscribed', offset: 0 }), expect.any(AbortSignal)))
  if (total === 0) expect(await screen.findByText('共 0 位用户')).toBeTruthy()
  else expect(await screen.findByText('第 1–1 条，共 20 位用户')).toBeTruthy()
  expect(document.body.textContent).not.toContain('第 0–20 条')
})
it('returns directly to the last valid nonzero page after a larger shrink', async () => {
  let total = 61
  vi.mocked(users.listAdminUsers).mockImplementation(async params => ({ ...directory, total, offset: params.offset, items: params.offset >= total ? [] : directory.items }))
  open(); await screen.findByText('Alice')
  for (const offset of [20, 40, 60]) {
    fireEvent.click(screen.getByRole('button', { name: '下一页' }))
    await screen.findByText(`第 ${offset + 1}–${offset + 1} 条，共 61 位用户`)
  }
  total = 21
  fireEvent.click(screen.getByRole('button', { name: '刷新' }))
  await screen.findByText('第 21–21 条，共 21 位用户')
  expect(users.listAdminUsers).toHaveBeenLastCalledWith(expect.objectContaining({ offset: 20 }), expect.any(AbortSignal))
  expect(screen.queryByText('当前筛选条件下无匹配用户')).toBeNull()
})
it('renders exact zero-denominator retention and activity placeholders', async () => {
  vi.mocked(users.getAdminUsersOverview).mockResolvedValue({ ...overview, summary: { ...overview.summary, scoped_users: 0, dau: 0, mau: 0 }, retention: { ...overview.retention, d1_eligible: 0, d1_retained: 0 } })
  open(); const region = await screen.findByRole('region', { name: '留存与生命周期里程碑' })
  expect(within(region).getAllByText('—', { selector: 'dd' })).toHaveLength(3)
  expect(within(region).getAllByText('0/0', { exact: true })).toHaveLength(3)
  expect(screen.getAllByText('占当前范围 —', { exact: true })).toHaveLength(2)
  expect(screen.getByText('黏性 DAU/MAU —', { exact: true })).toBeTruthy()
})
it('renders an empty daily series without bars or invalid averages', async () => {
  vi.mocked(users.getAdminUsersOverview).mockResolvedValue({ ...overview, daily_series: [] })
  open(); expect(await screen.findByText('暂无每日趋势数据')).toBeTruthy()
  const region = screen.getByRole('region', { name: '每日趋势' })
  expect(within(region).queryByRole('group', { name: '每日用户趋势' })).toBeNull()
  expect(within(region).getAllByText('—', { selector: 'dd' })).toHaveLength(3)
  expect(within(region).getByText('查看每日趋势明细')).toBeTruthy()
  expect(region.textContent).not.toMatch(/NaN|Infinity/)
})
it('keeps 90-day edge tooltips outside the clipping scrollport and navigates left', async () => {
  vi.mocked(users.getAdminUsersOverview).mockResolvedValue({ ...overview, days: 90, daily_series: Array.from({ length: 90 }, (_, i) => ({ day: `day-${i}`, new_users: i, cumulative_users: i, active_users: i })) })
  open(); const group = await screen.findByRole('group', { name: '每日用户趋势' })
  const bars = within(group).getAllByRole('button')
  const scroll = screen.getByLabelText('趋势图横向滚动区域')
  act(() => bars[89].focus())
  const tooltip = screen.getByRole('tooltip')
  expect(scroll.contains(tooltip)).toBe(false)
  expect(tooltip.textContent).toContain('day-89')
  fireEvent.pointerLeave(group)
  expect(screen.getByRole('tooltip').textContent).toContain('day-89')
  scroll.scrollLeft = 400
  fireEvent.scroll(scroll)
  expect(screen.getByRole('tooltip').textContent).toContain('day-89')
  fireEvent.keyDown(bars[89], { key: 'ArrowLeft' })
  expect(document.activeElement).toBe(bars[88])
  expect(screen.getByRole('tooltip').textContent).toContain('day-88')
  act(() => bars[0].focus())
  expect(screen.getByRole('tooltip').textContent).toContain('day-0')
  fireEvent.keyDown(bars[0], { key: 'ArrowLeft' })
  expect(document.activeElement).toBe(bars[0])
})
it('API wrappers use exact paths, params and cancellation signals', async () => {
  const real = await vi.importActual<typeof import('../../api/adminUsers')>('../../api/adminUsers')
  const get = vi.spyOn(api, 'get').mockResolvedValue({ data: overview })
  try {
    const signal = new AbortController().signal
    const params = { days: 90 as const, exclude_admins: true }
    expect(await real.getAdminUsersOverview(params, signal)).toBe(overview)
    expect(get).toHaveBeenLastCalledWith('/admin/users/overview', { params, signal })
    get.mockResolvedValue({ data: directory })
    const filters: users.AdminUsersListParams = { q: 'alice', segment: 'no_feeds', exclude_admins: false, sort: 'created_desc', limit: 20, offset: 0 }
    expect(await real.listAdminUsers(filters, signal)).toBe(directory)
    expect(get).toHaveBeenLastCalledWith('/admin/users/list', { params: filters, signal })
  } finally { get.mockRestore() }
})
