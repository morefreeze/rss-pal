import { useSearchHighlightPlugin } from './ArticleSearch'
import { useEffect, useId, useMemo, useRef } from 'react'
import ReactMarkdown from 'react-markdown'
import type { Components, ExtraProps } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { parseArticleAnchor } from '../util/articleAnchors'
import { clearArticleAnchorRoundTrip, startArticleAnchorRoundTrip } from '../util/articleAnchorRoundTrip'
import {
  ARTICLE_LINK_LABEL,
  focusArticleAnchor,
  prefersReducedMotion,
  restartArticleHighlight,
} from '../util/articleAnchorJump'

type Props = {
  source: string
  externalLinksNewTab?: boolean
}

const REMARK_PLUGINS = [remarkGfm]

type SummaryLinkProps = React.AnchorHTMLAttributes<HTMLAnchorElement> & ExtraProps & {
  externalLinksNewTab?: boolean
}

function isExternalHTTPLink(href?: string): boolean {
  if (!href) return false
  try {
    const target = new URL(href, window.location.href)
    return (target.protocol === 'http:' || target.protocol === 'https:')
      && target.origin !== window.location.origin
  } catch {
    return false
  }
}

function SummaryLink({ href, children, node: _node, onClick, onAuxClick, externalLinksNewTab, ...rest }: SummaryLinkProps) {
  const targetID = parseArticleAnchor(href)
  const reactID = useId().replace(/:/g, '')
  const sourceID = targetID ? `summary-article-source-${reactID}` : undefined
  const sourceRef = useRef<HTMLAnchorElement>(null)

  useEffect(() => {
    const source = sourceRef.current
    return () => {
      if (source) clearArticleAnchorRoundTrip(source)
    }
  }, [])

  const handleClick = (event: React.MouseEvent<HTMLAnchorElement>) => {
    onClick?.(event)
    if (event.defaultPrevented) return

    if (!targetID) return
    event.preventDefault()
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return

    const target = document.getElementById(targetID)
    if (!target) return

    target.scrollIntoView({
      behavior: prefersReducedMotion() ? 'auto' : 'smooth',
      block: 'center',
    })
    restartArticleHighlight(target)
    const source = sourceRef.current
    if (source) {
      startArticleAnchorRoundTrip(source, target, {
        onReturn: () => restartArticleHighlight(source),
      })
    }

    if (event.detail !== 0) return
    focusArticleAnchor(target)
  }

  const handleAuxClick = (event: React.MouseEvent<HTMLAnchorElement>) => {
    onAuxClick?.(event)
    if (!event.defaultPrevented && targetID) event.preventDefault()
  }

  const className = [rest.className, targetID ? 'summary-article-link' : ''].filter(Boolean).join(' ') || undefined
  const externalHTTPLink = externalLinksNewTab && isExternalHTTPLink(href)

  return (
    <a
      ref={sourceRef}
      id={sourceID}
      href={href}
      onClick={handleClick}
      onAuxClick={handleAuxClick}
      {...rest}
      className={className}
      target={externalHTTPLink ? '_blank' : rest.target}
      rel={externalHTTPLink ? 'noopener noreferrer' : rest.rel}
      aria-label={targetID ? ARTICLE_LINK_LABEL : rest['aria-label']}
      title={targetID ? ARTICLE_LINK_LABEL : rest.title}
    >
      {targetID ? (
        <>
          <span className="summary-article-link-label">跳转原文</span>
          <span className="summary-article-link-icon" aria-hidden="true">⌖</span>
        </>
      ) : children}
    </a>
  )
}

const COMPONENTS: Components = { a: SummaryLink }
const EXTERNAL_LINK_COMPONENTS: Components = {
  a: props => <SummaryLink {...props} externalLinksNewTab />,
}

export function normalizeSummaryMarkdown(source: string): string {
  return source.replace(/(^|\n)([ \t]*)[•▸]\s+/g, '$1$2- ')
}

export default function SummaryMarkdown({ source, externalLinksNewTab = false }: Props) {
  const searchPlugin = useSearchHighlightPlugin()
  const rehypePlugins = useMemo(() => [searchPlugin], [searchPlugin])
  const normalized = useMemo(() => normalizeSummaryMarkdown(source), [source])
  return (
    <ReactMarkdown
      remarkPlugins={REMARK_PLUGINS}
      rehypePlugins={rehypePlugins}
      components={externalLinksNewTab ? EXTERNAL_LINK_COMPONENTS : COMPONENTS}
    >
      {normalized}
    </ReactMarkdown>
  )
}
