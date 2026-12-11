import { useEffect, useState } from 'react'

export const TALL_VIEWPORT_MIN_HEIGHT = 760
const TALL_VIEWPORT_QUERY = `(min-height: ${TALL_VIEWPORT_MIN_HEIGHT}px)`

function compute(): boolean {
  if (typeof window === 'undefined') return false
  if (typeof window.matchMedia === 'function') {
    return window.matchMedia(TALL_VIEWPORT_QUERY).matches
  }
  return window.innerHeight >= TALL_VIEWPORT_MIN_HEIGHT
}

export function useTallViewport(): boolean {
  const [tall, setTall] = useState<boolean>(() => compute())

  useEffect(() => {
    if (typeof window === 'undefined') return
    if (typeof window.matchMedia === 'function') {
      const mq = window.matchMedia(TALL_VIEWPORT_QUERY)
      const update = () => setTall(mq.matches)
      update()
      if (typeof mq.addEventListener === 'function') {
        mq.addEventListener('change', update)
        return () => mq.removeEventListener('change', update)
      }
      mq.addListener?.(update)
      return () => mq.removeListener?.(update)
    }
    const onResize = () => setTall(window.innerHeight >= TALL_VIEWPORT_MIN_HEIGHT)
    onResize()
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  return tall
}
