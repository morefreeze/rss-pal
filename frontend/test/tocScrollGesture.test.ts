import { describe, expect, it } from 'vitest'
import { createTOCScrollGesture } from '../src/util/tocScrollGesture'

describe('TOC reading gesture', () => {
  it.each([
    ['short article', 1100, 950, 3210, false],
    ['exact duration', 3000, 1100, 3000, false],
    ['exact range', 3000, 900, 3210, false],
    ['just below absolute travel', 1300, 479, 3210, false],
    ['sustained, wide reading', 3000, 1100, 3210, true],
  ] as const)('%s', (_, height, span, duration, expected) => {
    const sample = createTOCScrollGesture()
    let opened = false
    for (let i = 0; i <= 20; i++) opened ||= sample(i * duration / 20, i * span / 20, height)
    expect(opened).toBe(expected)
  })

  it('neither idle gaps nor oscillation accumulate range', () => {
    const sample = createTOCScrollGesture()
    expect(sample(0, 0, 3000)).toBe(false)
    for (let i = 0; i < 30; i++) expect(sample(10000 + i * 200, 1800 + i % 2 * 400, 3000)).toBe(false)
  })
})
