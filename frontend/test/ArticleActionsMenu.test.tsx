import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import ArticleActionsMenu from '../src/components/ArticleActionsMenu'

afterEach(() => vi.unstubAllGlobals())

function setup(anchor = new DOMRect(25, 300, 40, 44)) {
  const onDelete = vi.fn()
  const { container, unmount } = render(<ArticleActionsMenu onDelete={onDelete} />)
  const trigger = screen.getByRole('button', { name: '更多操作' })
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function () {
    return this === trigger ? anchor : new DOMRect(0, 0, Math.min(140, parseFloat(this.style.maxWidth) || 140), 54)
  })
  return { container, trigger, onDelete, unmount }
}

describe('article detail actions menu', () => {
  it('uses the themed surface fallback for its portalled panel', () => {
    const { trigger } = setup()
    fireEvent.click(trigger)
    expect(screen.getByRole('menu').style.background).toBe('var(--bg-elevated, var(--surface))')
  })

  it('keeps the menu on screen when the action bar wraps its trigger to the left', () => {
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 844)
    const { trigger } = setup()
    fireEvent.click(trigger)
    const menu = screen.getByRole('menu')
    expect(parseFloat(menu.style.left)).toBeGreaterThanOrEqual(8)
    expect(parseFloat(menu.style.left) + 140).toBeLessThanOrEqual(382)
    expect(parseFloat(menu.style.top)).toBeGreaterThanOrEqual(344)
  })

  it('opens above a trigger near the bottom of the phone screen', () => {
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 844)
    const { trigger } = setup(new DOMRect(25, 780, 40, 44))
    fireEvent.click(trigger)
    const menu = screen.getByRole('menu')
    expect(parseFloat(menu.style.top)).toBeGreaterThanOrEqual(8)
    expect(parseFloat(menu.style.top) + 54).toBeLessThanOrEqual(780)
  })

  it('escapes clipping containers and permits touching the delete action', () => {
    const { container, trigger, onDelete } = setup()
    fireEvent.click(trigger)
    expect(container.contains(screen.getByRole('menu'))).toBe(false)
    const action = screen.getByRole('menuitem', { name: /删除/ })
    fireEvent.pointerDown(action, { pointerType: 'touch' })
    fireEvent.click(action)
    expect(onDelete).toHaveBeenCalledExactlyOnceWith()
    expect(screen.queryByRole('menu')).toBeNull()
  })

  it('keeps keyboard access and restores focus on Escape', () => {
    const { trigger } = setup()
    trigger.focus()
    fireEvent.click(trigger)
    expect(document.activeElement).toBe(screen.getByRole('menuitem'))
    expect(fireEvent.keyDown(document, { key: 'Escape' })).toBe(false)
    expect(screen.queryByRole('menu')).toBeNull()
    expect(document.activeElement).toBe(trigger)
  })

  it('closes on a second trigger tap, an outside touch, or page scrolling', () => {
    const { trigger } = setup()
    fireEvent.click(trigger)
    fireEvent.pointerDown(trigger, { pointerType: 'touch' })
    fireEvent.click(trigger)
    expect(screen.queryByRole('menu')).toBeNull()
    fireEvent.click(trigger)
    fireEvent.pointerDown(document.body, { pointerType: 'touch' })
    expect(screen.queryByRole('menu')).toBeNull()
    fireEvent.click(trigger)
    fireEvent.scroll(screen.getByRole('menu'))
    expect(screen.getByRole('menu')).toBeTruthy()
    fireEvent.scroll(window)
    expect(screen.queryByRole('menu')).toBeNull()
  })

  it('repositions after rotation using the menu width at the new viewport size', () => {
    vi.stubGlobal('innerWidth', 120)
    vi.stubGlobal('innerHeight', 844)
    const anchor = new DOMRect(72, 100, 40, 44)
    const { trigger } = setup(anchor)
    fireEvent.click(trigger)
    const menu = screen.getByRole('menu')
    expect(parseFloat(menu.style.left) + menu.getBoundingClientRect().width).toBeLessThanOrEqual(112)
    vi.stubGlobal('innerWidth', 390)
    anchor.x = 342
    fireEvent(window, new Event('resize'))
    expect(parseFloat(menu.style.left) + menu.getBoundingClientRect().width).toBeLessThanOrEqual(382)
  })

  it('removes the portalled menu when leaving the article', () => {
    const { trigger, unmount } = setup()
    fireEvent.click(trigger)
    unmount()
    expect(screen.queryByRole('menu')).toBeNull()
  })
})
