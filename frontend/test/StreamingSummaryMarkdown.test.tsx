import { render } from '@testing-library/react'
import { expect, it } from 'vitest'
import { splitStreamingSummary, StreamingSummaryMarkdown } from '../src/components/StreamingSummaryMarkdown'

it('leaves a stable completed block mounted while growing a tail with an unfinished link', () => {
  const view = render(<StreamingSummaryMarkdown source={'已写好的段落。\n\n接着 [原文](https://ex'} active />)
  const stable = view.getByText('已写好的段落。')
  expect(view.container.querySelector('a')).toBeNull()
  expect(view.container.querySelector('[data-summary-caret]')).not.toBeNull()
  expect(view.container.textContent).not.toContain('▍')
  view.rerender(<StreamingSummaryMarkdown source={'已写好的段落。\n\n接着 [原文](https://example.com)'} active />)
  expect(view.getByText('已写好的段落。')).toBe(stable)
  expect(view.getByRole('link').getAttribute('href')).toBe('https://example.com')
})

it('does not promote incomplete fences or activate a table while its header is arriving', () => {
  const start = '段落\n\n'
  expect(splitStreamingSummary(`${start}\x60\x60\x60go\n\na := 1\n\n`)).toEqual({ stable: ['段落'], tail: '\x60\x60\x60go\n\na := 1\n\n' })
  const view = render(<StreamingSummaryMarkdown source={`${start}| 案例 | 解释 |\n| ---`} active />)
  expect(view.container.querySelector('table')).toBeNull()
  view.rerender(<StreamingSummaryMarkdown source={`${start}| 案例 | 解释 |\n| --- | --- |\n| A | B |`} active />)
  expect(view.container.querySelector('table')).not.toBeNull()
})

it('does not split a loose list, or split a lone bold delimiter into another block', () => {
  expect(splitStreamingSummary('- 首项\n\n- 次项\n\n')).toEqual({ stable: [], tail: '- 首项\n\n- 次项\n\n' })
  expect(splitStreamingSummary('前文\n\n**粗体')).toEqual({ stable: ['前文'], tail: '**粗体' })
})
