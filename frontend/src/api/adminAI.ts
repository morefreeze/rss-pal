import { api } from './client'

export interface AISelection { provider: string; model: string }
export interface AICredential { endpoint: string; api_key: string }
export interface AIProvider {
  id: string
  name: string
  endpoints: { id: string; name: string }[]
  endpoint: string
  has_key: boolean
}
export interface AdminAIConfig {
  revision: number
  threshold: number
  small: AISelection
  large: AISelection
  providers: AIProvider[]
}
export interface AIModel { id: string; name: string }

export interface ZAIQuotaWindow {
  percentage: number
  usage?: number
  current_value?: number
  remaining?: number
  next_reset_at?: string
}

export interface ZAIMCPDetail {
  model_code: string
  usage: number
}

export interface ZAIMCPQuotaWindow extends ZAIQuotaWindow {
  details?: ZAIMCPDetail[]
}

export interface ZAIKeyQuota {
  id: string
  masked_key: string
  origin: string
  endpoint_label: string
  sources: string[]
  status: 'ok' | 'no_coding_plan' | 'unavailable' | 'error'
  error?: string
  plan_level?: string
  weekly?: ZAIQuotaWindow | null
  five_hour?: ZAIQuotaWindow | null
  mcp_monthly?: ZAIMCPQuotaWindow | null
}

export interface ZAIQuotaResponse {
  fetched_at: string
  cached: boolean
  cache_ttl_seconds: number
  keys: ZAIKeyQuota[]
}

export interface AdminAIBudgetLimits {
  global_daily: number
  daily: number
  global_concurrent: number
  concurrent: number
}

export interface AdminAIBudgetBucket {
  bucket: 'ai_auto' | 'ai_manual' | 'ai_briefing' | string
  group: 'ai' | 'system' | string
  label: string
  description: string
  today_attempts: number
  active_leases: number
  overridden: boolean
  effective: AdminAIBudgetLimits
  default: AdminAIBudgetLimits
}

export interface AdminAIBacklogCounts {
  summary_quota_deferred: number
  summary_ready_pending: number
  classification_quota_deferred: number
  ai_auto_remaining_today: number
}

export interface AdminAIBudgetsResponse {
  revision: number
  utc_day: string
  next_reset_at: string
  updated_at?: string
  buckets: AdminAIBudgetBucket[]
  ai_backlog?: AdminAIBacklogCounts
}

export interface UpdateAdminAIBudgetsRequest {
  revision: number
  overrides: Record<string, AdminAIBudgetLimits | null>
}

export type ReleaseAIBacklogTask = 'summary' | 'classification' | 'both'

export interface ReleaseAIBacklogRequest {
  task: ReleaseAIBacklogTask
  limit: number
}

export interface ReleaseAIBacklogResponse {
  released_summary: number
  released_classification: number
  ai_backlog: AdminAIBacklogCounts
}

export const getAdminAI = (signal?: AbortSignal) =>
  api.get<AdminAIConfig>('/admin/ai', { signal }).then(res => res.data)
export const saveAdminAI = (input: Pick<AdminAIConfig, 'revision' | 'threshold' | 'small' | 'large'> & { credentials: Record<string, AICredential> }) =>
  api.put<AdminAIConfig>('/admin/ai', input).then(res => res.data)
export const getAdminAIModels = (input: { provider: string; endpoint: string; api_key?: string }, signal?: AbortSignal) =>
  api.post<{ models: AIModel[]; source: string }>('/admin/ai/models', input, { signal, timeout: 30000 }).then(res => res.data)
export const getZAIQuota = (refresh?: boolean, signal?: AbortSignal) =>
  api.get<ZAIQuotaResponse>('/admin/ai/zai-quota', {
    params: refresh ? { refresh: 1 } : undefined,
    signal,
    timeout: 30000,
  }).then(res => res.data)
export const getAdminAIBudgets = (signal?: AbortSignal) =>
  api.get<AdminAIBudgetsResponse>('/admin/ai/budgets', { signal }).then(res => res.data)
export const updateAdminAIBudgets = (payload: UpdateAdminAIBudgetsRequest) =>
  api.put<AdminAIBudgetsResponse>('/admin/ai/budgets', payload).then(res => res.data)
export const releaseAdminAIBacklog = (payload: ReleaseAIBacklogRequest) =>
  api.post<ReleaseAIBacklogResponse>('/admin/ai/budgets/release-backlog', payload).then(res => res.data)
