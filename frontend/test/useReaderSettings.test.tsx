import { act, renderHook } from '@testing-library/react'
import { beforeEach, expect, it } from 'vitest'
import { useReaderSettings } from '../src/hooks/useReaderSettings'

const key = 'rsspal:reader-settings'

beforeEach(() => localStorage.clear())

it('defaults to auto-opening the TOC for both fresh and legacy settings', () => {
  const fresh = renderHook(useReaderSettings)
  expect(fresh.result.current.tocAutoOpenOnScroll).toBe(true)
  fresh.unmount()
  localStorage.setItem(key, JSON.stringify({ fontSize: 20, codeWrap: true }))
  const legacy = renderHook(useReaderSettings)
  expect(legacy.result.current.tocAutoOpenOnScroll).toBe(true)
  expect(legacy.result.current).toMatchObject({ fontSize: 20, codeWrap: true })
})

it('persists an explicit choice without changing the other reading preferences', () => {
  const first = renderHook(useReaderSettings)
  act(() => first.result.current.setFontSize(18))
  act(() => first.result.current.setTOCAutoOpenOnScroll(false))
  first.unmount()
  const next = renderHook(useReaderSettings)
  expect(next.result.current).toMatchObject({ tocAutoOpenOnScroll: false, fontSize: 18 })
  act(() => next.result.current.setTOCAutoOpenOnScroll(true))
  expect(JSON.parse(localStorage.getItem(key)!)).toMatchObject({ tocAutoOpenOnScroll: true, fontSize: 18 })
})
