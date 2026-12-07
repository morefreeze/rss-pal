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
