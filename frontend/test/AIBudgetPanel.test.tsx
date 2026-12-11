import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AxiosError } from 'axios'
import AIBudgetPanel from '../src/components/AIBudgetPanel'
import {
  getAdminAIBudgets,
  updateAdminAIBudgets,
  type AdminAIBudgetsResponse,
} from '../src/api/adminAI'

vi.mock('../src/api/adminAI', () => ({
  getAdminAIBudgets: vi.fn(),
  updateAdminAIBudgets: vi.fn(),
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
})
