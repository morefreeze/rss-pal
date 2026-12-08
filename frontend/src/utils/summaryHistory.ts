import type { ArticleSummaryHistoryItem } from '../api/client'

export function summaryHistoryOptions(items: ArticleSummaryHistoryItem[]) {
  const countByKey = new Map<string, number>()
  for (const item of items) countByKey.set(item.template_key, (countByKey.get(item.template_key) ?? 0) + 1)
  const hasMultipleTemplates = countByKey.size > 1
  const pad = (value: number) => String(value).padStart(2, '0')
  return items.map(item => {
    const date = new Date(item.created_at)
    const time = Number.isNaN(date.getTime()) ? '时间未知'
      : `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`
    const fullTime = Number.isNaN(date.getTime()) ? '时间未知' : date.toLocaleString()
    const version = !hasMultipleTemplates || countByKey.get(item.template_key)! > 1 ? ` V${item.version}` : ''
    return {
      id: item.id,
      label: `${item.template_name}${version}${hasMultipleTemplates ? ` · ${time}` : ''}`,
      title: `${item.template_name} V${item.version} · ${fullTime}`,
    }
  })
}

export type PendingSummaryVersion = {
  articleId: number
  templateKey: string
  templateName: string
  version: number
}

export function latestSummaryHistory(items: ArticleSummaryHistoryItem[]) {
  return [...items].sort((a, b) => (Date.parse(b.created_at) - Date.parse(a.created_at) || 0) || b.id - a.id)[0]
}

export function summaryTemplateKey(templateId?: number) {
  return templateId === undefined ? 'default' : `template:${templateId}`
}

export function summarySelectionOptions(
  items: ArticleSummaryHistoryItem[],
  templates: { id: number; name: string }[],
  pending?: PendingSummaryVersion | null,
) {
  const labels = new Map(summaryHistoryOptions(items).map(option => [option.id, option]))
  const groups = [
    { key: 'default', name: '默认模板' },
    ...templates.map(template => ({ key: summaryTemplateKey(template.id), name: template.name })),
  ]
  const options: { value: string; label: string; title?: string }[] = []
  const appendVersions = (key: string) => {
    if (pending?.templateKey === key) options.push({ value: 'pending', label: `　${pending.templateName} V${pending.version} 生成中` })
    for (const item of items.filter(item => item.template_key === key).sort((a, b) => b.version - a.version || (Date.parse(b.created_at) - Date.parse(a.created_at) || 0))) {
      const label = labels.get(item.id)!
      options.push({ value: `history:${item.id}`, label: `　${label.label}`, title: label.title })
    }
  }
  for (const group of groups) {
    options.push({ value: group.key, label: group.name })
    appendVersions(group.key)
  }
  // Deleted templates retain their immutable history, without a generatable parent.
  const knownKeys = new Set(groups.map(group => group.key))
  const orphanKeys = new Set(items.map(item => item.template_key).filter(key => !knownKeys.has(key)))
  if (pending && !knownKeys.has(pending.templateKey)) orphanKeys.add(pending.templateKey)
  for (const key of orphanKeys) appendVersions(key)
  return options
}
