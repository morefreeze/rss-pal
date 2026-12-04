import UiIcon from './UiIcon'
import { useEffect, useMemo, useState } from 'react'
import { getBriefingIndex, BriefingIndex } from '../api/client'
import {
  classifyDailyCell,
  formatYMD,
  monthKeyFromYMD,
  pad2,
  parseYMD,
  type DailyCellStatus,
} from '../utils/briefingDates'
import './BriefingPage.css'

interface Props {
  currentDate: string                  // YYYY-MM-DD — the digest's shown_date
  onPick: (date: string) => void
  onClose?: () => void
  variant?: 'popover' | 'inline'
}

function firstOfMonth(year: number, month0: number): Date {
  return new Date(Date.UTC(year, month0, 1, 12))
}

const WEEKDAY_LABELS = ['一', '二', '三', '四', '五', '六', '日']

export default function BriefingCalendar({
  currentDate,
  onPick,
  onClose,
  variant = 'popover',
}: Props) {
  const fallbackMonth = useMemo(() => {
    const d = parseYMD(currentDate) ?? new Date()
    return `${d.getUTCFullYear()}-${pad2(d.getUTCMonth() + 1)}`
  }, [currentDate])

  const [month, setMonth] = useState(fallbackMonth)
  const [index, setIndex] = useState<BriefingIndex | null>(null)

  useEffect(() => {
    const nextMonth = monthKeyFromYMD(currentDate)
    if (nextMonth) setMonth(nextMonth)
  }, [currentDate])

  const [year, monthOneBased] = useMemo(() => {
    const [y, m] = month.split('-').map(Number)
    return [y, m]
  }, [month])
  const month0 = monthOneBased - 1

  useEffect(() => {
    let active = true
    const first = firstOfMonth(year, month0)
    const last = new Date(first)
    last.setUTCMonth(first.getUTCMonth() + 1)
    last.setUTCDate(0)
    const fromDate = new Date(first)
    fromDate.setUTCDate(first.getUTCDate() - 7)
    const toDate = new Date(last)
    toDate.setUTCDate(last.getUTCDate() + 7)
    getBriefingIndex('daily', formatYMD(fromDate), formatYMD(toDate))
      .then(data => { if (active) setIndex(data) })
      .catch(() => { /* leave cells uncolored on error */ })
    return () => { active = false }
  }, [year, month0])

  const grid = useMemo(() => {
    const first = firstOfMonth(year, month0)
    let firstDow = first.getUTCDay()
    if (firstDow === 0) firstDow = 7
    const gridStart = new Date(first)
    gridStart.setUTCDate(first.getUTCDate() - (firstDow - 1))
    const days: { date: string; inMonth: boolean }[] = []
    for (let i = 0; i < 42; i++) {
      const d = new Date(gridStart)
      d.setUTCDate(gridStart.getUTCDate() + i)
      days.push({
        date: formatYMD(d),
        inMonth: d.getUTCMonth() === month0,
      })
    }
    return days
  }, [year, month0])

  const shiftMonth = (delta: number) => {
    const next = new Date(Date.UTC(year, month0 + delta, 1, 12))
    setMonth(`${next.getUTCFullYear()}-${pad2(next.getUTCMonth() + 1)}`)
  }

  const isInline = variant === 'inline'

  return (
    <div
      role={isInline ? 'region' : 'dialog'}
      aria-label="选择日期"
      className={`briefing-calendar briefing-calendar--${variant}`}
    >
      <div className="briefing-cal-header">
        <button
          type="button"
          onClick={() => shiftMonth(-1)}
          aria-label="上一月"
          className="briefing-cal-nav"
        >
          <UiIcon name="chevronLeft" size={14} />
        </button>
        <div className="briefing-cal-month">{year}年{monthOneBased}月</div>
        <button
          type="button"
          onClick={() => shiftMonth(1)}
          aria-label="下一月"
          className="briefing-cal-nav"
        >
          <UiIcon name="chevronRight" size={14} />
        </button>
      </div>
      <div className="briefing-cal-weekdays">
        {WEEKDAY_LABELS.map(w => (
          <div key={w} className="briefing-cal-weekday">{w}</div>
        ))}
      </div>
      <div className="briefing-cal-grid">
        {grid.map(({ date, inMonth }) => {
          const status: DailyCellStatus = inMonth ? classifyDailyCell(date, index) : 'future'
          const disabled = !inMonth || status === 'disabled' || status === 'future'
          const isCurrent = date === currentDate
          const hasDot = inMonth && (status === 'done' || status === 'pending' || status === 'today')
          return (
            <button
              type="button"
              key={date}
              disabled={disabled}
              aria-disabled={disabled}
              aria-current={isCurrent ? 'true' : undefined}
              onClick={() => { if (!disabled) onPick(date) }}
              data-status={inMonth ? status : 'out'}
              className="briefing-cal-cell"
            >
              <span>{Number(date.slice(-2))}</span>
              {hasDot && <span className="briefing-cal-dot" aria-hidden="true" />}
            </button>
          )
        })}
      </div>
      <div className="briefing-cal-legend" aria-hidden="true">
        <span className="briefing-cal-legend-item">
          <span className="briefing-cal-legend-dot briefing-cal-legend-dot--done" />
          已生成
        </span>
        <span className="briefing-cal-legend-item">
          <span className="briefing-cal-legend-dot briefing-cal-legend-dot--pending" />
          生成中
        </span>
        <span className="briefing-cal-legend-item">
          <span className="briefing-cal-legend-dot briefing-cal-legend-dot--today" />
          今日
        </span>
      </div>
      {!isInline && onClose && (
        <div className="briefing-cal-footer">
          <button type="button" onClick={onClose} className="btn-ghost btn-sm">关闭</button>
        </div>
      )}
    </div>
  )
}
