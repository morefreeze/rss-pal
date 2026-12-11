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
