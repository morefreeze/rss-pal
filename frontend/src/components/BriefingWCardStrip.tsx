import { useEffect, useMemo, useRef, useState } from 'react'
import { getBriefingIndex, BriefingIndex } from '../api/client'
import {
  buildRecentWeeks,
  classifyWeeklyPeriod,
  formatWeekRangeShort,
  formatYMD,
  monthRelativeWeekNumber,
  parseYMD,
  type WeeklyPeriodStatus,
} from '../utils/briefingDates'
import './BriefingPage.css'

interface Props {
  currentWeekStart: string             // YYYY-MM-DD (Monday Asia/Shanghai)
  onPick: (weekStart: string) => void
  variant?: 'strip' | 'list'
  index?: BriefingIndex | null
}

function statusBadge(ws: string, status: WeeklyPeriodStatus): string {
  if (status === 'today') return '本周'
  if (status === 'pending') return '生成中'
  return `W${monthRelativeWeekNumber(ws)}`
}

export default function BriefingWCardStrip({
  currentWeekStart,
  onPick,
  variant = 'strip',
  index: providedIndex,
}: Props) {
  const [fetchedIndex, setFetchedIndex] = useState<BriefingIndex | null>(null)
  const stripRef = useRef<HTMLDivElement>(null)
  const index = providedIndex !== undefined ? providedIndex : fetchedIndex

  const anchor = index?.this_week_start ?? currentWeekStart
  const weeks = useMemo(() => buildRecentWeeks(anchor, 8), [anchor])

  useEffect(() => {
    if (providedIndex !== undefined || weeks.length === 0) return
    let active = true
    const from = weeks[0]
    const last = parseYMD(weeks[weeks.length - 1])
    if (!last) return
    last.setUTCDate(last.getUTCDate() + 6)
    getBriefingIndex('weekly', from, formatYMD(last))
      .then(data => { if (active) setFetchedIndex(data) })
      .catch(() => { /* leave uncolored */ })
    return () => { active = false }
  }, [providedIndex, weeks])

  useEffect(() => {
    if (variant !== 'strip') return
    const el = stripRef.current
    if (el) el.scrollLeft = el.scrollWidth
  }, [variant, weeks])

  if (variant === 'list') {
    const newestFirst = [...weeks].reverse()
    return (
      <div className="briefing-week-list" role="list" aria-label="近期周报">
        {newestFirst.map(ws => {
          const status = classifyWeeklyPeriod(ws, index)
          const disabled = status === 'disabled'
          const isCurrent = ws === currentWeekStart
          return (
            <button
              type="button"
              role="listitem"
              key={ws}
              disabled={disabled}
              aria-disabled={disabled}
              aria-current={isCurrent ? 'true' : undefined}
              data-status={status}
              onClick={() => { if (!disabled) onPick(ws) }}
              className="briefing-week-row"
            >
              <span className="briefing-status-dot" data-status={status} aria-hidden="true" />
              <span className="briefing-week-row-range">{formatWeekRangeShort(ws)}</span>
              <span className="briefing-week-row-badge">{statusBadge(ws, status)}</span>
            </button>
          )
        })}
      </div>
    )
  }

  return (
    <div ref={stripRef} className="briefing-week-strip" aria-label="选择周报期数">
      {weeks.map(ws => {
        const status = classifyWeeklyPeriod(ws, index)
        const disabled = status === 'disabled'
        const isCurrent = ws === currentWeekStart
        return (
          <button
            type="button"
            key={ws}
            disabled={disabled}
            aria-disabled={disabled}
            aria-current={isCurrent ? 'true' : undefined}
            data-status={status}
            onClick={() => { if (!disabled) onPick(ws) }}
            className="briefing-week-chip"
          >
            <div className="briefing-week-chip-head">
              <span className="briefing-status-dot" data-status={status} aria-hidden="true" />
              <span>W{monthRelativeWeekNumber(ws)}</span>
            </div>
            <div className="briefing-week-chip-range">{formatWeekRangeShort(ws)}</div>
          </button>
        )
      })}
    </div>
  )
}
