import { describe, expect, it } from 'vitest'
import {
  formatBriefingDateLong,
  formatBriefingDateShort,
  formatWeekRangeLong,
  formatWeekRangeShort,
  getNavigableBriefingPeriods,
  monthRelativeWeekNumber,
  stripBriefingMarkdown,
} from '../src/utils/briefingDates'

describe('briefingDates', () => {
  it('formats daily short and long labels in a timezone-independent way', () => {
    expect(formatBriefingDateShort('2026-12-04')).toBe('12月4日 周五')
    expect(formatBriefingDateLong('2026-12-04')).toBe('2026年12月4日 · 星期五')
  })

  it('computes month-relative week numbers and range labels', () => {
    expect(monthRelativeWeekNumber('2026-11-30')).toBe(1) // Thursday is Dec 3
    expect(formatWeekRangeShort('2026-11-30')).toBe('11.30–12.06')
    expect(formatWeekRangeLong('2026-12-28')).toBe('2026年12月28日 – 2027年1月3日')
  })

  it('steps daily periods across cached, pending, and today while skipping gaps', () => {
    const index = {
      type: 'daily' as const,
      today_label: '2026-12-04',
      pending_window_start: '2026-12-01',
      cached: ['2026-11-28', '2026-12-02', '2026-12-03'],
    }
    expect(getNavigableBriefingPeriods('daily', index, '2026-12-02')).toEqual({
      prev: '2026-12-01',
      next: '2026-12-03',
      latest: '2026-12-03',
    })
    expect(getNavigableBriefingPeriods('daily', index, '2026-12-01')).toEqual({
      prev: '2026-11-28',
      next: '2026-12-02',
      latest: '2026-12-03',
    })
    expect(getNavigableBriefingPeriods('daily', index, '2026-12-04')).toEqual({
      prev: '2026-12-03',
      next: null,
      latest: '2026-12-03',
    })
  })

  it('steps weekly periods across cached, pending, and this week', () => {
    const index = {
      type: 'weekly' as const,
      this_week_start: '2026-11-30',
      pending_window_start: '2026-11-23',
      cached: ['2026-11-09', '2026-11-23'],
    }
    expect(getNavigableBriefingPeriods('weekly', index, '2026-11-23')).toEqual({
      prev: '2026-11-09',
      next: '2026-11-30',
      latest: '2026-11-23',
    })
  })

  it('strips markdown syntax for compact list previews', () => {
    expect(stripBriefingMarkdown('**重点**：查看 [链接](https://example.com)\n• 摘要内容')).toBe('重点：查看 链接 摘要内容')
  })
})
