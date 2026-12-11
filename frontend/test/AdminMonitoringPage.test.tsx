import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import AdminMonitoringPage from '../src/pages/AdminMonitoringPage'

const api = vi.hoisted(() => ({ getAdminMonitoring: vi.fn(), resetAdminMonitoringAIRetries: vi.fn() }))
const zaiApi = vi.hoisted(() => ({ getZAIQuota: vi.fn() }))
vi.mock('../src/api/monitoring', () => api)
vi.mock('../src/api/adminAI', () => zaiApi)

describe('管理员运行监控', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    zaiApi.getZAIQuota.mockResolvedValue({ fetched_at: '2026-09-16T10:00:00Z', cached: true, cache_ttl_seconds: 120, keys: [] })
  })

  it('普通用户不能请求管理员统计', () => {
    render(<AdminMonitoringPage user={{ is_admin: false }} />)
    expect(screen.getByText('仅管理员可访问运行监控')).toBeTruthy()
    expect(api.getAdminMonitoring).not.toHaveBeenCalled()
  })

  it('故障显示不可用且可重试，不显示健康零值', async () => {
    api.getAdminMonitoring.mockRejectedValue(new Error('unavailable'))
    render(<AdminMonitoringPage user={{ is_admin: true }} />)
    await screen.findByText('监控数据暂不可用，请稍后重试')
    fireEvent.click(screen.getByRole('button', { name: '刷新' }))
    await waitFor(() => expect(api.getAdminMonitoring).toHaveBeenCalledTimes(2))
    expect(screen.queryByText('当前无异常')).toBeNull()
  })
})

const snapshot = {
  generated_at: '2026-09-16T10:00:00Z', collection_available_since: '2026-09-16T08:00:00Z',
  window_start: '2026-09-15T10:00:00Z', window_end: '2026-09-16T10:00:00Z', hours: 24,
  status: 'no_data', retention_days: 30, registration: { attempts: 0, success: 0, failed: 0 },
  captcha: { success: 0, rejected: 0, unavailable: 0 }, limit_total: 0, time_series: [], groups: [],
  queues: [{ name: 'summary', status: 'available', waiting: 4, running: null, failed: null, expired: null, oldest_wait_seconds: 2400, snapshot_at: '2026-09-16T10:00:00Z', note: '仅计算启用订阅的可执行任务' }],
  cost: { utc_day: '2026-09-16', ledger_retention_note: '每日账本按 UTC 统计', estimate_status: 'not_configured', estimated_today: null, daily_alert_budget: null, currency: 'CNY', by_task: [], by_user: [] },
  alerts: [{ code: 'summary_wait', severity: 'warning', message: '摘要等待超过 30 分钟', value: 2400, threshold: 1800 }],
  recent_events: [], next_before_id: null, captcha_expires_at: null, collection_dropped: 0,
}

it('展示积压告警、未配置成本和采集起点，历史无数据不显示零故障', async () => {
  api.getAdminMonitoring.mockResolvedValue(snapshot)
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  await screen.findByText('提醒 · 摘要等待超过 30 分钟')
  expect(screen.getByText('暂无可计费用量')).toBeTruthy()
  expect(screen.getByText('尚无事件数据，不能据此判断历史无故障。')).toBeTruthy()
  expect(screen.getByText(/最老等待 40 分钟/)).toBeTruthy()
  expect(screen.getByText(/采集开始/)).toBeTruthy()
})

it('切换窗口后丢弃旧请求结果', async () => {
  let resolveOld!: (v: unknown) => void
  api.getAdminMonitoring.mockReturnValueOnce(new Promise(r => { resolveOld = r })).mockResolvedValue({ ...snapshot, alerts: [] })
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  fireEvent.change(screen.getByLabelText('统计范围'), { target: { value: '168' } })
  await screen.findByText('尚无事件数据，不能据此判断历史无故障。')
  resolveOld(snapshot)
  await waitFor(() => expect(api.getAdminMonitoring).toHaveBeenLastCalledWith(168, undefined, expect.any(AbortSignal)))
  expect(screen.queryByText('提醒 · 摘要等待超过 30 分钟')).toBeNull()
})

it('更早事件采用游标且切换范围重置游标', async () => {
  api.getAdminMonitoring.mockResolvedValue({ ...snapshot, next_before_id: 42 })
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  fireEvent.click(await screen.findByRole('button', { name: '更早事件' }))
  await waitFor(() => expect(api.getAdminMonitoring).toHaveBeenLastCalledWith(24, 42, expect.any(AbortSignal)))
  fireEvent.change(screen.getByLabelText('统计范围'), { target: { value: '1' } })
  await waitFor(() => expect(api.getAdminMonitoring).toHaveBeenLastCalledWith(1, undefined, expect.any(AbortSignal)))
})


it('自动刷新只在页面可见时发起，卸载后停止', async () => {
  vi.useFakeTimers()
  const hidden = vi.spyOn(document, 'hidden', 'get')
  api.getAdminMonitoring.mockClear().mockResolvedValue(snapshot)
  try {
    const view = render(<AdminMonitoringPage user={{ is_admin: true }} />)
    await act(async () => { await Promise.resolve() })
    hidden.mockReturnValue(true)
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000) })
    expect(api.getAdminMonitoring).toHaveBeenCalledTimes(1)
    hidden.mockReturnValue(false)
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000) })
    expect(api.getAdminMonitoring).toHaveBeenCalledTimes(2)
    view.unmount()
    await vi.advanceTimersByTimeAsync(60_000)
    expect(api.getAdminMonitoring).toHaveBeenCalledTimes(2)
  } finally { hidden.mockRestore(); vi.useRealTimers() }
})

it('按 token 展示美元估算，缺失 usage 明确提示', async () => {
  api.getAdminMonitoring.mockResolvedValue({ ...snapshot, token_cost: {
    currency: 'USD', collection_since: '2026-09-24T00:00:00Z', estimated_today: 0.202, today_missing: 1,
    rates: [{provider:'api.z.ai',model:'glm-5.3-flash',input:.15,cached:.03,output:.5}],
    by_model: [{provider:'api.z.ai',model:'glm-5.3-flash',calls:2,missing_usage:1,unpriced_calls:0,input_tokens:1000000,cached_tokens:400000,output_tokens:200000,cost_usd:.202}],
  } })
  render(<AdminMonitoringPage user={{is_admin:true}} />)
  await screen.findByText('今日 token 估算成本')
  expect(screen.getAllByText('$0.202000').length).toBe(2)
  expect(screen.getByText(/今日 1 次请求缺少用量或单价/)).toBeTruthy()
  expect(screen.getByText('单价（USD / 百万 token）')).toBeTruthy()
  expect(screen.queryByText('估算单价/次')).toBeNull()
})

it('按源展示退避和停止状态，区分历史终止任务', async () => {
 api.getAdminMonitoring.mockResolvedValue({...snapshot, explore_source_states: {active: 10, retry_wait: 3, retry_exhausted: 2, unavailable: 4, ineligible: 5}})
 render(<AdminMonitoringPage user={{is_admin: true}} />)
 await screen.findByText('探索源状态')
 expect(screen.getByText(/暂时不可访问 \/ 等待重试 3/)).toBeTruthy()
 expect(screen.getByText(/重试耗尽 2/)).toBeTruthy()
 expect(screen.getByText(/确定不可用 4/)).toBeTruthy()
 expect(screen.getByText(/不符合收录条件 5/)).toBeTruthy()
})

it('展示探索首轮完成预估和估算范围', async () => {
  api.getAdminMonitoring.mockResolvedValue({ ...snapshot, explore_estimate: { status: 'estimated', waiting: 501, batches: 2, sample_count: 12, seconds: 90000, completion_at: '2026-10-10T05:40:00Z' } })
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  await screen.findByText(/约 1 天 1 小时.*完成首轮处理（2 批）/)
  expect(screen.getByText(/不含退避等待、新增任务和后续重试/)).toBeTruthy()
})

it.each([
  ['empty', '当前无可执行积压'],
  ['busy', '任务停滞或等待恢复，暂无法估算'],
  ['insufficient_data', '近期样本不足，暂无法估算'],
])('预估状态 %s 不伪造完成时间', async (status, message) => {
  api.getAdminMonitoring.mockResolvedValue({ ...snapshot, explore_estimate: { status, waiting: 0, batches: 0, sample_count: 0 } })
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  await screen.findByText(message)
  expect(screen.queryByText(/预计.*完成首轮/)).toBeNull()
})

it('历史年龄不再展示为当前阻塞，正常消费显示进展', async () => {
 api.getAdminMonitoring.mockResolvedValue({...snapshot, alerts:[], explore_health:{status:'healthy',last_progress_at:'2026-10-10T09:00:00Z',no_progress_seconds:30}, queues:[{name:'explore_fetch_queue',status:'available',waiting:500,running:5,failed:100,expired:0,deferred:300,oldest_wait_seconds:25951*60,ready_wait_seconds:120,snapshot_at:snapshot.generated_at,note:'当前任务已到期'}]})
 render(<AdminMonitoringPage user={{is_admin:true}} />)
 await screen.findByText(/探索处理正常/)
 expect(screen.getByText(/可执行 500.*执行中 5.*退避等待 300/)).toBeTruthy()
 expect(screen.queryByText(/最老等待 25951/)).toBeNull()
 expect(screen.getByText('历史记录详情')).toBeTruthy()
})

it('额度耗尽显示恢复时间而非重复拦截次数', async () => {
 api.getAdminMonitoring.mockResolvedValue({...snapshot, alerts:[], quota_exhaustions:[{task_type:'subscription_fetch',user_id:1,reason:'user_daily',retry_at:'2026-10-11T00:00:00Z',used:10000,limit:10000}]})
 render(<AdminMonitoringPage user={{is_admin:true}} />)
 await screen.findByText('额度等待恢复')
 expect(screen.getByText(/订阅抓取.*用户 #1.*10,000.*10,000/)).toBeTruthy()
 expect(screen.getByText(/恢复时间/)).toBeTruthy()
})

it('展示按浏览器去重的流量和实际新增用户，并支持 3／6 小时窗口', async () => {
  api.getAdminMonitoring.mockResolvedValue({
    ...snapshot,
    new_users: 4,
    traffic: {
      collection_since: '2026-09-16T08:00:00Z', partial: true, page_views: 27, visitors: 8,
      time_series: [{ at: '2026-09-16T09:00:00Z', page_views: 27, visitors: 8 }],
      by_source: [{ source: 'campaign', page_views: 9 }],
    },
  })
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  await screen.findByText('页面访问量')
  expect(screen.getByText('独立访客')).toBeTruthy()
  expect(screen.getByText('新增用户')).toBeTruthy()
  expect(screen.getByText('仅覆盖采集开始后的流量')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('统计范围'), { target: { value: '6' } })
  await waitFor(() => expect(api.getAdminMonitoring).toHaveBeenLastCalledWith(6, undefined, expect.any(AbortSignal)))
})

it('悬停事件柱显示分类数值，键盘可查看相邻时间', async () => {
  api.getAdminMonitoring.mockResolvedValue({
    ...snapshot,
    status: 'available',
    time_series: [
      { at: '2026-09-16T08:00:00Z', registration_success: 2, registration_failed: 0, captcha_rejected: 0, captcha_unavailable: 0, limit_denied: 42 },
      { at: '2026-09-16T09:00:00Z', registration_success: 0, registration_failed: 0, captcha_rejected: 0, captcha_unavailable: 0, limit_denied: 7 },
    ],
  })
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  const chart = await screen.findByRole('group', { name: '事件数量趋势' })
  const [first, second] = within(chart).getAllByRole('button')
  fireEvent.pointerEnter(first)
  expect(within(screen.getByRole('tooltip')).getByText('42')).toBeTruthy()
  expect(within(screen.getByRole('tooltip')).getByText('注册请求成功')).toBeTruthy()
  fireEvent.pointerLeave(chart)
  expect(screen.queryByRole('tooltip')).toBeNull()
  act(() => first.focus())
  fireEvent.keyDown(first, { key: 'ArrowRight' })
  expect(document.activeElement).toBe(second)
  expect(within(screen.getByRole('tooltip')).getByText('7')).toBeTruthy()
  fireEvent.keyDown(second, { key: 'Escape' })
  expect(screen.queryByRole('tooltip')).toBeNull()
})

it('展示六阶段漏斗、入口 UV 和不完整窗口，零分母不显示伪造转化率', async () => {
  const steps = ['public_view', 'cta_click', 'register_success', 'first_subscribe', 'first_read', 'd1_return']
    .map((step, i) => ({ step, events: [30, 10, 0, 0, 2, 1][i], visitors: [20, 5, 0, 0, 2, 1][i] }))
  api.getAdminMonitoring.mockResolvedValue({ ...snapshot, funnel: {
    collection_since: snapshot.generated_at, partial: true, steps,
    by_entry: ['landing', 'share', 'direct', 'other'].map(entry => ({ entry, steps })),
  } })
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  const section = await screen.findByRole('region', { name: '转化漏斗' })
  const chart = within(section).getByRole('list', { name: '六阶段转化明细' })
  expect(within(chart).getAllByText('25.0%')).toHaveLength(2)
  expect(within(chart).getByText('50.0%')).toBeTruthy()
  expect(within(chart).getAllByText('—')).toHaveLength(3)
  expect(within(section).getByText(/所选窗口不完整/)).toBeTruthy()
  fireEvent.click(within(section).getByRole('button', { name: '文章分享' }))
  expect(within(section).getByRole('button', { name: '文章分享' }).getAttribute('aria-pressed')).toBe('true')
  expect(within(section).getByRole('button', { name: '直接访问' })).toBeTruthy()
  expect(within(section).getByText(/并非同一批用户的顺序转化/)).toBeTruthy()
})

it('漏斗未部署时保持其他监控可用', async () => {
  api.getAdminMonitoring.mockResolvedValue(snapshot)
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  await screen.findByText('漏斗统计暂不可用')
})

it('展示核心稳定性并明确无样本和不可用指标', async () => {
  api.getAdminMonitoring.mockResolvedValue({ ...snapshot, stability: {
    process: 'api', at: snapshot.generated_at, ai_status: 'available',
    ai: [{ task: 'summary', completed: 5, failed: 1, terminal_failed: 2, failure_ratio: .2 },
      { task: 'classification', completed: 0, failed: 0, terminal_failed: 0, failure_ratio: 0 }],
    pools: { api: { open: 10, in_use: 7, idle: 3, max_open: 40, wait_count: 123, wait_duration_seconds: 1.25 } },
    disk_path: '/backups', disk_free_ratio: null, heap_alloc_bytes: 1048576,
    runtime_sys_bytes: 2097152, cgroup_bytes: 90, cgroup_limit_bytes: 100,
  } })
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  const section = (await screen.findByText('核心稳定性')).closest('section')!
  expect(within(section).getByText(/可用空间：不可用/)).toBeTruthy()
  expect(within(section).getByText(/容器内存 90.0%/)).toBeTruthy()
  expect(within(section).getByText('10 / 7 / 3')).toBeTruthy()
  expect(within(section).getByText('123')).toBeTruthy()
  expect(within(section).getByText('1.25')).toBeTruthy()
  expect(within(section).getByText('20.0%')).toBeTruthy()
  expect(within(section).getByText('无样本')).toBeTruthy()
  expect(within(section).getAllByRole('button', { name: '重置重试' })).toHaveLength(1)
})

it('支持在核心稳定性面板一键重置耗尽的 AI 重试任务', async () => {
  api.getAdminMonitoring.mockClear().mockResolvedValue({ ...snapshot, stability: {
    process: 'api', at: snapshot.generated_at, ai_status: 'available',
    ai: [{ task: 'summary', completed: 5, failed: 0, terminal_failed: 0, failure_ratio: 0 },
      { task: 'classification', completed: 5, failed: 1, terminal_failed: 1, failure_ratio: .2 }],
    pools: {}, disk_path: '/backups', disk_free_ratio: 0.5, heap_alloc_bytes: 1048576,
    runtime_sys_bytes: 2097152, cgroup_bytes: null, cgroup_limit_bytes: null,
  } })
  api.resetAdminMonitoringAIRetries.mockClear().mockResolvedValue({ task: 'classification', reset_count: 1 })
  render(<AdminMonitoringPage user={{ is_admin: true }} />)
  const btn = await screen.findByRole('button', { name: '重置重试' })
  fireEvent.click(btn)
  await waitFor(() => expect(api.resetAdminMonitoringAIRetries).toHaveBeenCalledWith('classification'))
  await screen.findByText('已重置 1 条分类耗尽任务，worker 将自动重新处理')
  await waitFor(() => expect(api.getAdminMonitoring).toHaveBeenCalledTimes(2))
})
