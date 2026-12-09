import { api } from './client'

export interface MonitoringEvent {
  id: number; at: string; kind: string; reason: string; task_type: string
  user_id: number; count: number; retry_at?: string
}
export interface MonitoringResponse {
  stability?: {
    process: string; at: string; ai_status: string
    ai: { task: string; completed: number; failed: number; terminal_failed: number; failure_ratio: number }[] | null
    pools: Record<string, { open: number; in_use: number; idle: number; max_open: number; wait_count: number; wait_duration_seconds: number }>
    disk_path: string; disk_free_ratio: number | null
    heap_alloc_bytes: number; runtime_sys_bytes: number; cgroup_bytes: number | null; cgroup_limit_bytes: number | null
  }
 explore_health?: { status: string; last_progress_at?: string; no_progress_seconds: number; stall_threshold_seconds?: number }
 quota_exhaustions?: { task_type: string; user_id: number; reason: string; retry_at: string; used: number; limit: number }[]
 explore_estimate?: { status: string; waiting: number; running?: number; remaining?: number; batches: number; sample_count: number; seconds?: number; completion_at?: string }
 explore_source_states?: Record<string, number>
  generated_at: string; collection_available_since: string; window_start: string; window_end: string
  hours: number; status: 'available' | 'partial' | 'no_data'; retention_days: number
  new_users?: number
  funnel?: {
    collection_since: string; partial: boolean
    steps: { step: string; events: number; visitors: number }[]
    by_entry: { entry: string; steps: { step: string; events: number; visitors: number }[] }[]
  }
  traffic?: {
    collection_since: string; partial: boolean; page_views: number; visitors: number
    time_series: { at: string; page_views: number; visitors: number }[]
    by_source: { source: string; page_views: number }[]
  }
  task_admission?: {
    first_recorded_at: string
    by_task: { task_type: string; personal: number; public: number; system: number; denied: number }[]
  }
  registration: { attempts: number; success: number; failed: number }
  captcha: { success: number; rejected: number; unavailable: number }
  limit_total: number
  time_series: { at: string; registration_success: number; registration_failed: number; captcha_rejected: number; captcha_unavailable: number; limit_denied: number }[]
  groups: { kind: string; reason: string; task_type: string; user_id: number; count: number }[]
  queues: { name: string; status: string; waiting: number; running: number | null; failed: number | null; expired: number | null; oldest_wait_seconds: number; ready_wait_seconds?: number; deferred?: number; snapshot_at: string; note: string }[]
  token_cost?: {
    currency: 'USD'; collection_since: string; estimated_today: number | null; today_missing: number
    rates: { provider: string; model: string; input: number; cached: number; output: number }[]
    by_model: { provider: string; model: string; calls: number; missing_usage: number; unpriced_calls: number; input_tokens: number; cached_tokens: number; output_tokens: number; cost_usd: number | null }[]
  }
  cost: {
    utc_day: string; ledger_retention_note: string; estimate_status: 'configured' | 'partial' | 'not_configured'
    estimated_today: number | null; daily_alert_budget: number | null; currency: string
    by_task: { task_type: string; attempts: number; today_attempts: number; global_daily_limit: number; usage_ratio: number; unit_price: number | null; estimated_cost: number | null }[]
    by_user: { user_id: number; task_type: string; attempts: number }[]
  }
  alerts: { code: string; severity: 'warning' | 'critical'; message: string; value: number; threshold: number }[]
  recent_events: MonitoringEvent[]; next_before_id: number | null
  captcha_expires_at: string | null; collection_dropped: number
}
export const getAdminMonitoring = (hours: number, beforeID?: number, signal?: AbortSignal) =>
  api.get<MonitoringResponse>('/admin/monitoring', { params: { hours, before_id: beforeID, limit: 50 }, signal }).then(r => r.data)

export interface ResetAIRetriesResponse {
  task: 'classification' | 'summary'
  reset_count: number
}

export const resetAdminMonitoringAIRetries = (task: 'classification' | 'summary', articleID?: number) =>
  api.post<ResetAIRetriesResponse>('/admin/monitoring/ai-retries/reset', articleID ? { task, article_id: articleID } : { task }).then(r => r.data)
