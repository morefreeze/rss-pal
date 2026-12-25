/// <reference lib="es2022.intl" />

export type RevealSnapshot = { text: string; finished: boolean }
type RevealClock = {
  now: () => number
  request: (callback: FrameRequestCallback) => number
  cancel: (id: number) => void
  immediate: () => boolean
}

const segmenter = typeof Intl.Segmenter === 'function' ? new Intl.Segmenter('zh', { granularity: 'grapheme' }) : null
const browserClock: RevealClock = {
  now: () => performance.now(),
  request: callback => window.requestAnimationFrame(callback),
  cancel: id => window.cancelAnimationFrame(id),
  immediate: () => document.hidden || !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches || !segmenter,
}

export class SummaryReveal {
  private snapshot: RevealSnapshot = { text: '', finished: false }
  private queued = ''
  private final: string | undefined
  private frame: number | undefined
  private lastFrame = 0
  private credit = 0
  private discarded = false
  private listeners = new Set<() => void>()

  constructor(private clock = browserClock) {}

  getSnapshot = () => this.snapshot
  getReceived = () => this.snapshot.text + this.queued
  whenFinished() {
    if (this.snapshot.finished || this.discarded) return Promise.resolve()
    return new Promise<void>(resolve => {
      const off = this.subscribe(() => {
        if (this.snapshot.finished || this.discarded) { off(); resolve() }
      })
    })
  }
  subscribe = (fn: () => void) => {
    this.listeners.add(fn)
    return () => { this.listeners.delete(fn) }
  }

  private publish(text: string, finished = false) {
    if (text === this.snapshot.text && finished === this.snapshot.finished) return
    this.snapshot = { text, finished }
    this.listeners.forEach(fn => fn())
  }

  push(text: string) {
    if (this.discarded || this.final !== undefined || !text) return
    this.queued += text
    if (this.clock.immediate()) {
      this.updateMotion()
      return
    }
    if (!this.snapshot.text.trim()) this.reveal(1, true)
    this.schedule()
  }

  // Keep a trailing emoji/ZWJ open for the next provider chunk. A lone normal
  // character is safe to show immediately; later combining marks join it in
  // the same text node, never as a standalone glyph.
  private available(first: boolean) {
    const safe = this.final === undefined ? this.queued.replace(/[\uD800-\uDBFF]$/, '') : this.queued
    const parts = segmenter ? Array.from(segmenter.segment(safe), part => part.segment) : Array.from(safe)
    if (this.final === undefined && parts.length && /[\p{Extended_Pictographic}\p{Regional_Indicator}\u200d#*0-9]/u.test(parts[parts.length - 1])) {
      // A joined emoji still needs a boundary: another ZWJ can arrive later.
      parts.pop()
    }
    return first && !this.snapshot.text.trim() ? parts.slice(0, Math.max(0, parts.findIndex(part => !!part.trim()) + 1)) : parts
  }

  private reveal(count: number, first = false) {
    const parts = this.available(first)
    const joinsPrior = !first && this.snapshot.text && /^[\p{M}\u200d]/u.test(parts[0] ?? '')
    const take = first ? parts.length : count + (joinsPrior ? 1 : 0)
    const text = parts.slice(0, take).join('')
    this.queued = this.queued.slice(text.length)
    const finished = this.final !== undefined && !this.queued
    this.publish(finished ? this.final! : this.snapshot.text + text, finished)
  }

  private schedule() {
    if (this.frame !== undefined || !this.available(false).length) return
    this.lastFrame = this.clock.now()
    this.frame = this.clock.request(this.step)
  }

  private step = (now: number) => {
    this.frame = undefined
    const elapsed = Math.max(0, Math.min(100, now - this.lastFrame))
    this.lastFrame = now
    // Stay close to a few hundred milliseconds of backlog, without turning
    // typical provider chunks into an all-at-once repaint.
    this.credit += elapsed * Math.max(0.042, this.queued.length / 530)
    const count = Math.floor(this.credit)
    if (count) {
      this.credit -= count
      this.reveal(count)
    }
    if (this.available(false).length) this.frame = this.clock.request(this.step)
    else this.credit = 0
  }

  finish(text: string) {
    if (this.discarded) return
    this.final = text
    if (text.startsWith(this.snapshot.text)) this.queued = text.slice(this.snapshot.text.length)
    else this.queued = ''
    if (!this.queued || this.clock.immediate()) this.updateMotion(true)
    else this.schedule()
  }

  updateMotion(force = false) {
    if (!force && !this.clock.immediate()) return
    if (this.frame !== undefined) this.clock.cancel(this.frame)
    this.frame = undefined
    if (this.final !== undefined) {
      this.queued = ''
      this.publish(this.final, true)
    } else this.reveal(Number.MAX_SAFE_INTEGER)
  }

  discard() {
    this.discarded = true
    if (this.frame !== undefined) this.clock.cancel(this.frame)
    this.frame = undefined
    this.queued = ''
    this.publish('', true)
  }
}

const waitingPhrases = ['翻翻原文', '理一理脉络', '捡起关键线索', '顺一下逻辑', '拎出核心观点', '通读上下文', '梳理要点中', '拆解结构中']

export function startSummaryWaiting(publish: (phrase: string) => void, random = Math.random): () => void {
  let prior = -1
  const next = () => {
    let index = Math.floor(random() * (waitingPhrases.length - (prior < 0 ? 0 : 1)))
    if (prior >= 0 && index >= prior) index++
    prior = index
    publish(waitingPhrases[index])
    timer = window.setTimeout(next, 2200 + random() * 600)
  }
  let timer = window.setTimeout(next, 350)
  return () => window.clearTimeout(timer)
}
