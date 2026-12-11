import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import ZAIQuotaPanel from '../src/components/ZAIQuotaPanel'
import {
  clampPercentage,
  formatResetCountdown,
  getQuotaSeverity,
  summarizeZAIQuota,
} from '../src/components/zaiQuotaUtils'
import { getZAIQuota, type ZAIKeyQuota, type ZAIQuotaResponse } from '../src/api/adminAI'

vi.mock('../src/api/adminAI', () => ({ getZAIQuota: vi.fn() }))

describe('zaiQuotaUtils', () => {
  it('clamps percentages and classifies color severity thresholds', () => {
    expect(clampPercentage(-5)).toBe(0)
    expect(clampPercentage(42.6)).toBe(43)
    expect(clampPercentage(130)).toBe(100)
    expect(clampPercentage(Number.NaN)).toBe(0)

    expect(getQuotaSeverity(0)).toBe('ok')
    expect(getQuotaSeverity(69)).toBe('ok')
    expect(getQuotaSeverity(70)).toBe('warning')
    expect(getQuotaSeverity(89)).toBe('warning')
    expect(getQuotaSeverity(90)).toBe('danger')
    expect(getQuotaSeverity(100)).toBe('danger')
  })

  it('formats reset countdown across minutes, hours, days, and boundary states', () => {
    const now = Date.parse('2026-10-01T00:00:00Z')
    expect(formatResetCountdown(undefined, now)).toBeNull()
    expect(formatResetCountdown('not-a-date', now)).toBeNull()
    expect(formatResetCountdown('2026-09-30T23:59:00Z', now)).toBe('即将重置')
    expect(formatResetCountdown('2026-10-01T00:00:00Z', now)).toBe('即将重置')
    expect(formatResetCountdown('2026-10-01T00:45:00Z', now)).toBe('45分钟后重置')
    expect(formatResetCountdown('2026-10-01T02:00:00Z', now)).toBe('2小时后重置')
    expect(formatResetCountdown('2026-10-01T02:30:00Z', now)).toBe('2小时 30分钟后重置')
    expect(formatResetCountdown('2026-10-04T00:00:00Z', now)).toBe('3天后重置')
    expect(formatResetCountdown('2026-10-04T12:00:00Z', now)).toBe('3天 12小时后重置')
  })

  it('summarizes peak weekly and 5-hour usage across active Coding Plan keys', () => {
    const keys: ZAIKeyQuota[] = [
      {
        id: 'k1',
        masked_key: 'sk-...1111',
        origin: 'https://api.z.ai',
        endpoint_label: 'Z.AI Coding Plan',
        sources: ['platform_ai_config'],
        status: 'ok',
        plan_level: 'pro',
        weekly: { percentage: 45, next_reset_at: '2026-10-05T00:00:00Z' },
        five_hour: { percentage: 82, next_reset_at: '2026-10-01T04:00:00Z' },
      },
      {
        id: 'k2',
        masked_key: 'sk-...2222',
        origin: 'https://api.z.ai',
        endpoint_label: 'Z.AI Coding Plan',
        sources: ['CLAUDE_API_KEY'],
        status: 'ok',
        plan_level: 'max',
        weekly: { percentage: 92, next_reset_at: '2026-10-04T12:00:00Z' },
        five_hour: { percentage: 30, next_reset_at: '2026-10-01T03:00:00Z' },
      },
      {
        id: 'k3',
        masked_key: 'sk-...3333',
        origin: 'https://open.bigmodel.cn',
        endpoint_label: 'BigModel CN',
        sources: ['AI_FALLBACK_API_KEY'],
        status: 'no_coding_plan',
      },
      {
        id: 'k4',
        masked_key: 'sk-...4444',
        origin: 'https://api.z.ai',
        endpoint_label: 'Z.AI Standard',
        sources: ['ZAI_READER_API_KEY'],
        status: 'error',
        error: 'HTTP 401',
      },
    ]

    const summary = summarizeZAIQuota(keys)
    expect(summary.totalKeys).toBe(4)
    expect(summary.activeCodingPlanCount).toBe(2)
    expect(summary.noCodingPlanCount).toBe(1)
    expect(summary.errorCount).toBe(1)
    expect(summary.unavailableCount).toBe(0)
    expect(summary.peakWeekly).toEqual({
      percentage: 92,
      remainingPercentage: 8,
      next_reset_at: '2026-10-04T12:00:00Z',
      masked_key: 'sk-...2222',
    })
    expect(summary.peakFiveHour).toEqual({
      percentage: 82,
      remainingPercentage: 18,
      next_reset_at: '2026-10-01T04:00:00Z',
      masked_key: 'sk-...1111',
    })
  })
})

const sampleResponse: ZAIQuotaResponse = {
  fetched_at: '2026-10-01T00:00:00Z',
  cached: true,
  cache_ttl_seconds: 120,
  keys: [
    {
      id: 'key-pro',
      masked_key: 'zai_...abcd',
      origin: 'https://api.z.ai',
      endpoint_label: 'Z.AI Coding Plan',
      sources: ['platform_ai_config', 'CLAUDE_API_KEY'],
      status: 'ok',
      plan_level: 'pro',
      weekly: {
        percentage: 74,
        usage: 1000000,
        current_value: 740000,
        remaining: 260000,
        next_reset_at: '2099-10-05T12:00:00Z',
      },
      five_hour: {
        percentage: 95,
        next_reset_at: '2099-10-01T05:00:00Z',
      },
      mcp_monthly: {
        percentage: 12,
        usage: 1000,
        current_value: 120,
        remaining: 880,
        details: [
          { model_code: 'web-reader', usage: 50 },
          { model_code: 'search-prime', usage: 70 },
        ],
      },
    },
    {
      id: 'key-payg',
      masked_key: 'zai_...payg',
      origin: 'https://open.bigmodel.cn',
      endpoint_label: 'BigModel CN',
      sources: ['AI_FALLBACK_API_KEY'],
      status: 'no_coding_plan',
    },
    {
      id: 'key-unavail',
      masked_key: 'zai_...empty',
      origin: 'https://api.z.ai',
      endpoint_label: 'Z.AI Standard',
      sources: ['ZAI_READER_API_KEY'],
      status: 'unavailable',
    },
    {
      id: 'key-err',
      masked_key: 'zai_...fail',
      origin: 'https://api.z.ai',
      endpoint_label: 'Z.AI Coding Plan',
      sources: ['CLAUDE_API_KEY'],
      status: 'error',
      error: '上游鉴权失败 (401)',
    },
  ],
}

describe('ZAIQuotaPanel', () => {
  beforeEach(() => {
    vi.mocked(getZAIQuota).mockReset()
  })

  it('renders full panel with windows, MCP breakdown, status messages, severity classes, and manual refresh', async () => {
    vi.mocked(getZAIQuota)
      .mockResolvedValueOnce(sampleResponse)
      .mockResolvedValueOnce({ ...sampleResponse, cached: false })

    const { container } = render(<ZAIQuotaPanel mode="full" />)

    await screen.findByText('zai_...abcd')
    expect(screen.getByText('Z.AI 套餐额度')).toBeTruthy()
    expect(screen.getByText('PRO')).toBeTruthy()
    expect(screen.getByText('缓存')).toBeTruthy()
    expect(screen.getByText('已用 74%')).toBeTruthy()
    expect(screen.getByText(/剩余 26%/)).toBeTruthy()
    expect(screen.getByText(/740,000 \/ 1,000,000/)).toBeTruthy()
    expect(screen.getByText('已用 95%')).toBeTruthy()
    expect(screen.getByText('web-reader')).toBeTruthy()
    expect(screen.getByText(/50/)).toBeTruthy()
    expect(screen.getByText('按量计费 Key，无 Coding Plan 周期额度')).toBeTruthy()
    expect(screen.getByText('上游未返回额度数据')).toBeTruthy()
    expect(screen.getByText('上游鉴权失败 (401)')).toBeTruthy()

    // Severity classes: 74% -> warning, 95% -> danger, 12% -> ok
    expect(container.querySelector('.zai-progress-fill.is-warning')).toBeTruthy()
    expect(container.querySelector('.zai-progress-fill.is-danger')).toBeTruthy()
    expect(container.querySelector('.zai-progress-fill.is-ok')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '刷新额度' }))
    await waitFor(() => expect(getZAIQuota).toHaveBeenLastCalledWith(true, expect.any(AbortSignal)))
    await screen.findByText('实时')
  })

  it('renders empty state and fetch error with retry in full mode', async () => {
    vi.mocked(getZAIQuota)
      .mockRejectedValueOnce(new Error('network'))
      .mockResolvedValueOnce({ fetched_at: '2026-10-01T00:00:00Z', cached: false, cache_ttl_seconds: 120, keys: [] })

    render(<ZAIQuotaPanel mode="full" />)
    await screen.findByText('获取 Z.AI 套餐额度失败，请稍后重试。')

    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    await screen.findByText(/当前未配置 Z\.AI API Key/)
  })

  it('renders compact summary card with peak usage, key count, refresh, and link to /admin/ai', async () => {
    vi.mocked(getZAIQuota).mockResolvedValue(sampleResponse)

    render(
      <MemoryRouter>
        <ZAIQuotaPanel mode="compact" />
      </MemoryRouter>,
    )

    await screen.findByText('Z.AI 套餐额度概览')
    expect(screen.getByText('已用 74%')).toBeTruthy()
    expect(screen.getByText('已用 95%')).toBeTruthy()
    expect(screen.getByText(/活跃 Coding Plan Key：1 \/ 4 个/)).toBeTruthy()

    const link = screen.getByRole('link', { name: '前往调配模型池 →' })
    expect(link.getAttribute('href')).toBe('/admin/ai')

    fireEvent.click(screen.getByRole('button', { name: '刷新额度' }))
    await waitFor(() => expect(getZAIQuota).toHaveBeenLastCalledWith(true, expect.any(AbortSignal)))
  })

  it('handles compact mode gracefully when only non-coding-plan keys exist', async () => {
    vi.mocked(getZAIQuota).mockResolvedValue({
      fetched_at: '2026-10-01T00:00:00Z',
      cached: true,
      cache_ttl_seconds: 120,
      keys: [sampleResponse.keys[1]],
    })

    render(
      <MemoryRouter>
        <ZAIQuotaPanel mode="compact" />
      </MemoryRouter>,
    )

    await screen.findByText(/已检测到 1 个 Z\.AI Key/)
    expect(screen.getByText(/暂无可用的 Coding Plan 周期额度/)).toBeTruthy()
  })
})
