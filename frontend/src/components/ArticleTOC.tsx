import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { getArticleTOC } from '../api/client'
import type { ArticleTOCEntry } from '../api/client'
import UiIcon from './UiIcon'
import { createTOCScrollGesture } from '../util/tocScrollGesture'
import { ARTICLE_ANCHOR_RE } from '../util/articleAnchors'
import { jumpToArticleAnchor } from '../util/articleAnchorJump'
import { loadTOCCollapsed, saveTOCCollapsed } from '../util/tocCollapse'
import './ArticleTOC.css'

type Props = {
  articleId: number
  autoOpenOnScroll?: boolean
  // Cheap content fingerprint. The server invalidates the cached TOC whenever
  // the body changes, so a refetched body must re-derive instead of leaving
  // entries pointing at shifted anchors.
  contentRevision?: number
  // Controlled data. When provided the component renders exactly these entries
  // and never calls the derive endpoint: a public share page has no
  // authenticated request context, so a fetch there would be a 401 and would
  // spend the shared page limiter's budget for nothing.
  entries?: ArticleTOCEntry[]
  // Which box decides docking. The reader measures its own shell; a public
  // share page has no shell, so it measures the viewport instead.
  dockMeasure?: 'container' | 'viewport'
  // Where the "keep it collapsed" habit is stored. A share page has no article
  // id and lives on its own origin, so the caller supplies a share-scoped key.
  storageKey?: string
  // Panel id suffix, so a share-scoped panel never reuses the reader's id.
  domIdSuffix?: string
}

const MIN_ENTRIES = 3
const MAX_ENTRIES = 30
const MAX_TITLE_LENGTH = 60
// How long the panel stays out after the reader stops scrolling.
const IDLE_RETRACT_MS = 3200
// A pending derivation usually means another reader holds the lease. Give it
// up to 42 seconds between attempts in total, without polling indefinitely.
const PENDING_RETRY_DELAYS_MS = [6000, 12000, 24000] as const
// Where "the section you are reading" sits: a bit above the vertical middle.
const ACTIVE_OFFSET_RATIO = 0.38
// Our own jump scrolls too; a panel that reopens the instant it retracts would
// look broken, and popping back out under the reader's finger while they reach
// for the next entry is worse. Auto-open stays off until the jump's scroll has
// been quiet for this long.
const JUMP_SETTLE_MS = 180

// 720px of prose, a 192px index, a 16px gap and 32px outer padding.
const MIN_DOCK_WIDTH = 960

export type AnchorPosition = { id: string, top: number }

// Pure so the "current section" rule is testable without a layout engine: the
// last anchor whose top has already crossed the reading line.
export function pickActiveAnchor(positions: AnchorPosition[], viewportHeight: number, offsetRatio = ACTIVE_OFFSET_RATIO): string | null {
  if (positions.length === 0) return null
  const line = viewportHeight * offsetRatio
  let active: string | null = null
  for (const position of positions) {
    if (position.top <= line) active = position.id
  }
  return active
}

// The server already whitelists entries against its canonical anchor set; this
// is the client-side mirror, so a corrupted or hostile cache cannot paint a
// list of dead or non-anchor links.
export function sanitizeTOCEntries(entries: ArticleTOCEntry[] | undefined): ArticleTOCEntry[] {
  if (!Array.isArray(entries)) return []
  const seen = new Set<string>()
  const cleaned: ArticleTOCEntry[] = []
  for (const entry of entries) {
    if (!entry || typeof entry.anchor !== 'string' || typeof entry.title !== 'string') continue
    if (!ARTICLE_ANCHOR_RE.test(`#${entry.anchor}`)) continue
    const title = entry.title.trim()
    if (!title || seen.has(entry.anchor)) continue
    seen.add(entry.anchor)
    cleaned.push({
      anchor: entry.anchor,
      title: title.length > MAX_TITLE_LENGTH ? `${title.slice(0, MAX_TITLE_LENGTH - 1)}…` : title,
      level: entry.level === 2 ? 2 : 1,
    })
    if (cleaned.length >= MAX_ENTRIES) break
  }
  return cleaned
}

function readerScrollTop(): number {
  const top = document.scrollingElement?.scrollTop ?? window.scrollY ?? 0
  // Phones scroll the app shell instead of the document, so the activity
  // signal folds in the nested reader scroller.
  const shell = document.querySelector('.workspace-reader')
  return top + (shell instanceof HTMLElement ? shell.scrollTop : 0)
}

export default function ArticleTOC({
  articleId,
  autoOpenOnScroll = true,
  contentRevision = 0,
  entries: controlledEntries,
  dockMeasure = 'container',
  storageKey,
  domIdSuffix,
}: Props) {
  const controlled = controlledEntries !== undefined
  const collapseScope = storageKey ?? articleId
  const panelID = `article-toc-${domIdSuffix ?? articleId}`
  const [fetchedEntries, setEntries] = useState<ArticleTOCEntry[]>([])
  // Sanitized once per incoming array: recomputing during render would hand the
  // scroll effect a fresh identity on every state change and re-bind listeners.
  const givenEntries = useMemo(() => sanitizeTOCEntries(controlledEntries), [controlledEntries])
  const entries = controlled ? givenEntries : fetchedEntries
  const [collapsed, setCollapsed] = useState(() => loadTOCCollapsed(collapseScope))
  const [floatingOpen, setOpen] = useState(false)
  const [docked, setDocked] = useState(false)
  const open = docked ? !collapsed : floatingOpen
  const [activeAnchor, setActiveAnchor] = useState<string | null>(null)

  const panelRef = useRef<HTMLDivElement>(null)
  const stripRef = useRef<HTMLButtonElement>(null)
  const tapFallback = useRef<number | undefined>(undefined)
  const stripTouchStart = useRef<{ id: number; x: number; y: number } | null>(null)
  const openRef = useRef(false)
  const hoveringRef = useRef(false)
  const focusWithinRef = useRef(false)
  const idleTimerRef = useRef<number | undefined>(undefined)
  const jumpQuietRef = useRef(false)
  const settleTimerRef = useRef<number | undefined>(undefined)

  const available = entries.length >= MIN_ENTRIES
  const canAutoOpen = !docked && autoOpenOnScroll && !collapsed
  openRef.current = open

  // Derive-or-read, silently: a reader who never scrolls never sees a spinner,
  // and any failure simply means no TOC. Nothing user-visible depends on it.
  // Controlled callers skip this entirely — their entries come from elsewhere.
  useEffect(() => {
    if (controlled) return
    const controller = new AbortController()
    let retries = 0
    let retryTimer: number | undefined
    setEntries([])
    setOpen(false)
    setActiveAnchor(null)

    const load = async () => {
      if (controller.signal.aborted) return
      try {
        const response = await getArticleTOC(articleId, controller.signal)
        if (controller.signal.aborted) return
        if (response.state === 'ready') {
          setEntries(sanitizeTOCEntries(response.entries))
        } else if (response.state === 'pending' && retries < PENDING_RETRY_DELAYS_MS.length) {
          retryTimer = window.setTimeout(load, PENDING_RETRY_DELAYS_MS[retries++])
        }
      } catch {
        // Request failures are terminal for this reader view. This optional
        // rail stays hidden and must not retry a denied or failed request.
        if (!controller.signal.aborted) setEntries([])
      }
    }
    void load()
    return () => {
      window.clearTimeout(retryTimer)
      controller.abort()
    }
  }, [articleId, contentRevision, controlled])

  useEffect(() => {
    if (dockMeasure === 'viewport') {
      const resize = () => setDocked(window.innerWidth >= MIN_DOCK_WIDTH)
      resize()
      window.addEventListener('resize', resize)
      return () => window.removeEventListener('resize', resize)
    }
    const reader = panelRef.current?.closest('.workspace-reader')
    if (!reader || typeof ResizeObserver === 'undefined') return
    const resize = () => setDocked(reader.clientWidth >= MIN_DOCK_WIDTH)
    resize()
    const observer = new ResizeObserver(resize)
    observer.observe(reader)
    return () => observer.disconnect()
  }, [available, dockMeasure])

  useEffect(() => {
    if (!open) return
    const list = panelRef.current?.querySelector('.toc-rail-list')
    const item = list?.querySelector('[aria-current="location"]')
    if (!list || !item) return
    const bounds = list.getBoundingClientRect(), current = item.getBoundingClientRect()
    // Scroll only the list, never its enclosing document.
    if (current.top < bounds.top) list.scrollTop += current.top - bounds.top
    else if (current.bottom > bounds.bottom) list.scrollTop += current.bottom - bounds.bottom
  }, [activeAnchor, open])

  const retractLater = useCallback(() => {
    window.clearTimeout(idleTimerRef.current)
    if (!canAutoOpen) return
    idleTimerRef.current = window.setTimeout(() => {
      if (hoveringRef.current || focusWithinRef.current) return
      setOpen(false)
    }, IDLE_RETRACT_MS)
  }, [canAutoOpen])

  // Pop the panel out while the reader moves through the article. One
  // capture-phase listener also catches the phone shell's scroll container.
  useEffect(() => {
    if (!available) return
    let frame = 0
    let lastTop = readerScrollTop()
    const gesture = createTOCScrollGesture()
    const nodes = () => entries.flatMap(({ anchor }) => {
      const element = document.getElementById(anchor)
      return element ? [element] : []
    })
    const spy = (targets: HTMLElement[]) => setActiveAnchor(pickActiveAnchor(
      targets.map(node => ({ id: node.id, top: node.getBoundingClientRect().top })), window.innerHeight,
    ))
    spy(nodes())
    let lastPosition: number | undefined

    const onScroll = () => {
      if (frame) return
      frame = window.requestAnimationFrame(() => {
        frame = 0
        const top = readerScrollTop()
        if (top === lastTop) return
        lastTop = top
        if (jumpQuietRef.current) {
          // Our jump's smooth scroll is still moving. Re-arm the settle timer on
          // every event so the panel can only come back once the page is still.
          window.clearTimeout(settleTimerRef.current)
          settleTimerRef.current = window.setTimeout(() => { jumpQuietRef.current = false }, JUMP_SETTLE_MS)
          return
        }
        const targets = nodes()
        spy(targets)
        if (!canAutoOpen) return
        const body = targets[0]?.closest('.markdown-body')?.getBoundingClientRect()
        if (!body) return
        const range = body.height - window.innerHeight
        const position = Math.max(0, Math.min(range, -body.top))
        if (position !== lastPosition) {
          lastPosition = position
          if (gesture(performance.now(), position, range)) setOpen(true)
        }
        if (openRef.current || position > 0) retractLater()
      })
    }

    window.addEventListener('scroll', onScroll, { capture: true, passive: true })
    return () => {
      window.removeEventListener('scroll', onScroll, { capture: true })
      if (frame) window.cancelAnimationFrame(frame)
      window.clearTimeout(idleTimerRef.current)
    }
  }, [available, entries, canAutoOpen, retractLater])

  useEffect(() => () => {
    window.clearTimeout(settleTimerRef.current)
    window.clearTimeout(tapFallback.current)
    jumpQuietRef.current = false
    stripTouchStart.current = null
  }, [articleId])

  useEffect(() => {
    if (!open || docked) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') setOpen(false)
    }
    const onOutsideClick = (event: MouseEvent) => {
      const target = event.target
      if (target instanceof Node && !panelRef.current?.contains(target) && !stripRef.current?.contains(target)) {
        setOpen(false)
      }
    }
    window.addEventListener('keydown', onKeyDown)
    document.addEventListener('click', onOutsideClick, true)
    return () => {
      window.removeEventListener('keydown', onKeyDown)
      document.removeEventListener('click', onOutsideClick, true)
    }
  }, [open, docked])

  const toggleCollapsed = () => {
    const next = !collapsed
    setCollapsed(next)
    saveTOCCollapsed(collapseScope, next)
    if (next) {
      setOpen(false)
      window.clearTimeout(idleTimerRef.current)
    }
  }

  const jump = (entry: ArticleTOCEntry) => {
    setActiveAnchor(entry.anchor)
    // Claim the quiet window even if the anchor turns out to be missing: it also
    // covers the instant, motion-reduced jump that emits no scroll events.
    jumpQuietRef.current = true
    window.clearTimeout(settleTimerRef.current)
    settleTimerRef.current = window.setTimeout(() => { jumpQuietRef.current = false }, JUMP_SETTLE_MS)
    // A body edit can leave the panel ahead of the DOM: nothing to scroll to.
    if (!jumpToArticleAnchor(entry.anchor)) return
    setOpen(false)
  }

  const openFromStrip = () => {
    window.clearTimeout(tapFallback.current)
    if (docked) {
      saveTOCCollapsed(collapseScope, false)
      setCollapsed(false)
      return
    }
    window.clearTimeout(idleTimerRef.current)
    setOpen(true)
  }

  const keepOpen = () => {
    hoveringRef.current = true
    window.clearTimeout(idleTimerRef.current)
  }

  const releaseKeepOpen = () => {
    hoveringRef.current = false
    if (focusWithinRef.current) return
    retractLater()
  }

  const items = entries.map(entry => (
    <li key={entry.anchor}>
      <button
        type="button"
        className="toc-rail-item"
        data-level={entry.level}
        aria-current={activeAnchor === entry.anchor ? 'location' : undefined}
        title={entry.title}
        onClick={() => jump(entry)}
      >
        {entry.title}
      </button>
    </li>
  ))

  if (!available) return null

  return (
    <>
      <button
        ref={stripRef}
        type="button"
        className="toc-rail-strip"
        aria-label={open ? '收起文章目录' : '展开文章目录'}
        aria-expanded={open}
        aria-controls={panelID}
        onClick={openFromStrip}
        onPointerDown={(event) => {
          if (event.pointerType === 'touch' && event.isPrimary) {
            stripTouchStart.current = { id: event.pointerId, x: event.clientX, y: event.clientY }
          }
        }}
        onPointerCancel={() => { stripTouchStart.current = null }}
        onPointerUp={(event) => {
          const start = stripTouchStart.current
          stripTouchStart.current = null
          // WebKit sometimes omits click on the fixed right-edge control.
          // Recognize a tap here too, but leave vertical pans to the reader.
          if (start?.id === event.pointerId && Math.hypot(event.clientX - start.x, event.clientY - start.y) <= 8) {
            // Keep the strip underneath a synthesized click. Opening on
            // pointerup lets WebKit retarget that click to the close button.
            tapFallback.current = window.setTimeout(openFromStrip, 450)
          }
        }}
      >
        <UiIcon name="list" size={14} />
        <span className="toc-rail-strip-label" aria-hidden="true">目录</span>
      </button>

      <div
        ref={panelRef}
        id={panelID}
        className="toc-rail-panel"
        data-open={open}
        data-docked={docked}
        role="navigation"
        aria-label="文章目录"
        onMouseEnter={keepOpen}
        onMouseLeave={releaseKeepOpen}
        onFocus={() => { focusWithinRef.current = true }}
        onBlur={(event) => {
          if (panelRef.current?.contains(event.relatedTarget as Node | null)) return
          focusWithinRef.current = false
          retractLater()
        }}
      >
        <div className="toc-rail-header">
          <span className="toc-rail-title">目录</span>
          {autoOpenOnScroll || docked ? (
            <button
              type="button"
              className="toc-rail-pin"
              aria-pressed={collapsed}
              title={collapsed ? '恢复滚动时自动展开' : '本篇不再自动展开'}
              onClick={toggleCollapsed}
            >
              {collapsed ? '已收起' : '本篇一直收起'}
            </button>
          ) : (
            <span className="toc-rail-status">滚动自动展开已关闭</span>
          )}
          {!docked && <button
            type="button"
            className="toc-rail-pin"
            aria-label="关闭目录"
            onClick={() => setOpen(false)}
          >
            <UiIcon name="close" size={13} />
          </button>}
        </div>
        <ul className="toc-rail-list">{items}</ul>
      </div>
    </>
  )
}
