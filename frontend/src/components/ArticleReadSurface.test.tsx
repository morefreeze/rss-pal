import { act, fireEvent, render, screen } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ArticleReaderLink from './ArticleReaderLink'
import ArticleReadSurface from './ArticleReadSurface'

const finger = { identifier: 1, clientX: 30, clientY: 40 }
const start = (target: Element) => fireEvent.touchStart(target, { touches: [finger], changedTouches: [finger] })
const end = (target: Element) => fireEvent.touchEnd(target, { touches: [], changedTouches: [finger] })
const click = (target: Element) => fireEvent.click(target, { detail: 1, clientX: 30, clientY: 40 })
const wait = (ms: number) => act(() => vi.advanceTimersByTime(ms))

function setup(removeReadRow = false) {
  const markRead = vi.fn()
  const open = vi.fn()
  function List() {
    const [read, setRead] = useState(false)
    return (
      <div data-testid="article-list">
        {(!read || !removeReadRow) && (
          <ArticleReadSurface disabled={read} onMarkRead={direction => { markRead(direction); setRead(true) }}>
            <ArticleReaderLink href="#article-a" onOpen={() => open('A')}>A</ArticleReaderLink>
          </ArticleReadSurface>
        )}
        <ArticleReadSurface onMarkRead={markRead}>
          <div onClick={() => open('B')}>
            <ArticleReaderLink href="#article-b" onOpen={() => open('B')}>B</ArticleReaderLink>
          </div>
        </ArticleReadSurface>
      </div>
    )
  }
  render(<List />)
  return { markRead, open, a: screen.getByRole('link', { name: 'A' }), b: screen.getByRole('link', { name: 'B' }) }
}

describe('article read touch gestures', () => {
  beforeEach(() => vi.useFakeTimers())
  afterEach(() => {
    act(() => vi.runOnlyPendingTimers())
    vi.useRealTimers()
  })

  it('blocks a delayed click on the same link after a long hold and read-state rerender', () => {
    const { a, markRead, open } = setup()
    start(a)
    wait(550)
    expect(markRead).toHaveBeenCalledExactlyOnceWith('single')
    wait(1500)
    end(a)
    wait(600)
    expect(click(a)).toBe(false)
    expect(open).not.toHaveBeenCalled()
  })

  it.each(['link', 'row body'] as const)('blocks a delayed retargeted click on the shifted sibling %s after the original row unmounts', target => {
    const { a, b, markRead, open } = setup(true)
    start(a)
    wait(550)
    expect(markRead).toHaveBeenCalledExactlyOnceWith('single')
    expect(a.isConnected).toBe(false)
    wait(1500)
    end(screen.getByTestId('article-list'))
    wait(600)
    expect(click(target === 'link' ? b : b.parentElement!)).toBe(false)
    expect(open).not.toHaveBeenCalled()
  })

  it('blocks a trailing click even when the detached touch target cannot deliver touchend to the document', () => {
    const { a, b, open } = setup(true)
    start(a)
    wait(2050)
    expect(a.isConnected).toBe(false)
    end(a)
    wait(600)
    expect(click(b)).toBe(false)
    expect(open).not.toHaveBeenCalled()
    start(b)
    end(b)
  })

  it('opens immediately on a new short tap, even without a trailing click from the previous hold', () => {
    const { a, b, markRead, open } = setup(true)
    start(a)
    wait(550)
    end(a)
    start(b)
    end(b)
    click(b)
    expect(markRead).toHaveBeenCalledExactlyOnceWith('single')
    expect(open).toHaveBeenCalledExactlyOnceWith('B')
  })

  it.each(['scroll', 'touchcancel', 'pointercancel'] as const)('cancels the timer on %s and leaves the next tap alone', action => {
    const { a, b, markRead, open } = setup()
    start(a)
    wait(200)
    if (action === 'scroll') {
      fireEvent.touchMove(a, { touches: [{ ...finger, clientY: 80 }] })
      end(a)
    } else if (action === 'touchcancel') {
      fireEvent.touchCancel(a, { touches: [], changedTouches: [finger] })
    } else {
      fireEvent.pointerCancel(a, { pointerType: 'touch' })
    }
    wait(550)
    start(b)
    end(b)
    click(b)
    expect(markRead).not.toHaveBeenCalled()
    expect(open).toHaveBeenCalledExactlyOnceWith('B')
  })

  it('does not block keyboard link activation during the trailing click window', () => {
    const { a, b, open } = setup(true)
    start(a)
    wait(550)
    end(b)
    fireEvent.click(b, { detail: 0 })
    expect(open).toHaveBeenCalledExactlyOnceWith('B')
  })

  it('still blocks a trailing click when the browser cancels the touch after marking read', () => {
    const { a, b, open } = setup(true)
    start(a)
    wait(550)
    fireEvent.touchCancel(b, { touches: [], changedTouches: [finger] })
    wait(600)
    expect(click(b)).toBe(false)
    expect(open).not.toHaveBeenCalled()
    wait(301)
    click(b)
    expect(open).toHaveBeenCalledExactlyOnceWith('B')
  })
})
