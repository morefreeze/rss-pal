import axios from 'axios'
import { api } from './client'

export type FeedbackCategory = 'bug' | 'feature' | 'experience' | 'other'
export type FeedbackStatus = 'open' | 'in_progress' | 'resolved' | 'closed'
export const feedbackCategoryLabels: Record<FeedbackCategory, string> = { bug: '问题反馈', feature: '功能建议', experience: '体验建议', other: '其他' }
export const feedbackStatusLabels: Record<FeedbackStatus, string> = { open: '待处理', in_progress: '处理中', resolved: '已解决', closed: '已关闭' }

export interface FeedbackAttachmentDTO {
  id: number
  content_type: string
  size_bytes: number
  created_at: string
}
export interface UserFeedbackDTO {
  id: number
  category: FeedbackCategory
  title: string
  content: string
  contact: string
  page_url: string
  status: FeedbackStatus
  admin_reply: string
  replied_at: string | null
  resolved_at: string | null
  created_at: string
  updated_at: string
  attachments: FeedbackAttachmentDTO[]
}
export interface FeedbackClientContext {
  viewport?: string
  user_agent?: string
  language?: string
  platform?: string
  theme?: string
  app_version?: string
}
export interface PublicFeedbackReceiptDTO {
  id: number
  category: FeedbackCategory
  status: FeedbackStatus
  attachment_count: number
  created_at: string
}
export interface AdminFeedbackDTO extends UserFeedbackDTO {
  user_id: number | null
  username: string
  nickname: string
  client_context: FeedbackClientContext
  admin_note: string
  replied_by: number | null
}
export interface FeedbackPage<T> { items: T[]; total: number; limit: number; offset: number }
export type FeedbackCounts = Record<FeedbackStatus | 'total', number>
export interface AdminFeedbackPageResult extends FeedbackPage<AdminFeedbackDTO> { counts: FeedbackCounts }
export interface FeedbackPagination { limit?: number; offset?: number }
export interface AdminFeedbackFilters extends FeedbackPagination {
  status?: FeedbackStatus | ''
  category?: FeedbackCategory | ''
  source?: 'all' | 'user' | 'anonymous'
  q?: string
}
export interface FeedbackUpdate { status?: FeedbackStatus; admin_reply?: string; admin_note?: string }

export const submitFeedback = (formData: FormData, signal?: AbortSignal) =>
  api.post<UserFeedbackDTO>('/feedback', formData, { timeout: 60000, ...(signal ? { signal } : {}) }).then(res => res.data)

// Do not use the authenticated client here: anonymous submissions carry only captcha proof.
// Let the browser generate the multipart Content-Type and its boundary.
export const submitPublicFeedback = (formData: FormData, captchaResponse: string, signal?: AbortSignal) =>
  axios.post<PublicFeedbackReceiptDTO>('/api/public/feedback', formData, {
    timeout: 60000,
    headers: { 'X-Captcha-Response': captchaResponse },
    ...(signal ? { signal } : {}),
  }).then(res => res.data)

export const listMyFeedback = (params: FeedbackPagination = {}) =>
  api.get<FeedbackPage<UserFeedbackDTO>>('/feedback', { params }).then(res => res.data)
export const fetchFeedbackAttachmentBlob = (feedbackId: number, attachmentId: number, admin = false) =>
  api.get<Blob>(`/${admin ? 'admin/' : ''}feedback/${feedbackId}/attachments/${attachmentId}`, { responseType: 'blob' }).then(res => res.data)
export const listAdminFeedback = (params: AdminFeedbackFilters = {}) =>
  api.get<AdminFeedbackPageResult>('/admin/feedback', { params }).then(res => res.data)
export const getAdminFeedback = (id: number) =>
  api.get<AdminFeedbackDTO>(`/admin/feedback/${id}`).then(res => res.data)
export const updateAdminFeedback = (id: number, update: FeedbackUpdate) =>
  api.patch<AdminFeedbackDTO>(`/admin/feedback/${id}`, update).then(res => res.data)
export const deleteAdminFeedback = (id: number) =>
  api.delete<{ deleted: boolean }>(`/admin/feedback/${id}`).then(res => res.data)
