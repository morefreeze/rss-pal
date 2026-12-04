import { fireEvent, render, screen, within } from '@testing-library/react'
import { expect, it } from 'vitest'
import FunnelPanel from '../src/components/FunnelPanel'

const stages = ['public_view', 'cta_click', 'register_success', 'first_subscribe', 'first_read', 'd1_return']
const steps = (counts: number[]) => stages.map((step, i) => ({ step, visitors: counts[i], events: counts[i] * 2 }))
const funnel = {
  collection_since: '2026-12-01T00:00:00Z', partial: true,
  steps: steps([100, 40, 20, 15, 10, 2]),
  by_entry: [
    { entry: 'landing', steps: steps([80, 30, 10, 8, 5, 1]) },
    { entry: 'share', steps: steps([50, 20, 15, 10, 6, 2]) },
    { entry: 'future-channel', steps: [] },
  ],
}

it('uses globally deduplicated totals and switches KPI, chart and highlighted comparison row together', () => {
  render(<FunnelPanel funnel={funnel} />)
  const kpis = screen.getByRole('group', { name: '核心转化指标' })
  expect(within(kpis).getByText('100')).toBeTruthy()
  expect(within(kpis).getAllByText('20.0%')).toHaveLength(2)
  expect(within(kpis).getByText('50.0%')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: '文章分享' }))
  expect(screen.getByRole('button', { name: '文章分享' }).getAttribute('aria-pressed')).toBe('true')
  expect(within(kpis).getByText('50')).toBeTruthy()
  expect(within(kpis).getByText('30.0%')).toBeTruthy()
  expect(within(kpis).getByText('40.0%')).toBeTruthy()
  expect(within(kpis).getByText('33.3%')).toBeTruthy()
  const chart = screen.getByRole('list', { name: '六阶段转化明细' })
  expect(within(chart).getAllByRole('listitem')).toHaveLength(6)
  expect(within(chart).getAllByRole('listitem')[2].textContent).toContain('75.0%')
  const row = screen.getByRole('row', { name: /文章分享/ })
  expect(row.getAttribute('aria-current')).toBe('true')
  expect(within(row).getAllByRole('cell').map(cell => cell.textContent)).toEqual(['50', '20', '15', '10', '6', '2', '40.0%', '30.0%', '40.0%'])
  fireEvent.click(screen.getByRole('button', { name: '全部入口' }))
  expect(within(kpis).getByText('100')).toBeTruthy()
  expect(row.hasAttribute('aria-current')).toBe(false)
})

it('fills missing stages with zeros and handles an empty future entry without invalid ratios', () => {
  const { container } = render(<FunnelPanel funnel={funnel} />)
  fireEvent.click(screen.getByRole('button', { name: 'future-channel' }))
  expect(screen.getByText('当前入口在所选时间段内暂无事件。')).toBeTruthy()
  expect(within(screen.getByRole('group', { name: '核心转化指标' })).getAllByText('—')).toHaveLength(3)
  expect(container.textContent).not.toMatch(/NaN|Infinity/)
  expect([...container.querySelectorAll<HTMLElement>('.funnel-bar-fill')].map(bar => bar.style.width)).toEqual(Array(6).fill('0%'))
})

it('keeps non-cohort ratios above 100% honest while scaling bars safely and keeping low UV visible', () => {
  const { container } = render(<FunnelPanel funnel={{ ...funnel, steps: steps([50, 100, 1, 0, 2, 1]).reverse() }} />)
  const rows = within(screen.getByRole('list', { name: '六阶段转化明细' })).getAllByRole('listitem')
  expect(rows[0].textContent).toContain('公开/分享访问')
  expect(rows[1].textContent).toContain('200.0%')
  expect(rows[4].textContent).toContain('较上步—')
  expect([...container.querySelectorAll<HTMLElement>('.funnel-bar-fill')].map(bar => bar.style.width)).toEqual(['50%', '100%', '2%', '0%', '2%', '2%'])
})

it('falls back to all entries when a refresh removes the selected entry', () => {
  const view = render(<FunnelPanel funnel={funnel} />)
  fireEvent.click(screen.getByRole('button', { name: '文章分享' }))
  view.rerender(<FunnelPanel funnel={{ ...funnel, by_entry: [] }} />)
  expect(screen.getByRole('button', { name: '全部入口' }).getAttribute('aria-pressed')).toBe('true')
  expect(within(screen.getByRole('group', { name: '核心转化指标' })).getByText('100')).toBeTruthy()
})

it('keeps every ratio undefined when the first stage is zero and preserves collection caveats', () => {
  render(<FunnelPanel funnel={{ ...funnel, steps: steps([0, 0, 0, 0, 0, 0]) }} />)
  expect(screen.getByText('所选时间段内暂无漏斗事件。')).toBeTruthy()
  expect(within(screen.getByRole('list', { name: '六阶段转化明细' })).getAllByText('—')).toHaveLength(12)
  expect(screen.getByText(/所选窗口不完整/)).toBeTruthy()
  expect(screen.getByText(/首次入口归因.*短链站与主站分别去重/)).toBeTruthy()
  expect(screen.getByText(/首读至少 20 小时.*UTC 日一次/)).toBeTruthy()
})
