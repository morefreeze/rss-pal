import { api } from './client'

export type AdminUsersDays = 7 | 30 | 90
export type AdminUsersSegment = 'all' | 'active_7d' | 'inactive_30d' | 'subscribed' | 'no_feeds'
export type AdminUsersSort = 'created_desc' | 'last_active_desc' | 'feeds_desc'
export interface AdminUsersOverviewParams { days: AdminUsersDays; exclude_admins: boolean }
export interface AdminUsersSummary {
  total_users: number
  regular_users: number
  admin_users: number
  scoped_users: number
  new_today: number
  new_yesterday: number
  new_7d: number
  new_prev_7d: number
  new_30d: number
  dau: number
  wau: number
  mau: number
}
export interface AdminUsersDailyPoint { day: string; new_users: number; cumulative_users: number; active_users: number }
export interface AdminUsersRetention {
  cohort_window_days: number
  d1_eligible: number
  d1_retained: number
  w1_eligible: number
  w1_retained: number
  d7_eligible: number
  d7_retained: number
}
export interface AdminUsersMilestone { key: string; label: string; users: number }
export interface AdminUsersIdentity { provider: string; users: number }
export interface AdminUsersAdoption {
  total_personal_feeds: number
  active_personal_feeds: number
  invite_code_users: number
  share_users: number
  mobile_push_users: number
}
export interface AdminUsersOverview {
  generated_at: string
  timezone: string
  days: AdminUsersDays
  exclude_admins: boolean
  summary: AdminUsersSummary
  daily_series: AdminUsersDailyPoint[]
  retention: AdminUsersRetention
  milestones: AdminUsersMilestone[]
  identity_breakdown: AdminUsersIdentity[]
  adoption: AdminUsersAdoption
}
export interface AdminUsersListParams {
  q: string
  segment: AdminUsersSegment
  exclude_admins: boolean
  sort: AdminUsersSort
  limit: number
  offset: number
}
export interface AdminUserItem {
  id: number
  username: string
  display_name: string
  is_admin: boolean
  providers: string[]
  created_at: string | null
  last_active_at: string | null
  feed_count: number
  active_feed_count: number
  read_count: number
}
export interface AdminUsersList { total: number; limit: number; offset: number; items: AdminUserItem[] }
export const getAdminUsersOverview = (params: AdminUsersOverviewParams, signal?: AbortSignal) =>
  api.get<AdminUsersOverview>('/admin/users/overview', { params, signal }).then(res => res.data)
export const listAdminUsers = (params: AdminUsersListParams, signal?: AbortSignal) =>
  api.get<AdminUsersList>('/admin/users/list', { params, signal }).then(res => res.data)
