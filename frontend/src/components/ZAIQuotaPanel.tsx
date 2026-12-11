import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useInRouterContext } from 'react-router-dom'
import { isAxiosError } from 'axios'
import { getZAIQuota, type ZAIKeyQuota, type ZAIMCPQuotaWindow, type ZAIQuotaResponse, type ZAIQuotaWindow } from '../api/adminAI'
import {
  clampPercentage,
  formatLocalTime,
  formatQuotaNumber,
  formatResetCountdown,
  getQuotaSeverity,
  summarizeZAIQuota,
} from './zaiQuotaUtils'
import './ZAIQuotaPanel.css'

export interface ZAIQuotaPanelProps {
  mode?: 'full' | 'compact'
  refreshTrigger?: number
}

function quotaErrorMessage(error: unknown): string {
  const status = isAxiosError(error) ? error.response?.status : undefined
  const detail = isAxiosError(error) ? error.response?.data?.error : undefined
  if (typeof detail === 'string' && detail.trim()) return detail
  if (status === 403) return '仅管理员可查看 Z.AI 套餐额度。'
  return '获取 Z.AI 套餐额度失败，请稍后重试。'
}

function QuotaProgressBar({ label, percentage }: { label: string; percentage: number }) {
  const pct = clampPercentage(percentage)
  const severity = getQuotaSeverity(pct)
  return (
    <div
      className="zai-progress-track"
      role="progressbar"
      aria-label={label}
      aria-valuenow={pct}
      aria-valuemin={0}
      aria-valuemax={100}
    >
      <span className={`zai-progress-fill is-${severity}`} style={{ width: `${pct}%` }} />
    </div>
  )
}

function QuotaWindowBlock({
  title,
  windowData,
  primary = false,
  emptyText,
  nowMs,
}: {
  title: string
  windowData?: ZAIQuotaWindow | ZAIMCPQuotaWindow | null
  primary?: boolean
  emptyText: string
  nowMs: number
}) {
  if (!windowData) {
    return (
      <div className={`zai-window-block${primary ? ' is-primary' : ''}`}>
        <div className="zai-window-header">
          <span className="zai-window-title">{title}</span>
          <span className="text-muted text-sm">{emptyText}</span>
        </div>
      </div>
    )
  }

  const pct = clampPercentage(windowData.percentage)
  const remainingPct = Math.max(0, 100 - pct)
  const severity = getQuotaSeverity(pct)
  const countdown = formatResetCountdown(windowData.next_reset_at, nowMs)
  const exactReset = formatLocalTime(windowData.next_reset_at)
  const hasUsagePair = windowData.usage != null && windowData.current_value != null
  const details = 'details' in windowData && Array.isArray(windowData.details) ? windowData.details : []

  return (
    <div className={`zai-window-block${primary ? ' is-primary' : ''}`}>
      <div className="zai-window-header">
        <span className="zai-window-title">{title}</span>
        <span className={`zai-window-pct is-${severity}`}>
          <strong>已用 {pct}%</strong>
          <span className="zai-window-remaining"> / 剩余 {remainingPct}%</span>
        </span>
      </div>
      <QuotaProgressBar label={title} percentage={pct} />
      <div className="zai-window-meta">
        {countdown && (
          <span className="zai-reset-info" title={exactReset ? `重置时间：${exactReset}` : undefined}>
            <span>{countdown}</span>
            {exactReset && <span className="zai-reset-exact">（{exactReset}）</span>}
          </span>
        )}
        {hasUsagePair && (
          <span className="zai-usage-numbers">
            用量 {formatQuotaNumber(windowData.current_value!)} / {formatQuotaNumber(windowData.usage!)}
          </span>
        )}
      </div>
      {details.length > 0 && (
        <div className="zai-mcp-details" aria-label="MCP 工具用量明细">
          {details.map(item => (
            <span className="zai-mcp-chip" key={item.model_code}>
              <code>{item.model_code}</code>: {formatQuotaNumber(item.usage)}
            </span>
          ))}
        </div>
      )}
    </div>
  )
}

function KeyQuotaCard({ item, nowMs }: { item: ZAIKeyQuota; nowMs: number }) {
  return (
    <article className="zai-key-card" aria-label={`Z.AI Key ${item.masked_key}`}>
      <div className="zai-key-header">
        <div className="zai-key-identity">
          <code className="zai-key-mask">{item.masked_key}</code>
          {item.endpoint_label && <span className="zai-endpoint-label">{item.endpoint_label}</span>}
          {item.plan_level && <span className="zai-plan-badge">{item.plan_level.toUpperCase()}</span>}
        </div>
        {item.sources.length > 0 && (
          <div className="zai-source-tags" aria-label="Key 来源">
            {item.sources.map(source => (
              <span className="zai-source-tag" key={source}>{source}</span>
            ))}
          </div>
        )}
      </div>

      {item.status === 'no_coding_plan' && (
        <p className="zai-key-status-note">按量计费 Key，无 Coding Plan 周期额度</p>
      )}
      {item.status === 'unavailable' && (
        <p className="zai-key-status-note">上游未返回额度数据</p>
      )}
      {item.status === 'error' && (
        <p className="zai-key-status-error" role="alert">{item.error || '查询该 Key 额度失败'}</p>
      )}
      {item.status === 'ok' && (
        <div className="zai-windows-layout">
          <QuotaWindowBlock
            title="周额度（Weekly）"
            windowData={item.weekly}
            primary
            emptyText="当前套餐未返回周额度窗口"
            nowMs={nowMs}
          />
          <div className="zai-windows-secondary">
            <QuotaWindowBlock
              title="5 小时窗口"
              windowData={item.five_hour}
              emptyText="未返回 5 小时窗口"
              nowMs={nowMs}
            />
            <QuotaWindowBlock
              title="月度 MCP 额度"
              windowData={item.mcp_monthly}
              emptyText="未返回月度 MCP 额度"
              nowMs={nowMs}
            />
          </div>
        </div>
      )}
    </article>
  )
}

export default function ZAIQuotaPanel({ mode = 'full', refreshTrigger }: ZAIQuotaPanelProps) {
  const inRouter = useInRouterContext()
  const [data, setData] = useState<ZAIQuotaResponse | null>(null)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [error, setError] = useState('')
  const controllerRef = useRef<AbortController | null>(null)
  const mountedRef = useRef(true)
  const prevTriggerRef = useRef<number | undefined>(refreshTrigger)

  const fetchQuota = useCallback(async (forceRefresh: boolean) => {
    controllerRef.current?.abort()
    const controller = new AbortController()
    controllerRef.current = controller

    if (forceRefresh) setRefreshing(true)
    else setLoading(true)
    setError('')

    try {
      const result = await getZAIQuota(forceRefresh, controller.signal)
      if (!mountedRef.current || controller.signal.aborted || controllerRef.current !== controller) return
      setData(result)
    } catch (err) {
      if (!mountedRef.current || controller.signal.aborted || controllerRef.current !== controller) return
      setError(quotaErrorMessage(err))
    } finally {
      if (mountedRef.current && controllerRef.current === controller) {
        setLoading(false)
        setRefreshing(false)
      }
    }
  }, [])

  useEffect(() => {
    mountedRef.current = true
    void fetchQuota(false)
    return () => {
      mountedRef.current = false
      controllerRef.current?.abort()
    }
  }, [fetchQuota])

  useEffect(() => {
    if (refreshTrigger !== undefined && prevTriggerRef.current !== undefined && refreshTrigger !== prevTriggerRef.current) {
      void fetchQuota(true)
    }
    prevTriggerRef.current = refreshTrigger
  }, [refreshTrigger, fetchQuota])

  const nowMs = Date.now()
  const fetchedLabel = formatLocalTime(data?.fetched_at)
  const busy = loading || refreshing

  if (mode === 'compact') {
    const summary = data ? summarizeZAIQuota(data.keys) : null
    const weeklyCountdown = formatResetCountdown(summary?.peakWeekly?.next_reset_at, nowMs)
    const fiveHourCountdown = formatResetCountdown(summary?.peakFiveHour?.next_reset_at, nowMs)

    return (
      <section className="card monitor-section zai-quota-compact" aria-labelledby="zai-quota-compact-heading">
        <div className="zai-quota-header">
          <div className="zai-quota-title-group">
            <h3 id="zai-quota-compact-heading">Z.AI 套餐额度概览</h3>
            {data && (
              <span className="zai-quota-meta text-muted text-sm">
                {fetchedLabel ? `更新于 ${fetchedLabel}` : ''}
                {data.cached ? ' · 缓存' : ' · 实时'}
              </span>
            )}
          </div>
          <div className="zai-quota-actions">
            <button
              type="button"
              className="secondary zai-refresh-btn"
              disabled={busy}
              onClick={() => void fetchQuota(true)}
            >
              {refreshing ? '刷新中…' : '刷新额度'}
            </button>
            {inRouter ? (
              <Link className="zai-manage-link" to="/admin/ai">前往调配模型池 →</Link>
            ) : (
              <a className="zai-manage-link" href="/admin/ai">前往调配模型池 →</a>
            )}
          </div>
        </div>

        {loading && !data && (
          <p className="text-muted text-sm" role="status">正在加载 Z.AI 套餐额度…</p>
        )}

        {error && (
          <div className="zai-quota-alert" role="alert">
            <span>{error}</span>
            <button type="button" className="secondary zai-retry-btn" disabled={busy} onClick={() => void fetchQuota(true)}>重试</button>
          </div>
        )}

        {summary && summary.totalKeys === 0 && (
          <p className="text-muted text-sm">尚未配置 Z.AI API Key，可前往 AI 模型配置页添加。</p>
        )}

        {summary && summary.totalKeys > 0 && summary.activeCodingPlanCount === 0 && (
          <p className="text-muted text-sm">
            已检测到 {summary.totalKeys} 个 Z.AI Key
            {summary.noCodingPlanCount > 0 ? `（按量计费 ${summary.noCodingPlanCount} 个` : '（'}
            {summary.unavailableCount > 0 ? `${summary.noCodingPlanCount > 0 ? '，' : ''}无额度数据 ${summary.unavailableCount} 个` : ''}
            {summary.errorCount > 0 ? `${summary.noCodingPlanCount > 0 || summary.unavailableCount > 0 ? '，' : ''}查询异常 ${summary.errorCount} 个` : ''}
            ），暂无可用的 Coding Plan 周期额度。
          </p>
        )}

        {summary && summary.activeCodingPlanCount > 0 && (
          <>
            <div className="zai-compact-grid">
              <div className="zai-compact-metric">
                <div className="zai-window-header">
                  <span className="zai-window-title">周额度峰值（Weekly）</span>
                  {summary.peakWeekly ? (
                    <span className={`zai-window-pct is-${getQuotaSeverity(summary.peakWeekly.percentage)}`}>
                      <strong>已用 {summary.peakWeekly.percentage}%</strong>
                      <span className="zai-window-remaining"> / 剩余 {summary.peakWeekly.remainingPercentage}%</span>
                    </span>
                  ) : (
                    <span className="text-muted text-sm">未返回</span>
                  )}
                </div>
                {summary.peakWeekly && (
                  <>
                    <QuotaProgressBar label="周额度峰值" percentage={summary.peakWeekly.percentage} />
                    <div className="zai-window-meta">
                      <span>{weeklyCountdown || '未提供重置时间'}</span>
                      <code className="zai-compact-key">{summary.peakWeekly.masked_key}</code>
                    </div>
                  </>
                )}
              </div>

              <div className="zai-compact-metric">
                <div className="zai-window-header">
                  <span className="zai-window-title">5 小时窗口峰值</span>
                  {summary.peakFiveHour ? (
                    <span className={`zai-window-pct is-${getQuotaSeverity(summary.peakFiveHour.percentage)}`}>
                      <strong>已用 {summary.peakFiveHour.percentage}%</strong>
                      <span className="zai-window-remaining"> / 剩余 {summary.peakFiveHour.remainingPercentage}%</span>
                    </span>
                  ) : (
                    <span className="text-muted text-sm">未返回</span>
                  )}
                </div>
                {summary.peakFiveHour && (
                  <>
                    <QuotaProgressBar label="5 小时窗口峰值" percentage={summary.peakFiveHour.percentage} />
                    <div className="zai-window-meta">
                      <span>{fiveHourCountdown || '未提供重置时间'}</span>
                      <code className="zai-compact-key">{summary.peakFiveHour.masked_key}</code>
                    </div>
                  </>
                )}
              </div>
            </div>
            <p className="text-muted text-sm zai-compact-footnote">
              活跃 Coding Plan Key：{summary.activeCodingPlanCount} / {summary.totalKeys} 个
              {summary.noCodingPlanCount > 0 ? ` · 按量计费 ${summary.noCodingPlanCount} 个` : ''}
              {summary.errorCount > 0 ? ` · 异常 ${summary.errorCount} 个` : ''}
            </p>
          </>
        )}
      </section>
    )
  }

  return (
    <section className="card zai-quota-panel" aria-labelledby="zai-quota-heading">
      <div className="zai-quota-header">
        <div className="zai-quota-title-group">
          <h3 id="zai-quota-heading">Z.AI 套餐额度</h3>
          {data && (
            <div className="zai-quota-meta text-muted text-sm">
              {fetchedLabel && <span>更新时间：{fetchedLabel}</span>}
              <span
                className={`zai-cache-badge${data.cached ? ' is-cached' : ' is-live'}`}
                title={data.cached ? `服务端缓存（TTL ${data.cache_ttl_seconds} 秒），点击「刷新额度」可实时查询` : '刚刚从 Z.AI 实时查询'}
              >
                {data.cached ? '缓存' : '实时'}
              </span>
            </div>
          )}
        </div>
        <button
          type="button"
          className="secondary zai-refresh-btn"
          disabled={busy}
          onClick={() => void fetchQuota(true)}
        >
          {refreshing ? '刷新中…' : '刷新额度'}
        </button>
      </div>

      {loading && !data && (
        <div className="zai-quota-skeleton" role="status" aria-label="正在加载 Z.AI 套餐额度…">
          <div className="zai-skeleton-line is-short" />
          <div className="zai-skeleton-bar" />
          <div className="zai-skeleton-row">
            <div className="zai-skeleton-bar" />
            <div className="zai-skeleton-bar" />
          </div>
        </div>
      )}

      {error && (
        <div className="zai-quota-alert" role="alert">
          <span>{error}</span>
          <button type="button" className="secondary zai-retry-btn" disabled={busy} onClick={() => void fetchQuota(true)}>重试</button>
        </div>
      )}

      {data && data.keys.length === 0 && (
        <p className="text-muted">当前未配置 Z.AI API Key，可在下方「公司凭据」中配置 Z.AI 后查看套餐额度。</p>
      )}

      {data && data.keys.length > 0 && (
        <div className="zai-keys-list">
          {data.keys.map(item => (
            <KeyQuotaCard key={item.id || item.masked_key} item={item} nowMs={nowMs} />
          ))}
        </div>
      )}
    </section>
  )
}
