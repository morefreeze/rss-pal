import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { isAxiosError } from 'axios'
import {
  getAdminAIBudgets,
  updateAdminAIBudgets,
  type AdminAIBudgetBucket,
  type AdminAIBudgetLimits,
  type AdminAIBudgetsResponse,
} from '../api/adminAI'
import { clampPercentage, formatLocalTime, formatResetCountdown } from './zaiQuotaUtils'
import './AIBudgetPanel.css'

const MIN_LIMIT = 1
const MAX_LIMIT = 1_000_000

type LimitField = keyof AdminAIBudgetLimits
type BudgetDraft = Record<LimitField, string>

const FIELD_META: { key: LimitField; label: string }[] = [
  { key: 'global_daily', label: '全局每日上限' },
  { key: 'daily', label: '单用户每日上限' },
  { key: 'global_concurrent', label: '全局并发上限' },
  { key: 'concurrent', label: '单用户并发上限' },
]

function limitsToDraft(limits: AdminAIBudgetLimits): BudgetDraft {
  return {
    global_daily: String(limits.global_daily),
    daily: String(limits.daily),
    global_concurrent: String(limits.global_concurrent),
    concurrent: String(limits.concurrent),
  }
}

function parsePositiveInt(raw: string): number | null {
  const trimmed = raw.trim()
  if (!/^\d+$/.test(trimmed)) return null
  const value = Number(trimmed)
  if (!Number.isSafeInteger(value) || value < MIN_LIMIT || value > MAX_LIMIT) return null
  return value
}

function parseDraft(draft: BudgetDraft): AdminAIBudgetLimits | null {
  const global_daily = parsePositiveInt(draft.global_daily)
  const daily = parsePositiveInt(draft.daily)
  const global_concurrent = parsePositiveInt(draft.global_concurrent)
  const concurrent = parsePositiveInt(draft.concurrent)
  if (global_daily === null || daily === null || global_concurrent === null || concurrent === null) {
    return null
  }
  return { global_daily, daily, global_concurrent, concurrent }
}

function limitsEqual(a: AdminAIBudgetLimits, b: AdminAIBudgetLimits): boolean {
  return (
    a.global_daily === b.global_daily &&
    a.daily === b.daily &&
    a.global_concurrent === b.global_concurrent &&
    a.concurrent === b.concurrent
  )
}

function isBucketExhausted(bucket: AdminAIBudgetBucket): boolean {
  return bucket.effective.global_daily <= 0 || bucket.today_attempts >= bucket.effective.global_daily
}

function getBucketSeverity(bucket: AdminAIBudgetBucket): 'ok' | 'warning' | 'danger' {
  if (isBucketExhausted(bucket)) return 'danger'
  if (bucket.today_attempts / bucket.effective.global_daily >= 0.8) return 'warning'
  return 'ok'
}

function budgetErrorMessage(error: unknown, isSave = false): string {
  const status = isAxiosError(error) ? error.response?.status : undefined
  const detail = isAxiosError(error) ? error.response?.data?.error : undefined
  if (typeof detail === 'string' && detail.trim()) return detail
  if (status === 403) return '仅管理员可操作任务额度配置。'
  if (status === 400) return '额度配置未通过校验，请检查各项数值范围及上限关系。'
  return isSave ? '保存额度配置失败，请稍后重试。' : '获取任务额度配置失败，请稍后重试。'
}

function validateBucketDraft(bucket: AdminAIBudgetBucket, draft: BudgetDraft | undefined): string[] {
  if (!draft) return []
  const errors: string[] = []
  const parsed: Partial<AdminAIBudgetLimits> = {}

  for (const field of FIELD_META) {
    const value = parsePositiveInt(draft[field.key])
    if (value === null) {
      errors.push(`${bucket.label} 的「${field.label}」须为 ${MIN_LIMIT}–1,000,000 之间的整数。`)
    } else {
      parsed[field.key] = value
    }
  }

  if (parsed.daily !== undefined && parsed.global_daily !== undefined && parsed.daily > parsed.global_daily) {
    errors.push(`${bucket.label} 的单用户每日上限（${parsed.daily}）不能大于全局每日上限（${parsed.global_daily}）。`)
  }
  if (
    parsed.concurrent !== undefined &&
    parsed.global_concurrent !== undefined &&
    parsed.concurrent > parsed.global_concurrent
  ) {
    errors.push(
      `${bucket.label} 的单用户并发上限（${parsed.concurrent}）不能大于全局并发上限（${parsed.global_concurrent}）。`,
    )
  }

  return errors
}

interface BucketCardProps {
  bucket: AdminAIBudgetBucket
  draft: BudgetDraft
  resetMarked: boolean
  disabled: boolean
  onChange: (bucketName: string, field: LimitField, value: string) => void
  onReset: (bucket: AdminAIBudgetBucket) => void
}

function BucketCard({ bucket, draft, resetMarked, disabled, onChange, onReset }: BucketCardProps) {
  const exhausted = isBucketExhausted(bucket)
  const severity = getBucketSeverity(bucket)
  const pct =
    bucket.effective.global_daily > 0
      ? clampPercentage((bucket.today_attempts / bucket.effective.global_daily) * 100)
      : 100
  const parsed = parseDraft(draft)
  const matchesDefault = parsed !== null && limitsEqual(parsed, bucket.default)
  const resetDisabled = disabled || (matchesDefault && (!bucket.overridden || resetMarked))

  return (
    <article className={`ai-budget-card${exhausted ? ' is-exhausted' : ''}`} aria-label={`${bucket.label}（${bucket.bucket}）`}>
      <div className="ai-budget-card-header">
        <div className="ai-budget-card-title">
          <h4>{bucket.label}</h4>
          <code className="ai-budget-code">{bucket.bucket}</code>
        </div>
        <div className="ai-budget-badges">
          <span className={`ai-budget-badge ${bucket.overridden ? 'is-custom' : 'is-default'}`}>
            {bucket.overridden ? '已自定义' : '环境变量默认'}
          </span>
          {exhausted && <span className="ai-budget-alert-badge is-danger">今日额度已耗尽</span>}
          {!exhausted && severity === 'warning' && <span className="ai-budget-alert-badge is-warning">接近上限</span>}
        </div>
      </div>

      {bucket.description && <p className="ai-budget-desc text-muted text-sm">{bucket.description}</p>}

      <div className="ai-budget-usage">
        <div className="ai-budget-usage-row">
          <span className="ai-budget-usage-text">
            今日 UTC 已用 <strong>{bucket.today_attempts} / {bucket.effective.global_daily}</strong>
            <span className={`ai-budget-usage-pct is-${severity}`}>（{pct}%）</span>
          </span>
          <span className="ai-budget-leases">
            当前并发 <strong>{bucket.active_leases} / {bucket.effective.global_concurrent}</strong>
          </span>
        </div>
        <div
          className="ai-budget-progress-track"
          role="progressbar"
          aria-label={`${bucket.label} 今日 UTC 用量`}
          aria-valuenow={pct}
          aria-valuemin={0}
          aria-valuemax={100}
        >
          <span className={`ai-budget-progress-fill is-${severity}`} style={{ width: `${pct}%` }} />
        </div>
      </div>

      <div className="ai-budget-inputs">
        {FIELD_META.map(field => {
          const inputId = `ai-budget-${bucket.bucket}-${field.key}`
          return (
            <div className="ai-budget-field" key={field.key}>
              <label htmlFor={inputId}>
                <span>{field.label}</span>
                <span className="ai-budget-default-hint">默认 {bucket.default[field.key]}</span>
              </label>
              <input
                id={inputId}
                type="number"
                min={MIN_LIMIT}
                max={MAX_LIMIT}
                step={1}
                disabled={disabled}
                value={draft[field.key]}
                onChange={event => onChange(bucket.bucket, field.key, event.target.value)}
              />
            </div>
          )
        })}
      </div>

      <div className="ai-budget-card-footer">
        <span className="ai-budget-reset-note text-muted text-sm">
          {resetMarked && bucket.overridden ? '保存后将恢复为环境变量默认' : ''}
        </span>
        <button
          type="button"
          className="secondary ai-budget-reset-btn"
          disabled={resetDisabled}
          onClick={() => onReset(bucket)}
        >
          恢复默认
        </button>
      </div>
    </article>
  )
}

export default function AIBudgetPanel() {
  const [data, setData] = useState<AdminAIBudgetsResponse | null>(null)
  const [drafts, setDrafts] = useState<Record<string, BudgetDraft>>({})
  const [resetFlags, setResetFlags] = useState<Record<string, boolean>>({})
  const [systemOpen, setSystemOpen] = useState(false)
  const [loading, setLoading] = useState(true)
  const [refreshing, setRefreshing] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  const [conflict, setConflict] = useState(false)
  const [success, setSuccess] = useState(false)
  const [nowMs, setNowMs] = useState(() => Date.now())

  const controllerRef = useRef<AbortController | null>(null)
  const mountedRef = useRef(true)

  const acceptBudgets = useCallback((res: AdminAIBudgetsResponse, autoOpenExhausted = false) => {
    setData(res)
    setDrafts(Object.fromEntries(res.buckets.map(b => [b.bucket, limitsToDraft(b.effective)])))
    setResetFlags({})
    setConflict(false)
    if (autoOpenExhausted) {
      const hasExhaustedSystem = res.buckets.some(b => b.group !== 'ai' && isBucketExhausted(b))
      if (hasExhaustedSystem) setSystemOpen(true)
    }
  }, [])

  const fetchBudgets = useCallback(
    async (isRefresh: boolean) => {
      controllerRef.current?.abort()
      const controller = new AbortController()
      controllerRef.current = controller

      if (isRefresh) setRefreshing(true)
      else setLoading(true)
      setError('')
      setSuccess(false)

      try {
        const result = await getAdminAIBudgets(controller.signal)
        if (!mountedRef.current || controller.signal.aborted || controllerRef.current !== controller) return
        acceptBudgets(result, !isRefresh)
      } catch (err) {
        if (!mountedRef.current || controller.signal.aborted || controllerRef.current !== controller) return
        setError(budgetErrorMessage(err))
      } finally {
        if (mountedRef.current && controllerRef.current === controller) {
          setLoading(false)
          setRefreshing(false)
        }
      }
    },
    [acceptBudgets],
  )

  useEffect(() => {
    mountedRef.current = true
    void fetchBudgets(false)
    const timer = window.setInterval(() => setNowMs(Date.now()), 30_000)
    return () => {
      mountedRef.current = false
      controllerRef.current?.abort()
      window.clearInterval(timer)
    }
  }, [fetchBudgets])

  const handleFieldChange = useCallback((bucketName: string, field: LimitField, value: string) => {
    setDrafts(prev => ({
      ...prev,
      [bucketName]: { ...prev[bucketName], [field]: value },
    }))
    setResetFlags(prev => (prev[bucketName] ? { ...prev, [bucketName]: false } : prev))
    setSuccess(false)
  }, [])

  const handleResetBucket = useCallback((bucket: AdminAIBudgetBucket) => {
    setDrafts(prev => ({
      ...prev,
      [bucket.bucket]: limitsToDraft(bucket.default),
    }))
    setResetFlags(prev => ({
      ...prev,
      [bucket.bucket]: true,
    }))
    setSuccess(false)
  }, [])

  const { aiBuckets, systemBuckets } = useMemo(() => {
    const all = data?.buckets ?? []
    return {
      aiBuckets: all.filter(b => b.group === 'ai'),
      systemBuckets: all.filter(b => b.group !== 'ai'),
    }
  }, [data])

  const systemExhaustedCount = useMemo(
    () => systemBuckets.filter(isBucketExhausted).length,
    [systemBuckets],
  )
  const systemOverriddenCount = useMemo(
    () => systemBuckets.filter(b => b.overridden).length,
    [systemBuckets],
  )

  const validationErrors = useMemo(() => {
    if (!data) return []
    return data.buckets.flatMap(bucket => validateBucketDraft(bucket, drafts[bucket.bucket]))
  }, [data, drafts])

  const dirty = useMemo(() => {
    if (!data) return false
    return data.buckets.some(bucket => {
      if (resetFlags[bucket.bucket] && bucket.overridden) return true
      const draft = drafts[bucket.bucket]
      if (!draft) return false
      return (
        draft.global_daily !== String(bucket.effective.global_daily) ||
        draft.daily !== String(bucket.effective.daily) ||
        draft.global_concurrent !== String(bucket.effective.global_concurrent) ||
        draft.concurrent !== String(bucket.effective.concurrent)
      )
    })
  }, [data, drafts, resetFlags])

  const handleSave = async () => {
    if (!data || validationErrors.length > 0) return
    setSaving(true)
    setError('')
    setSuccess(false)

    const overrides: Record<string, AdminAIBudgetLimits | null> = {}
    for (const bucket of data.buckets) {
      const parsed = parseDraft(drafts[bucket.bucket])
      if (!parsed) {
        setSaving(false)
        return
      }
      const matchesDefault = limitsEqual(parsed, bucket.default)
      if (matchesDefault && (resetFlags[bucket.bucket] || !bucket.overridden)) {
        overrides[bucket.bucket] = null
      } else {
        overrides[bucket.bucket] = parsed
      }
    }

    try {
      const updated = await updateAdminAIBudgets({
        revision: data.revision,
        overrides,
      })
      if (!mountedRef.current) return
      acceptBudgets(updated, false)
      setSuccess(true)
    } catch (err) {
      if (!mountedRef.current) return
      if (isAxiosError(err) && err.response?.status === 409) {
        setConflict(true)
        setError('额度配置已被其他管理员修改，请重新加载最新配置后再编辑。')
      } else {
        setError(budgetErrorMessage(err, true))
      }
    } finally {
      if (mountedRef.current) setSaving(false)
    }
  }

  const busy = loading || refreshing
  const countdown = formatResetCountdown(data?.next_reset_at, nowMs)
  const exactReset = formatLocalTime(data?.next_reset_at)
  const updatedLabel = formatLocalTime(data?.updated_at)

  return (
    <section className="card ai-budget-panel" aria-labelledby="ai-budget-heading">
      <div className="ai-budget-header">
        <div className="ai-budget-title-group">
          <h3 id="ai-budget-heading">AI 与系统任务额度（UTC）</h3>
          <p className="ai-budget-subtitle text-muted text-sm">
            平台内部 UTC 每日额度与并发上限（触顶时将触发飞书「今日 UTC 全局额度已耗尽」告警）。每日 UTC 00:00 / 北京时间 08:00 自动重置，修改后立即对 api 与 worker 生效，无需重启。
          </p>
          {data && (
            <div className="ai-budget-meta text-muted text-sm">
              <span>UTC 日期：{data.utc_day}</span>
              {countdown && (
                <span className="ai-budget-countdown" title={exactReset ? `重置时间：${exactReset}` : undefined}>
                  · {countdown}
                  {exactReset ? `（${exactReset}）` : ''}
                </span>
              )}
              {updatedLabel && <span>· 上次保存：{updatedLabel}</span>}
            </div>
          )}
        </div>
        <button
          type="button"
          className="secondary ai-budget-refresh-btn"
          disabled={busy || saving}
          onClick={() => void fetchBudgets(true)}
        >
          {refreshing ? '刷新中…' : '刷新'}
        </button>
      </div>

      {loading && !data && (
        <p className="text-muted text-sm" role="status">正在加载任务额度配置…</p>
      )}

      {error && (
        <div className="ai-budget-notice is-error" role="alert">
          <span>{error}</span>
          {(conflict || !data) && (
            <button
              type="button"
              className="secondary ai-budget-retry-btn"
              disabled={busy || saving}
              onClick={() => void fetchBudgets(true)}
            >
              重新加载配置
            </button>
          )}
        </div>
      )}

      {data && (
        <form
          onSubmit={event => {
            event.preventDefault()
            void handleSave()
          }}
        >
          <div className="ai-budget-list">
            {aiBuckets.map(bucket => (
              <BucketCard
                key={bucket.bucket}
                bucket={bucket}
                draft={drafts[bucket.bucket] ?? limitsToDraft(bucket.effective)}
                resetMarked={!!resetFlags[bucket.bucket]}
                disabled={saving}
                onChange={handleFieldChange}
                onReset={handleResetBucket}
              />
            ))}
          </div>

          {systemBuckets.length > 0 && (
            <details
              className="ai-budget-system-details"
              open={systemOpen}
              onToggle={event => setSystemOpen(event.currentTarget.open)}
            >
              <summary className="ai-budget-system-summary">
                <span className="ai-budget-system-title">
                  其他系统任务额度（{systemBuckets.length} 项）
                </span>
                <span className="ai-budget-badges">
                  {systemExhaustedCount > 0 && (
                    <span className="ai-budget-alert-badge is-danger">{systemExhaustedCount} 项已耗尽</span>
                  )}
                  {systemOverriddenCount > 0 && (
                    <span className="ai-budget-badge is-custom">{systemOverriddenCount} 项已自定义</span>
                  )}
                </span>
              </summary>
              <div className="ai-budget-list ai-budget-system-list">
                {systemBuckets.map(bucket => (
                  <BucketCard
                    key={bucket.bucket}
                    bucket={bucket}
                    draft={drafts[bucket.bucket] ?? limitsToDraft(bucket.effective)}
                    resetMarked={!!resetFlags[bucket.bucket]}
                    disabled={saving}
                    onChange={handleFieldChange}
                    onReset={handleResetBucket}
                  />
                ))}
              </div>
            </details>
          )}

          {validationErrors.length > 0 && (
            <div className="ai-budget-notice is-warning" role="alert">
              <ul className="ai-budget-validation-list">
                {validationErrors.map(msg => (
                  <li key={msg}>{msg}</li>
                ))}
              </ul>
            </div>
          )}

          {success && (
            <div className="ai-budget-notice is-success" role="status">
              额度配置已保存，api 与 worker 已即时生效。
            </div>
          )}

          <div className="ai-budget-actions">
            <button
              type="submit"
              disabled={saving || busy || conflict || validationErrors.length > 0}
            >
              {saving ? '正在保存…' : '保存额度配置'}
            </button>
            <span className="text-muted text-sm" role="status">
              {success ? '额度配置已保存' : dirty ? '有未保存的修改' : '当前配置已生效'}
            </span>
          </div>
        </form>
      )}
    </section>
  )
}
