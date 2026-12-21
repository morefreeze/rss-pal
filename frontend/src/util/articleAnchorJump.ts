// Jumping from summary text (and now the TOC) to a body anchor.
//
// The highlight uses a WeakMap + animationend race so re-following the same
// target restarts the pulse instead of queueing a second one, and so a target
// removed by navigation cannot leave a pending timer holding a detached node.
export const ARTICLE_HIGHLIGHT_TIMEOUT_MS = 7_100
export const ARTICLE_LINK_LABEL = '跳转原文'

const activeHighlights = new WeakMap<HTMLElement, () => void>()

export function prefersReducedMotion(): boolean {
  return typeof window !== 'undefined'
    && (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false)
}

export function restartArticleHighlight(target: HTMLElement) {
  activeHighlights.get(target)?.()
  target.classList.remove('article-anchor-highlight')
  // Restart the CSS animation when the reader follows the same link twice.
  void target.offsetWidth
  target.classList.add('article-anchor-highlight')

  let timeout: ReturnType<typeof window.setTimeout>
  const onAnimationEnd = (event: AnimationEvent) => {
    if (event.target === target) cleanup()
  }
  const cleanup = () => {
    if (activeHighlights.get(target) !== cleanup) return
    window.clearTimeout(timeout)
    target.removeEventListener('animationend', onAnimationEnd)
    target.classList.remove('article-anchor-highlight')
    activeHighlights.delete(target)
  }

  activeHighlights.set(target, cleanup)
  target.addEventListener('animationend', onAnimationEnd)
  timeout = window.setTimeout(cleanup, ARTICLE_HIGHLIGHT_TIMEOUT_MS)
}

export function isNativelyFocusable(target: HTMLElement): boolean {
  return target.matches([
    'a[href]',
    'area[href]',
    'button:not([disabled])',
    'input:not([disabled])',
    'select:not([disabled])',
    'textarea:not([disabled])',
    'iframe',
    '[contenteditable="true"]',
    '[tabindex]',
  ].join(','))
}

// Moves focus to the target for keyboard users without adding a tab stop.
export function focusArticleAnchor(target: HTMLElement) {
  const needsTemporaryTabIndex = !isNativelyFocusable(target)
  if (needsTemporaryTabIndex) target.setAttribute('tabindex', '-1')
  target.focus({ preventScroll: true })
  if (needsTemporaryTabIndex) target.removeAttribute('tabindex')
}

// Scrolls to an anchor and pulses it. Returns false when the anchor is not in
// the DOM, so callers can fall back (e.g. to the in-page `#hash` navigation).
export function jumpToArticleAnchor(anchorId: string, options: { focus?: boolean } = {}): boolean {
  const target = document.getElementById(anchorId)
  if (!target) return false
  target.scrollIntoView({
    behavior: prefersReducedMotion() ? 'auto' : 'smooth',
    block: 'center',
  })
  restartArticleHighlight(target)
  if (options.focus) focusArticleAnchor(target)
  return true
}
