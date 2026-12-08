import { describe, expect, it } from 'vitest'
import type { ArticleSummaryHistoryItem } from '../api/client'
import { summaryHistoryOptions, summarySelectionOptions, latestSummaryHistory } from './summaryHistory'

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

describe('summary selection tree', () => {
  it('interleaves all template parents and descending indented versions, retaining deleted templates', () => {
    const rows = [item(), item({ id: 2, version: 2 }), item({ id: 3, template_id: 5, template_key: 'template:5', template_name: '深度分析' }), item({ id: 4, template_key: 'template:9', template_name: '已删除模板' })]
    const options = summarySelectionOptions(rows, [{ id: 5, name: '深度分析' }, { id: 6, name: '未使用模板' }])
    expect(options.map(option => option.value)).toEqual(['default', 'history:2', 'history:1', 'template:5', 'history:3', 'template:6', 'history:4'])
    expect(options.filter(option => option.value.startsWith('history:')).every(option => option.label.startsWith('　'))).toBe(true)
    expect(options[options.length - 1]?.label).toBe('　已删除模板 · 12-07 14:20')
    expect(rows[0].id).toBe(1)
  })

  it('puts the pending version first under its parent and keeps it selectable', () => {
    const pending = { articleId: 42, templateKey: 'template:5', templateName: '深度分析', version: 4 }
    const options = summarySelectionOptions([item({ template_id: 5, template_key: 'template:5', version: 3 })], [{ id: 5, name: '深度分析' }], pending)
    expect(options.map(option => option.value)).toEqual(['default', 'template:5', 'pending', 'history:1'])
    expect(options[2].label).toBe('　深度分析 V4 生成中')
  })

  it('selects the newest history by time and breaks timestamp ties by id, independently of template version', () => {
    expect(latestSummaryHistory([item({ id: 9, version: 9, created_at: '2026-12-01T00:00:00Z' }), item({ id: 10 }), item({ id: 11 })])?.id).toBe(11)
    expect(latestSummaryHistory([])).toBeUndefined()
  })
})
