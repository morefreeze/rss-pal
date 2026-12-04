import type { BriefingIndex, BriefingTab } from '../api/client'

export type DailyCellStatus = 'done' | 'pending' | 'disabled' | 'today' | 'future'
export type WeeklyPeriodStatus = 'done' | 'pending' | 'disabled' | 'today'

const WEEKDAY_SHORT = ['日', '一', '二', '三', '四', '五', '六']

export function pad2(n: number): string {
  return n < 10 ? '0' + n : String(n)
}

// Anchor every calendar date at 12:00 UTC so UTC getters match Asia/Shanghai
// calendar values regardless of the browser's local timezone.
export function formatYMD(date: Date): string {
  return `${date.getUTCFullYear()}-${pad2(date.getUTCMonth() + 1)}-${pad2(date.getUTCDate())}`
}

export function parseYMD(value: string): Date | null {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(value)
  if (!match) return null
  const year = Number(match[1])
  const month = Number(match[2])
  const day = Number(match[3])
  const date = new Date(Date.UTC(year, month - 1, day, 12))
  if (
    date.getUTCFullYear() !== year
    || date.getUTCMonth() !== month - 1
    || date.getUTCDate() !== day
  ) {
    return null
  }
  return date
}

export function shiftYMD(value: string, deltaDays: number): string {
  const parsed = parseYMD(value)
  if (!parsed) return value
  const next = new Date(parsed)
  next.setUTCDate(parsed.getUTCDate() + deltaDays)
  return formatYMD(next)
}

export function monthKeyFromYMD(value: string): string {
  const parsed = parseYMD(value)
  if (!parsed) return ''
  return `${parsed.getUTCFullYear()}-${pad2(parsed.getUTCMonth() + 1)}`
}

export function formatBriefingDateShort(value: string): string {
  const parsed = parseYMD(value)
  if (!parsed) return value
  return `${parsed.getUTCMonth() + 1}月${parsed.getUTCDate()}日 周${WEEKDAY_SHORT[parsed.getUTCDay()]}`
}

export function formatBriefingDateLong(value: string): string {
  const parsed = parseYMD(value)
  if (!parsed) return value
  return `${parsed.getUTCFullYear()}年${parsed.getUTCMonth() + 1}月${parsed.getUTCDate()}日 · 星期${WEEKDAY_SHORT[parsed.getUTCDay()]}`
}

// ISO 8601 month-relative week number: a week belongs to the month containing
// its Thursday (equivalent to >= 4 days in that month).
export function monthRelativeWeekNumber(weekStart: string): number {
  const monday = parseYMD(weekStart)
  if (!monday) return 1
  const thursday = new Date(monday)
  thursday.setUTCDate(monday.getUTCDate() + 3)
  const year = thursday.getUTCFullYear()
  const month0 = thursday.getUTCMonth()
  const firstOfMonth = new Date(Date.UTC(year, month0, 1, 12))
  const dow = firstOfMonth.getUTCDay()
  const offsetToFirstThursday = (4 - dow + 7) % 7
  const firstThursday = new Date(firstOfMonth)
  firstThursday.setUTCDate(firstOfMonth.getUTCDate() + offsetToFirstThursday)
  const firstW1Monday = new Date(firstThursday)
  firstW1Monday.setUTCDate(firstThursday.getUTCDate() - 3)
  const diffDays = Math.round((monday.getTime() - firstW1Monday.getTime()) / 86400000)
  return Math.floor(diffDays / 7) + 1
}

export function formatWeekRangeShort(weekStart: string): string {
  const start = parseYMD(weekStart)
  if (!start) return weekStart
  const end = new Date(start)
  end.setUTCDate(start.getUTCDate() + 6)
  return `${pad2(start.getUTCMonth() + 1)}.${pad2(start.getUTCDate())}–${pad2(end.getUTCMonth() + 1)}.${pad2(end.getUTCDate())}`
}

export function formatWeekRangeLong(weekStart: string): string {
  const start = parseYMD(weekStart)
  if (!start) return weekStart
  const end = new Date(start)
  end.setUTCDate(start.getUTCDate() + 6)
  const startYear = start.getUTCFullYear()
  const endYear = end.getUTCFullYear()
  if (startYear !== endYear) {
    return `${startYear}年${start.getUTCMonth() + 1}月${start.getUTCDate()}日 – ${endYear}年${end.getUTCMonth() + 1}月${end.getUTCDate()}日`
  }
  return `${startYear}年${start.getUTCMonth() + 1}月${start.getUTCDate()}日 – ${end.getUTCMonth() + 1}月${end.getUTCDate()}日`
}

export function classifyDailyCell(date: string, index: BriefingIndex | null): DailyCellStatus {
  if (!index || !index.today_label) return 'disabled'
  if (date > index.today_label) return 'future'
  if (date === index.today_label) return 'today'
  if (index.cached.includes(date)) return 'done'
  if (date >= index.pending_window_start) return 'pending'
  return 'disabled'
}

export function classifyWeeklyPeriod(weekStart: string, index: BriefingIndex | null): WeeklyPeriodStatus {
  if (!index || !index.this_week_start) return 'disabled'
  if (weekStart === index.this_week_start) return 'today'
  if (index.cached.includes(weekStart)) return 'done'
  if (weekStart >= index.pending_window_start && weekStart < index.this_week_start) return 'pending'
  return 'disabled'
}

export function buildRecentWeeks(anchorWeekStart: string, count = 8): string[] {
  const anchor = parseYMD(anchorWeekStart)
  if (!anchor) return []
  const out: string[] = []
  for (let i = count - 1; i >= 0; i--) {
    const d = new Date(anchor)
    d.setUTCDate(anchor.getUTCDate() - i * 7)
    out.push(formatYMD(d))
  }
  return out
}

export function getNavigableBriefingPeriods(
  kind: BriefingTab,
  index: BriefingIndex | null,
  currentPeriod: string,
): { prev: string | null; next: string | null; latest: string | null } {
  if (!index || !currentPeriod) return { prev: null, next: null, latest: null }
  const set = new Set<string>()
  if (kind === 'daily') {
    const today = index.today_label
    if (!today) return { prev: null, next: null, latest: null }
    const lookbackMin = shiftYMD(today, -30)
    for (const d of index.cached) {
      if (d >= lookbackMin && d <= today) set.add(d)
    }
    let cursor = index.pending_window_start
    while (cursor && cursor <= today) {
      if (cursor >= lookbackMin) set.add(cursor)
      cursor = shiftYMD(cursor, 1)
    }
    set.add(today)
    const sorted = Array.from(set).sort()
    const prev = [...sorted].reverse().find(d => d < currentPeriod) ?? null
    const next = sorted.find(d => d > currentPeriod) ?? null
    const latestCached = [...index.cached].filter(d => d >= lookbackMin && d < today).sort().pop() ?? null
    return { prev, next, latest: latestCached || today }
  }

  const thisWeek = index.this_week_start
  if (!thisWeek) return { prev: null, next: null, latest: null }
  const weeks = buildRecentWeeks(thisWeek, 12)
  for (const ws of weeks) {
    if (classifyWeeklyPeriod(ws, index) !== 'disabled') set.add(ws)
  }
  for (const ws of index.cached) set.add(ws)
  const sorted = Array.from(set).sort()
  const prev = [...sorted].reverse().find(w => w < currentPeriod) ?? null
  const next = sorted.find(w => w > currentPeriod) ?? null
  const latestCached = [...index.cached].filter(w => w < thisWeek).sort().pop() ?? null
  return { prev, next, latest: latestCached || thisWeek }
}

export function stripBriefingMarkdown(text: string): string {
  return text
    .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
    .replace(/[#*`_~>[\]]/g, '')
    .replace(/\n+/g, ' ')
    .replace(/[•▸]\s*/g, '')
    .replace(/\s{2,}/g, ' ')
    .trim()
}
