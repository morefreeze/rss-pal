import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AxiosError } from 'axios'
import AIBudgetPanel from '../src/components/AIBudgetPanel'
import {
  getAdminAIBudgets,
  releaseAdminAIBacklog,
  updateAdminAIBudgets,
  type AdminAIBudgetsResponse,
} from '../src/api/adminAI'

vi.mock('../src/api/adminAI', () => ({
  getAdminAIBudgets: vi.fn(),
  updateAdminAIBudgets: vi.fn(),
  releaseAdminAIBacklog: vi.fn(),
}))

function makeSampleResponse(overrides?: Partial<AdminAIBudgetsResponse>): AdminAIBudgetsResponse {
  return {
    revision: 5,
    utc_day: '2026-10-01',
    next_reset_at: '2099-10-02T00:00:00Z',
    updated_at: '2026-10-01T02:30:00Z',
    buckets: [
      {
        bucket: 'ai_auto',
        group: 'ai',
        label: '自动总结',
        description: '订阅文章抓取后自动触发的 AI 摘要任务',
        today_attempts: 500,
        active_leases: 2,
        overridden: false,
        effective: { global_daily: 500, daily: 100, global_concurrent: 4, concurrent: 2 },
        default: { global_daily: 500, daily: 100, global_concurrent: 4, concurrent: 2 },
      },
      {
        bucket: 'ai_manual',
        group: 'ai',
        label: '手动总结',
        description: '用户手动点击生成的 AI 摘要任务',
        today_attempts: 170,
        active_leases: 1,
        overridden: true,
        effective: { global_daily: 200, daily: 40, global_concurrent: 6, concurrent: 2 },
        default: { global_daily: 150, daily: 30, global_concurrent: 4, concurrent: 2 },
      },
      {
        bucket: 'ai_briefing',
        group: 'ai',
        label: 'AI 简报',
        description: '每日 AI 简报生成任务',
        today_attempts: 10,
        active_leases: 0,
        overridden: false,
        effective: { global_daily: 100, daily: 5, global_concurrent: 2, concurrent: 1 },
        default: { global_daily: 100, daily: 5, global_concurrent: 2, concurrent: 1 },
      },
      {
        bucket: 'subscription_fetch',
        group: 'system',
        label: '订阅源刷新',
        description: '后台定时拉取订阅源更新',
        today_attempts: 120,
        active_leases: 3,
        overridden: true,
        effective: { global_daily: 3000, daily: 500, global_concurrent: 16, concurrent: 4 },
        default: { global_daily: 2000, daily: 400, global_concurrent: 12, concurrent: 4 },
      },
      {
        bucket: 'background_fetch',
        group: 'system',
        label: '后台正文抓取',
        description: '后台补抓文章全文',
        today_attempts: 50,
        active_leases: 1,
        overridden: false,
        effective: { global_daily: 1000, daily: 200, global_concurrent: 8, concurrent: 2 },
        default: { global_daily: 1000, daily: 200, global_concurrent: 8, concurrent: 2 },
      },
    ],
    ...overrides,
  }
}

describe('AIBudgetPanel', () => {
  beforeEach(() => {
    vi.mocked(getAdminAIBudgets).mockReset()
    vi.mocked(updateAdminAIBudgets).mockReset()
    vi.mocked(releaseAdminAIBacklog).mockReset()
  })

  it('renders 3 AI buckets with exhausted and warning badges and collapsed system buckets section', async () => {
    vi.mocked(getAdminAIBudgets).mockResolvedValue(makeSampleResponse())

    const { container } = render(<AIBudgetPanel />)

    await screen.findByText('自动总结')
    expect(screen.getByText('AI 与系统任务额度（UTC）')).toBeTruthy()
    expect(screen.getByText('手动总结')).toBeTruthy()
    expect(screen.getByText('AI 简报')).toBeTruthy()

    const autoCard = screen.getByRole('article', { name: '自动总结（ai_auto）' })
    expect(within(autoCard).getByText('今日额度已耗尽')).toBeTruthy()
    expect(within(autoCard).getByText('环境变量默认')).toBeTruthy()
    expect(within(autoCard).getByText('500 / 500')).toBeTruthy()
    expect(within(autoCard).getByText('2 / 4')).toBeTruthy()
    expect((within(autoCard).getByRole('button', { name: '恢复默认' }) as HTMLButtonElement).disabled).toBe(true)

    const manualCard = screen.getByRole('article', { name: '手动总结（ai_manual）' })
    expect(within(manualCard).getByText('接近上限')).toBeTruthy()
    expect(within(manualCard).getByText('已自定义')).toBeTruthy()
    expect((within(manualCard).getByRole('button', { name: '恢复默认' }) as HTMLButtonElement).disabled).toBe(false)

    const details = container.querySelector('details.ai-budget-system-details') as HTMLDetailsElement
    expect(details).toBeTruthy()
    expect(details.open).toBe(false)
    expect(screen.getByText('其他系统任务额度（2 项）')).toBeTruthy()
    expect(screen.getByText('1 项已自定义')).toBeTruthy()
  })

  it('auto-opens system buckets section when any non-AI bucket is exhausted', async () => {
    const res = makeSampleResponse()
    res.buckets[4].today_attempts = 1000 // background_fetch exhausted (1000 / 1000)
    vi.mocked(getAdminAIBudgets).mockResolvedValue(res)

    const { container } = render(<AIBudgetPanel />)
    await screen.findByText('自动总结')

    const details = container.querySelector('details.ai-budget-system-details') as HTMLDetailsElement
    expect(details.open).toBe(true)
    expect(screen.getByText('1 项已耗尽')).toBeTruthy()
  })

  it('edits limits and sends PUT payload with modified/overridden buckets and null for default buckets', async () => {
    const initial = makeSampleResponse()
    const updated = makeSampleResponse({ revision: 6 })
    updated.buckets[0].effective.global_daily = 1200
    updated.buckets[0].overridden = true
    vi.mocked(getAdminAIBudgets).mockResolvedValue(initial)
    vi.mocked(updateAdminAIBudgets).mockResolvedValue(updated)

    render(<AIBudgetPanel />)
    const autoCard = await screen.findByRole('article', { name: '自动总结（ai_auto）' })
    const globalDailyInput = within(autoCard).getByLabelText(/全局每日上限/) as HTMLInputElement

    fireEvent.change(globalDailyInput, { target: { value: '1200' } })
    fireEvent.click(screen.getByRole('button', { name: '保存额度配置' }))

    await waitFor(() =>
      expect(updateAdminAIBudgets).toHaveBeenCalledWith({
        revision: 5,
        overrides: {
          ai_auto: { global_daily: 1200, daily: 100, global_concurrent: 4, concurrent: 2 },
          ai_manual: { global_daily: 200, daily: 40, global_concurrent: 6, concurrent: 2 },
          ai_briefing: null,
          subscription_fetch: { global_daily: 3000, daily: 500, global_concurrent: 16, concurrent: 4 },
          background_fetch: null,
        },
      }),
    )
    await screen.findByText(/额度配置已保存，api 与 worker 已即时生效/)
  })

  it('resets an overridden bucket to default and sends null override on save', async () => {
    const initial = makeSampleResponse()
    const updated = makeSampleResponse({ revision: 6 })
    updated.buckets[1].overridden = false
    updated.buckets[1].effective = { ...updated.buckets[1].default }
    vi.mocked(getAdminAIBudgets).mockResolvedValue(initial)
    vi.mocked(updateAdminAIBudgets).mockResolvedValue(updated)

    render(<AIBudgetPanel />)
    const manualCard = await screen.findByRole('article', { name: '手动总结（ai_manual）' })

    fireEvent.click(within(manualCard).getByRole('button', { name: '恢复默认' }))
    expect((within(manualCard).getByLabelText(/全局每日上限/) as HTMLInputElement).value).toBe('150')
    expect((within(manualCard).getByLabelText(/单用户每日上限/) as HTMLInputElement).value).toBe('30')

    fireEvent.click(screen.getByRole('button', { name: '保存额度配置' }))

    await waitFor(() =>
      expect(updateAdminAIBudgets).toHaveBeenCalledWith({
        revision: 5,
        overrides: {
          ai_auto: null,
          ai_manual: null,
          ai_briefing: null,
          subscription_fetch: { global_daily: 3000, daily: 500, global_concurrent: 16, concurrent: 4 },
          background_fetch: null,
        },
      }),
    )
  })

  it('validates daily <= global_daily, concurrent <= global_concurrent, and range 1..1000000', async () => {
    vi.mocked(getAdminAIBudgets).mockResolvedValue(makeSampleResponse())

    render(<AIBudgetPanel />)
    const autoCard = await screen.findByRole('article', { name: '自动总结（ai_auto）' })
    const saveBtn = screen.getByRole('button', { name: '保存额度配置' }) as HTMLButtonElement

    // daily > global_daily
    fireEvent.change(within(autoCard).getByLabelText(/单用户每日上限/), { target: { value: '600' } })
    expect(screen.getByText(/单用户每日上限（600）不能大于全局每日上限（500）/)).toBeTruthy()
    expect(saveBtn.disabled).toBe(true)

    // fix daily, break concurrent > global_concurrent
    fireEvent.change(within(autoCard).getByLabelText(/单用户每日上限/), { target: { value: '100' } })
    fireEvent.change(within(autoCard).getByLabelText(/单用户并发上限/), { target: { value: '8' } })
    expect(screen.getByText(/单用户并发上限（8）不能大于全局并发上限（4）/)).toBeTruthy()
    expect(saveBtn.disabled).toBe(true)

    // fix concurrent, break upper bound
    fireEvent.change(within(autoCard).getByLabelText(/单用户并发上限/), { target: { value: '2' } })
    fireEvent.change(within(autoCard).getByLabelText(/全局每日上限/), { target: { value: '1000001' } })
    expect(screen.getByText(/须为 1–1,000,000 之间的整数/)).toBeTruthy()
    expect(saveBtn.disabled).toBe(true)

    // restore valid value
    fireEvent.change(within(autoCard).getByLabelText(/全局每日上限/), { target: { value: '500' } })
    expect(saveBtn.disabled).toBe(false)
  })

  it('handles 409 conflict with reload prompt and reloads latest budgets', async () => {
    vi.mocked(getAdminAIBudgets)
      .mockResolvedValueOnce(makeSampleResponse({ revision: 5 }))
      .mockResolvedValueOnce(makeSampleResponse({ revision: 7 }))

    const conflictErr = new AxiosError('conflict')
    conflictErr.response = { status: 409 } as typeof conflictErr.response
    vi.mocked(updateAdminAIBudgets).mockRejectedValueOnce(conflictErr)

    render(<AIBudgetPanel />)
    const autoCard = await screen.findByRole('article', { name: '自动总结（ai_auto）' })
    fireEvent.change(within(autoCard).getByLabelText(/全局每日上限/), { target: { value: '800' } })
    fireEvent.click(screen.getByRole('button', { name: '保存额度配置' }))

    await screen.findByText(/额度配置已被其他管理员修改/)
    expect((screen.getByRole('button', { name: '保存额度配置' }) as HTMLButtonElement).disabled).toBe(true)

    fireEvent.click(screen.getByRole('button', { name: '重新加载配置' }))
    await waitFor(() => expect(getAdminAIBudgets).toHaveBeenCalledTimes(2))
    await waitFor(() =>
      expect((within(autoCard).getByLabelText(/全局每日上限/) as HTMLInputElement).value).toBe('500'),
    )
  })

  it('renders backlog summary bar and opens confirmation panel on manual click', async () => {
    vi.mocked(getAdminAIBudgets).mockResolvedValue(
      makeSampleResponse({
        ai_backlog: {
          summary_quota_deferred: 120,
          summary_ready_pending: 8,
          classification_quota_deferred: 15,
          ai_auto_remaining_today: 80,
        },
      }),
    )

    render(<AIBudgetPanel />)
    await screen.findByText('自动总结')

    const backlogBar = screen.getByLabelText('近 7 天 AI 积压状态')
    expect(backlogBar.textContent).toContain('因额度暂停：总结 120 篇')
    expect(backlogBar.textContent).toContain('分类 15 篇')
    expect(backlogBar.textContent).toContain('待自动处理：8 篇')
    expect(backlogBar.textContent).toContain('今日 ai_auto 剩余额度：80 次')

    const triggerBtn = within(backlogBar).getByRole('button', { name: '释放积压重试' }) as HTMLButtonElement
    expect(triggerBtn.disabled).toBe(false)
    fireEvent.click(triggerBtn)

    const dialog = screen.getByRole('dialog', { name: '确认释放 AI 积压任务' })
    expect(dialog).toBeTruthy()
    expect((within(dialog).getByLabelText('本次最多释放篇数') as HTMLInputElement).value).toBe('50')
    expect(releaseAdminAIBacklog).not.toHaveBeenCalled()
  })

  it('disables manual release button when there are no quota-deferred backlog items', async () => {
    vi.mocked(getAdminAIBudgets).mockResolvedValue(
      makeSampleResponse({
        ai_backlog: {
          summary_quota_deferred: 0,
          summary_ready_pending: 3,
          classification_quota_deferred: 0,
          ai_auto_remaining_today: 200,
        },
      }),
    )

    render(<AIBudgetPanel />)
    await screen.findByText('自动总结')

    const triggerBtn = screen.getByRole('button', { name: '释放积压重试' }) as HTMLButtonElement
    expect(triggerBtn.disabled).toBe(true)
  })

  it('auto-opens confirmation prompt after raising ai_auto global_daily without auto-calling release API', async () => {
    const initial = makeSampleResponse({
      ai_backlog: {
        summary_quota_deferred: 180,
        summary_ready_pending: 4,
        classification_quota_deferred: 0,
        ai_auto_remaining_today: 0,
      },
    })
    const updated = makeSampleResponse({
      revision: 6,
      ai_backlog: {
        summary_quota_deferred: 180,
        summary_ready_pending: 4,
        classification_quota_deferred: 0,
        ai_auto_remaining_today: 120,
      },
    })
    updated.buckets[0].effective.global_daily = 620
    updated.buckets[0].overridden = true

    vi.mocked(getAdminAIBudgets).mockResolvedValue(initial)
    vi.mocked(updateAdminAIBudgets).mockResolvedValue(updated)

    render(<AIBudgetPanel />)
    const autoCard = await screen.findByRole('article', { name: '自动总结（ai_auto）' })
    fireEvent.change(within(autoCard).getByLabelText(/全局每日上限/), { target: { value: '620' } })
    fireEvent.click(screen.getByRole('button', { name: '保存额度配置' }))

    const dialog = await screen.findByRole('dialog', { name: '确认释放 AI 积压任务' })
    expect(dialog.textContent).toContain('不会自动一次性全部重新生成')
    expect(releaseAdminAIBacklog).not.toHaveBeenCalled()

    // Dismissing via 暂不释放 closes without calling API
    fireEvent.click(within(dialog).getByRole('button', { name: '暂不释放' }))
    expect(screen.queryByRole('dialog', { name: '确认释放 AI 积压任务' })).toBeNull()
    expect(releaseAdminAIBacklog).not.toHaveBeenCalled()
  })

  it('confirms capped backlog release, warns when limit exceeds remaining quota, and updates counts', async () => {
    vi.mocked(getAdminAIBudgets).mockResolvedValue(
      makeSampleResponse({
        ai_backlog: {
          summary_quota_deferred: 250,
          summary_ready_pending: 2,
          classification_quota_deferred: 0,
          ai_auto_remaining_today: 120,
        },
      }),
    )
    vi.mocked(releaseAdminAIBacklog).mockResolvedValue({
      released_summary: 200,
      released_classification: 0,
      ai_backlog: {
        summary_quota_deferred: 50,
        summary_ready_pending: 202,
        classification_quota_deferred: 0,
        ai_auto_remaining_today: 120,
      },
    })

    render(<AIBudgetPanel />)
    await screen.findByText('自动总结')

    fireEvent.click(screen.getByRole('button', { name: '释放积压重试' }))
    const dialog = screen.getByRole('dialog', { name: '确认释放 AI 积压任务' })

    // Pick 200 (> remaining 120) -> should show quota warning
    fireEvent.click(within(dialog).getByRole('button', { name: '200 篇' }))
    expect(within(dialog).getByText(/释放数量超过今日剩余 ai_auto 额度（120 次）/)).toBeTruthy()

    fireEvent.click(within(dialog).getByRole('button', { name: '确认释放 200 篇' }))

    await waitFor(() =>
      expect(releaseAdminAIBacklog).toHaveBeenCalledWith({
        task: 'summary',
        limit: 200,
      }),
    )

    await screen.findByText(/已释放 200 篇总结积压，worker 将按每分钟 5 篇节奏逐步生成/)
    expect(screen.queryByRole('dialog', { name: '确认释放 AI 积压任务' })).toBeNull()

    const backlogBar = screen.getByLabelText('近 7 天 AI 积压状态')
    expect(backlogBar.textContent).toContain('因额度暂停：总结 50 篇')
    expect(backlogBar.textContent).toContain('待自动处理：202 篇')
  })
})
