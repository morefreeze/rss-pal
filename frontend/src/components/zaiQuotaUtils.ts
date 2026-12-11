import type { ZAIKeyQuota, ZAIQuotaWindow } from '../api/adminAI'

export type QuotaSeverity = 'ok' | 'warning' | 'danger'

export function clampPercentage(value: number): number {
  if (!Number.isFinite(value)) return 0
  return Math.min(100, Math.max(0, Math.round(value)))
}

export function getQuotaSeverity(percentage: number): QuotaSeverity {
  const pct = clampPercentage(percentage)
  if (pct >= 90) return 'danger'
  if (pct >= 70) return 'warning'
  return 'ok'
}

export function formatResetCountdown(nextResetAt?: string | null, nowMs = Date.now()): string | null {
  if (!nextResetAt) return null
  const targetMs = Date.parse(nextResetAt)
  if (!Number.isFinite(targetMs)) return null
  const diffMs = targetMs - nowMs
  if (diffMs <= 0) return '即将重置'

  const totalMinutes = Math.ceil(diffMs / 60_000)
  if (totalMinutes < 60) {
    return `${totalMinutes}分钟后重置`
  }

  const totalHours = Math.floor(totalMinutes / 60)
  const remMinutes = totalMinutes % 60
  if (totalHours < 24) {
    return remMinutes > 0
      ? `${totalHours}小时 ${remMinutes}分钟后重置`
      : `${totalHours}小时后重置`
  }

  const days = Math.floor(totalHours / 24)
  const remHours = totalHours % 24
  return remHours > 0
    ? `${days}天 ${remHours}小时后重置`
    : `${days}天后重置`
}

export function formatLocalTime(iso?: string | null): string | null {
  if (!iso) return null
  const ts = Date.parse(iso)
  if (!Number.isFinite(ts)) return null
  return new Date(ts).toLocaleString('zh-CN', { hour12: false })
}

export function formatQuotaNumber(value: number): string {
  return value.toLocaleString('zh-CN')
}

export interface PeakWindowSummary {
  percentage: number
  remainingPercentage: number
  next_reset_at?: string
  masked_key: string
}

export interface ZAIQuotaSummary {
  totalKeys: number
  activeCodingPlanCount: number
  noCodingPlanCount: number
  unavailableCount: number
  errorCount: number
  peakWeekly: PeakWindowSummary | null
  peakFiveHour: PeakWindowSummary | null
}

function pickPeakWindow(
  keys: ZAIKeyQuota[],
  selector: (key: ZAIKeyQuota) => ZAIQuotaWindow | null | undefined,
): PeakWindowSummary | null {
  let best: PeakWindowSummary | null = null
  for (const key of keys) {
    if (key.status !== 'ok') continue
    const win = selector(key)
    if (!win) continue
    const pct = clampPercentage(win.percentage)
    if (!best || pct > best.percentage) {
      best = {
        percentage: pct,
        remainingPercentage: Math.max(0, 100 - pct),
        next_reset_at: win.next_reset_at,
        masked_key: key.masked_key,
      }
    } else if (pct === best.percentage && win.next_reset_at && (!best.next_reset_at || Date.parse(win.next_reset_at) < Date.parse(best.next_reset_at))) {
      best = {
        percentage: pct,
        remainingPercentage: Math.max(0, 100 - pct),
        next_reset_at: win.next_reset_at,
        masked_key: key.masked_key,
      }
    }
  }
  return best
}

export function summarizeZAIQuota(keys: ZAIKeyQuota[]): ZAIQuotaSummary {
  let activeCodingPlanCount = 0
  let noCodingPlanCount = 0
  let unavailableCount = 0
  let errorCount = 0

  for (const key of keys) {
    if (key.status === 'ok') activeCodingPlanCount++
    else if (key.status === 'no_coding_plan') noCodingPlanCount++
    else if (key.status === 'unavailable') unavailableCount++
    else if (key.status === 'error') errorCount++
  }

  return {
    totalKeys: keys.length,
    activeCodingPlanCount,
    noCodingPlanCount,
    unavailableCount,
    errorCount,
    peakWeekly: pickPeakWindow(keys, key => key.weekly),
    peakFiveHour: pickPeakWindow(keys, key => key.five_hour),
  }
}
