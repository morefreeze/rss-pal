import axios from 'axios'
import { api } from './client'
export interface Summary {
  id: number
  issue_number: number
  slug: string
  title: string
  subtitle: string
  period_start: string
  period_end: string
  status: string
}
export interface Section {
  key: string
  title: string
  description: string
  sort_order: number
}
interface Article {
  url: string
  title: string
  source_name: string
  author: string
  published_at?: string
  summary: string
  like_count: number
  save_count: number
  reader_count: number
  community_score: number
  source_origin: string
  article_id?: number
}
export interface Item extends Article {
  id: number
  section_key: string
  sort_order: number
  editor_comment: string
  tags: string[]
  ai_score: number
}
export interface Candidate extends Article {
  in_issue: boolean
  subscriber_count: number
  ai_score?: number | null
  ai_dimensions?: { depth: number; practicality: number; novelty: number; relevance: number }
  ai_reason: string
  ai_summary: string
  ai_section: string
  suggested_section?: string
  manual_note?: string
}
export interface Issue extends Summary {
  sections: Section[]
  editorial: string
  items: Item[]
}
export interface Pool {
  candidates: Candidate[]
  total: number
  stats: { total_candidates: number; with_community_signals: number; ai_scored: number; shortlisted: number }
}
export interface Subscribers {
  active_count: number
  total_count: number
  subscribers: { email: string; status: string; subscribed_at: string }[]
}
export interface Edition {
  issue: Issue
  prev_slug: string
  next_slug: string
}
export interface FileData {
  content: string
  filename: string
  content_type: string
}
const base = '/admin/newsletter',
  issues = base + '/issues',
  candidates = base + '/candidates',
  subs = base + '/subscribers',
  pub = '/api/public/newsletter'
const path = (id: number) => issues + '/' + id
type Detail = { issue: Issue }
const slow = { timeout: 120000 }
export const newsletter = {
  archive: () => axios.get<{ issues: Summary[]; subscriber_count: number }>(pub + '/issues'),
  read: (slug: string) => axios.get<Edition>(pub + '/issues/' + encodeURIComponent(slug)),
  subscribe: (email: string) =>
    axios.post<{ ok: boolean; message: string }>(pub + '/subscribe', { email, source: 'web' }),
  list: () => api.get<{ issues: Summary[] }>(issues),
  create: () => api.post<Detail>(issues, {}),
  get: (id: number) => api.get<Detail>(path(id)),
  save: ({ id, title, subtitle, slug, editorial, sections, period_start, period_end }: Issue) =>
    api.put<Detail>(path(id), { title, subtitle, slug, editorial, sections, period_start, period_end }),
  remove: (id: number) => api.delete(path(id)),
  publish: (id: number, withdraw: boolean) => api.post<Detail>(path(id) + (withdraw ? '/unpublish' : '/publish')),
  generate: (id: number) =>
    api.post<{ title_suggestions: string[]; editorial: string }>(path(id) + '/generate-editorial', {}, slow),
  export: (id: number, format: string) => api.get<FileData>(path(id) + '/export', { params: { format } }),
  pool: (params: Record<string, string | number | boolean | undefined>) => api.get<Pool>(candidates, { params }),
  score: (days: number) =>
    api.post<{ scored: number; failed: number }>(candidates + '/ai-score', { days, urls: [], limit: 10 }, slow),
  state: ({ url, title, source_name, manual_note = '' }: Candidate, status: string) =>
    api.patch(candidates + '/state', { url, title, source_name, manual_note, status }),
  manual: (data: Record<string, string | number>) => api.post(candidates + '/manual', data, slow),
  add: (
    id: number,
    {
      url,
      title,
      source_name,
      author,
      published_at,
      summary,
      ai_summary,
      ai_score,
      community_score,
      like_count,
      save_count,
      reader_count,
      source_origin,
      article_id,
    }: Candidate,
    section_key: string,
  ) =>
    api.post(path(id) + '/items', {
      url,
      title,
      source_name,
      author,
      published_at: published_at || undefined,
      section_key,
      summary: ai_summary || summary,
      editor_comment: '',
      tags: [],
      ai_score: ai_score ?? 0,
      community_score,
      like_count,
      save_count,
      reader_count,
      source_origin,
      article_id,
    }),
  update: (id: number, item: Item) => api.put(path(id) + '/items/' + item.id, item),
  drop: (id: number, item: number) => api.delete(path(id) + '/items/' + item),
  reorder: (id: number, items: Pick<Item, 'id' | 'section_key'>[]) => {
    const positions = new Map<string, number>()
    return api.post<Detail>(path(id) + '/items/reorder', {
      items: items.map(({ id, section_key }) => {
        const sort_order = positions.get(section_key) ?? 0
        positions.set(section_key, sort_order + 1)
        return { id, section_key, sort_order }
      }),
    })
  },
  subscribers: () => api.get<Subscribers>(subs, { params: { status: 'active', format: 'json' } }),
  csv: () => api.get<string>(subs, { params: { status: 'active', format: 'csv' }, responseType: 'text' }),
}
