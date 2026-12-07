import { useEffect, useMemo, useRef } from 'react'
import type { ArticleSummaryHistoryItem } from '../api/client'
import { summaryHistoryOptions } from '../utils/summaryHistory'

export default function SummaryHistory({ items, selectedId, onSelect }: {
  items: ArticleSummaryHistoryItem[]
  selectedId: number | undefined
  onSelect: (id: number) => void
}) {
  const options = useMemo(() => summaryHistoryOptions(items), [items])
  const rail = useRef<HTMLDivElement>(null)
  const latestId = items[0]?.id
  useEffect(() => {
    if (selectedId === latestId && rail.current) rail.current.scrollLeft = 0
  }, [selectedId, latestId])
  return <div ref={rail} className="article-summary-history" role="group" aria-label="总结历史版本">
    {options.map(option => <button
      key={option.id}
      type="button"
      className="article-summary-history-option"
      aria-pressed={option.id === selectedId}
      title={option.title}
      onClick={() => onSelect(option.id)}
    >{option.label}</button>)}
  </div>
}
