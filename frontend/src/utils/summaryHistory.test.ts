import { describe, expect, it } from 'vitest'
import type { ArticleSummaryHistoryItem } from '../api/client'
import { summaryHistoryOptions } from './summaryHistory'

const item = (overrides: Partial<ArticleSummaryHistoryItem> = {}): ArticleSummaryHistoryItem => ({
  id: 1, article_id: 42, template_id: null, template_key: 'default', template_name: '默认模板',
  version: 1, summary_brief: '', summary_detailed: '', entry_point: 'manual',
  created_at: new Date(2026, 11, 7, 14, 20, 30).toISOString(), ...overrides,
})

describe('summary history labels', () => {
  it('uses versions for repeated generations of one template', () => {
    const rows = [item({ id: 2, version: 2 }), item()]
    expect(summaryHistoryOptions(rows).map(option => option.label)).toEqual(['默认模板 V2', '默认模板 V1'])
    expect(summaryHistoryOptions(rows)[0].title).toBe(`默认模板 V2 · ${new Date(rows[0].created_at).toLocaleString()}`)
  })

  it('uses local month/day and time for distinct templates', () => {
    const rows = [item({ template_key: 'deep', template_name: '深度分析' }), item()]
    expect(summaryHistoryOptions(rows).map(option => option.label)).toEqual(['深度分析 · 12-07 14:20', '默认模板 · 12-07 14:20'])
  })

  it('includes both versions and time for repeated templates in a mixed history', () => {
    const rows = [item({ id: 3, version: 2 }), item({ id: 2, template_key: 'deep', template_name: '深度分析' }), item()]
    expect(summaryHistoryOptions(rows).map(option => option.label)).toEqual(['默认模板 V2 · 12-07 14:20', '深度分析 · 12-07 14:20', '默认模板 V1 · 12-07 14:20'])
  })

  it('groups by template key even when names are identical', () => {
    const options = summaryHistoryOptions([item(), item({ id: 2, template_key: 'custom' })])
    expect(options.map(option => option.label)).toEqual(['默认模板 · 12-07 14:20', '默认模板 · 12-07 14:20'])
  })
})
