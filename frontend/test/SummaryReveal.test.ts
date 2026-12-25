import { describe, expect, it, vi } from 'vitest'
import { SummaryReveal, startSummaryWaiting } from '../src/utils/summaryReveal'

function display() {
  let now = 0
  let frame: FrameRequestCallback | undefined
  let immediate = false
  const reveal = new SummaryReveal({ now: () => now, request: callback => { frame = callback; return 1 }, cancel: () => { frame = undefined }, immediate: () => immediate })
  const tick = (elapsed: number) => { now += elapsed; const callback = frame; frame = undefined; callback?.(now) }
  return { reveal, tick, reduced: () => { immediate = true; reveal.updateMotion() } }
}

describe('summary reveal', () => {
  it('emits the first grapheme immediately and paces a burst', () => {
    const { reveal, tick } = display()
    const burst = '中文，接着阅读👨‍👩‍👧‍👦。'.repeat(40)
    reveal.push(burst)
    expect(reveal.getSnapshot().text).toBe('中')
    tick(50)
    expect(reveal.getSnapshot().text.length).toBeGreaterThan(1)
    expect(reveal.getSnapshot().text.length).toBeLessThan(burst.length)
    reveal.finish(burst)
    for (let i = 0; i < 200; i++) tick(17)
    expect(reveal.getSnapshot()).toEqual({ text: burst, finished: true })
  })

  it('joins a split surrogate, modifier, and ZWJ before publishing it', () => {
    const { reveal, tick } = display()
    reveal.push('\ud83d')
    expect(reveal.getSnapshot().text).toBe('')
    reveal.push('\udc69')
    reveal.push('🏽\u200d')
    tick(17)
    expect(reveal.getSnapshot().text).toBe('')
    reveal.push('💻完')
    expect(reveal.getSnapshot().text).toBe('👩🏽‍💻')
    reveal.finish('👩🏽‍💻完')
    tick(50)
    expect(reveal.getSnapshot().text).toBe('👩🏽‍💻完')
  })

  it('drains immediately when motion stops and never reveals after discard', () => {
    const { reveal, tick, reduced } = display()
    reveal.push('一二三四五六')
    reduced()
    expect(reveal.getSnapshot().text).toBe('一二三四五六')
    reveal.discard()
    reveal.push('不应显示')
    tick(1000)
    expect(reveal.getSnapshot().text).toBe('')
  })

  it('does not leave an isolated grapheme waiting on an indefinitely idle provider', () => {
    const { reveal, tick } = display()
    reveal.push('你')
    expect(reveal.getSnapshot().text).toBe('你')
    reveal.push('好')
    tick(75)
    expect(reveal.getSnapshot().text).toBe('你好')
  })
})

describe('summary waiting text', () => {
  it('delays, rotates without repeats, and clears timers on handoff or abort', () => {
    vi.useFakeTimers()
    try {
      const publish = vi.fn()
      const stop = startSummaryWaiting(publish, () => 0)
      vi.advanceTimersByTime(349)
      expect(publish).not.toHaveBeenCalled()
      vi.advanceTimersByTime(1)
      const first = publish.mock.lastCall?.[0]
      expect(first).toBeTruthy()
      vi.advanceTimersByTime(2200)
      expect(publish.mock.lastCall?.[0]).not.toBe(first)
      stop()
      vi.advanceTimersByTime(15000)
      expect(publish).toHaveBeenCalledTimes(2)
      const instantlyDone = vi.fn()
      startSummaryWaiting(instantlyDone)()
      vi.advanceTimersByTime(500)
      expect(instantlyDone).not.toHaveBeenCalled()
    } finally { vi.useRealTimers() }
  })
})
