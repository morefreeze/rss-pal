import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import CollapsibleFab from '../src/components/CollapsibleFab'

it('keeps the outline FAB on the theme surface when expanded and collapsed', () => {
  render(<CollapsibleFab articleId={981} icon="download" label="抓取列表" variant="outline" onActivate={vi.fn()} />)
  const pill = screen.getByTitle('抓取列表')
  expect(pill.style.background).toBe('var(--bg-elevated, var(--surface))')
  expect(pill.style.color).toBe('var(--accent)')
  fireEvent.click(screen.getByRole('button', { name: '收起 抓取列表' }))
  const strip = screen.getByRole('button', { name: '展开 抓取列表' })
  expect(strip.style.background).toBe('var(--bg-elevated, var(--surface))')
  expect(strip.style.color).toBe('var(--accent)')
  fireEvent.click(strip)
  expect(screen.getByTitle('抓取列表').style.background).toBe('var(--bg-elevated, var(--surface))')
})
