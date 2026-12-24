import { useEffect, useMemo, useRef, useState } from 'react'
import ArticleTOC, { sanitizeTOCEntries } from './ArticleTOC'
import FeedbackModal from './FeedbackModal'
import { emitFunnel } from '../utils/funnel'
import MarkdownArticle from './MarkdownArticle'
import { parsePublicationDate } from '../utils/publicationDate'
import ReadingMeta from './ReadingMeta'
import SummaryMarkdown from './SummaryMarkdown'
import VideoEmbed from './VideoEmbed'
import { parseStoredEmbedURL } from './parseVideoPlaceholder'
import { authPath, parseAuthIntent, safePublicSourceURL } from '../utils/authIntent'
import ShareActions from './ShareActions'
import { isLennyPodcastEnclosure, playableMediaURL } from '../player/mediaURL'
import { articleHeadingOutline, type ArticleHeadingOutlineEntry } from '../util/articleAnchors'
import type { ArticleTOCEntry } from '../api/client'
import { prepareArticleMarkdown } from './MarkdownArticle'

export { safePublicSourceURL } from '../utils/authIntent'

export interface SharedArticleSnapshot {
  sharer_name?: string
  registration_allowed?: boolean
  title: string
  url: string
  feed_title?: string
  published_at?: string | null
  word_count?: number
  reading_minutes?: number
  summary_brief?: string
  summary_detailed?: string
  content: string
  media_url?: string
  media_type?: string
  media_duration_seconds?: number
  image_dimensions?: Record<string, [number, number]>
  snapshotted_at: string
  // Optional, server-side cached outline. Present only for articles whose
  // derivation was already paid for in the reader; never a promise that one
  // exists, and never a reason to call the derive endpoint from here.
  toc?: { entries?: ArticleTOCEntry[] } | null
}

type ArticleProps = {
  article: SharedArticleSnapshot
}

type Props = ArticleProps & {
  shareURL: string
  shareRef?: string
}

const MAIN_SITE_ORIGIN = 'https://rss.morefreeze.top'

// Below this the outline is not navigation, it is two stray links. Same floor
// the reader rail applies, kept local so the share page can fall back without
// depending on the component's internals.
const MIN_SHARE_TOC_ENTRIES = 3

// A frozen snapshot cannot be re-derived server-side, and many share links predate
// any cached outline, so the body's own headings are the dependable source. The
// server's cached entries win when they survive sanitizing and the floor, because
// they are the same curated chapter titles the in-app reader shows.
function shareOutline(article: SharedArticleSnapshot): ArticleTOCEntry[] {
  const cached = sanitizeTOCEntries(article.toc?.entries)
  if (cached.length >= MIN_SHARE_TOC_ENTRIES) return cached
  const derived: ArticleHeadingOutlineEntry[] = articleHeadingOutline(prepareArticleMarkdown(article.content ?? ''))
  return derived
}

function isSubscribableShareSource(article: SharedArticleSnapshot, sourceURL: string | null): boolean {
  if (!sourceURL) return false
  const feedTitle = article.feed_title?.trim()
  if (feedTitle === '⭐ 网摘' || feedTitle === '网摘') return false
  const hostname = new URL(sourceURL).hostname.toLowerCase().replace(/\.+$/, '')
  return hostname !== 'mp.weixin.qq.com' && !hostname.endsWith('.mp.weixin.qq.com')
}

function displaySharerName(name?: string | null): string | null {
  const trimmed = name?.trim()
  return !trimmed || trimmed.toLowerCase() === 'admin' ? null : trimmed
}

function formatDate(value?: string | null): string {
  return parsePublicationDate(value)?.toLocaleString('zh-CN') ?? ''
}

function formatDuration(seconds?: number): string {
  if (!seconds || seconds <= 0 || !Number.isFinite(seconds)) return '时长未知'
  const minutes = Math.floor(seconds / 60)
  const remainder = Math.floor(seconds % 60)
  return `${minutes}分${remainder.toString().padStart(2, '0')}秒`
}

function isNonPublicHostname(hostname: string): boolean {
  const host = hostname.toLowerCase().replace(/^\[|\]$/g, '').replace(/\.+$/, '')
  if (host === 'localhost' || host.endsWith('.localhost')) return true

  if (/^\d+\.\d+\.\d+\.\d+$/.test(host)) {
    const octets = host.split('.').map(Number)
    if (octets.some(octet => octet < 0 || octet > 255)) return true
    const [a, b, c] = octets
    return a === 0
      || a === 10
      || a === 127
      || (a === 100 && b >= 64 && b <= 127)
      || (a === 169 && b === 254)
      || (a === 172 && b >= 16 && b <= 31)
      || (a === 192 && b === 0)
      || (a === 192 && b === 88 && c === 99)
      || (a === 192 && b === 168)
      || (a === 198 && (b === 18 || b === 19))
      || (a === 198 && b === 51 && c === 100)
      || (a === 203 && b === 0 && c === 113)
      || a >= 224
  }

  if (host.includes(':')) {
    if (host === '::' || host === '::1' || host.startsWith('::ffff:')) return true
    const first = Number.parseInt(host.split(':', 1)[0] || '0', 16)
    return (first & 0xfe00) === 0xfc00
      || (first & 0xffc0) === 0xfe80
      || (first & 0xff00) === 0xff00
      || host.startsWith('2001:db8:')
  }

  return false
}

function parseSafePublicURL(rawURL?: string): { value: string; parsed: URL } | null {
  const value = rawURL?.trim()
  if (!value || value.startsWith('//')) return null
  let parsed: URL
  try {
    parsed = new URL(value)
  } catch {
    return null
  }
  if (!['http:', 'https:'].includes(parsed.protocol)) return null
  if (parsed.username || parsed.password) return null
  if (isNonPublicHostname(parsed.hostname)) return null
  return { value, parsed }
}

function normalizedDecodedPathname(pathname: string): string | null {
  let decoded = pathname
  for (let pass = 0; pass < 4; pass += 1) {
    let next: string
    try {
      next = decodeURIComponent(decoded)
    } catch {
      return null
    }
    if (next === decoded) break
    decoded = next
  }
  if (/%[0-9a-f]{2}/i.test(decoded)) return null

  const segments: string[] = []
  for (const segment of decoded.replace(/\\/g, '/').split('/')) {
    if (!segment || segment === '.') continue
    if (segment === '..') segments.pop()
    else segments.push(segment)
  }
  return `/${segments.join('/')}`
}

export function safePublicMediaURL(rawURL?: string): string | null {
  const safe = parseSafePublicURL(rawURL)
  if (!safe) return null
  const pathname = normalizedDecodedPathname(safe.parsed.pathname)
  if (!pathname || pathname.startsWith('/api/media/youtube/')) return null
  const parsed = safe.parsed
  return parsed.href
}

function normalizedVideoType(mediaType?: string): string {
  if (mediaType === 'youtube') return 'video/youtube'
  if (mediaType === 'bilibili') return 'video/bilibili'
  return mediaType ?? ''
}

function PublicMedia({ article, sourceURL }: ArticleProps & { sourceURL: string | null }) {
  if (!article.media_url) return null
  const mediaURL = safePublicMediaURL(article.media_url)
  const mediaType = normalizedVideoType(article.media_type)

  if (mediaURL && mediaType.startsWith('video/')) {
    const embed = parseStoredEmbedURL(mediaURL, mediaType)
    if (embed) return <div className="public-reader-media"><VideoEmbed {...embed} /></div>
  }

  if (mediaURL && mediaType.startsWith('audio/')) {
    const audioURL = isLennyPodcastEnclosure(mediaURL, sourceURL)
      ? MAIN_SITE_ORIGIN + playableMediaURL(mediaURL, sourceURL)
      : mediaURL
    return (
      <div className="public-reader-media card">
        <div className="public-reader-media-title">音频节目</div>
        <audio controls preload="none" src={audioURL} />
        <div className="text-muted text-sm">{formatDuration(article.media_duration_seconds)}</div>
      </div>
    )
  }

  return (
    <div className="public-reader-media-fallback card">
      {sourceURL
        ? <a href={sourceURL} target="_blank" rel="noopener noreferrer">前往原网站播放</a>
        : <span>前往原网站播放</span>}
    </div>
  )
}

export default function PublicArticleReader({ article, shareURL, shareRef }: Props) {
  const [feedbackOpen, setFeedbackOpen] = useState(false)
  const isShortShareHost = window.location.hostname.toLowerCase().replace(/\.+$/, '') === 'r.morefreeze.top'
  const reported = useRef(false)
  useEffect(() => {
    if (!reported.current && window.location.hostname === 'r.morefreeze.top') {
      reported.current = true
      emitFunnel('public_view', 'share')
    }
  }, [])
  const published = formatDate(article.published_at)
  const sourceURL = safePublicSourceURL(article.url)
  const subscribableSourceURL = isSubscribableShareSource(article, sourceURL) ? sourceURL : null
  const sharerName = displaySharerName(article.sharer_name)
  const tocEntries = useMemo(() => shareOutline(article), [article])
  const primaryIntent = {
    ...parseAuthIntent(subscribableSourceURL ? `?intent=subscribe&source=${encodeURIComponent(subscribableSourceURL)}` : '?intent=use'),
    shareRef,
  }
  const useIntent = { kind: 'use', returnTo: '/articles', shareRef } as const
  const registerURL = MAIN_SITE_ORIGIN + authPath('register', primaryIntent)
  const useURL = MAIN_SITE_ORIGIN + authPath('register', useIntent)
  const loginURL = MAIN_SITE_ORIGIN + authPath('login', primaryIntent)
  return (
    <main className="public-reader">
      <header className="public-reader-brand">
        <div className="public-reader-brand-left">
          <a href={MAIN_SITE_ORIGIN} className="public-reader-brand-link">RSS Pal</a>
          <span className="text-muted">· 分享文章</span>
        </div>
        <div className="public-reader-brand-actions">
          <a className="public-reader-brand-secondary" href={`${MAIN_SITE_ORIGIN}/packs`} onClick={() => emitFunnel('cta_click', 'share')}>精选源合集</a>
          <a className="public-reader-brand-cta" href={registerURL} onClick={() => emitFunnel('cta_click', 'share')}>
            {primaryIntent.kind === 'subscribe' ? '免费订阅此源' : '免费使用'}
          </a>
        </div>
      </header>

      <section className="card public-reader-share" aria-label="分享文章">
        <ShareActions key={shareURL} title={article.title} summaryBrief={article.summary_brief}
          summaryDetailed={article.summary_detailed} content={article.content} shareURL={shareURL} />
      </section>

      <article>
        <section className="card public-reader-heading">
          {sharerName && <p className="text-muted text-sm" style={{ margin: '0 0 10px', overflowWrap: 'anywhere' }}>来自 {sharerName} 的分享</p>}
          <h1>{article.title}</h1>
          <div className="public-reader-meta text-muted text-sm">
            {article.feed_title && <span>{article.feed_title}</span>}
            {published && <time dateTime={article.published_at ?? undefined}>{published}</time>}
            <ReadingMeta wordCount={article.word_count} readingMinutes={article.reading_minutes} mediaType={article.media_type} mediaDurationSeconds={article.media_duration_seconds} />
          </div>
        </section>

        {(article.summary_brief || article.summary_detailed) && (
          <section className="card public-reader-summary">
            <h2>AI 总结</h2>
            <div className="markdown-body">
              {article.summary_brief && <SummaryMarkdown source={article.summary_brief} externalLinksNewTab />}
              {article.summary_brief && article.summary_detailed && <hr />}
              {article.summary_detailed && <SummaryMarkdown source={article.summary_detailed} externalLinksNewTab />}
            </div>
          </section>
        )}

        <aside className="card public-reader-conversion" aria-label="用 RSS Pal 阅读">
          <h2>喜欢这种先看中文要点、再读原文的阅读方式？</h2>
          <p>{primaryIntent.kind === 'subscribe'
            ? '用 RSS Pal 订阅你关注的博客和网站，自动抓取全文并提炼中文要点。'
            : '用 RSS Pal 收藏长文、订阅你关注的博客和网站，自动抓取全文并提炼中文要点。'}</p>
          <div className="public-reader-conversion-links">
            <a className="public-reader-primary-cta" href={registerURL} onClick={() => emitFunnel('cta_click', 'share')}>
              {primaryIntent.kind === 'subscribe' ? '免费订阅此来源' : '免费使用 RSS Pal'}
            </a>
            <a href={`${MAIN_SITE_ORIGIN}/packs`} onClick={() => emitFunnel('cta_click', 'share')}>先逛 6 组精选合集（含 OPML）</a>
            {primaryIntent.kind === 'subscribe' && <a href={useURL} onClick={() => emitFunnel('cta_click', 'share')}>免费使用 RSS Pal</a>}
            <a href={loginURL}>已有账号？登录</a>
          </div>
        </aside>

        <div className="public-reader-doc">
          {article.content && (
            <section className="card public-reader-content">
              <MarkdownArticle source={article.content} originalUrl={article.url} imageDimensions={article.image_dimensions} readOnly />
            </section>
          )}
          {/* Direct child of the grid wrapper: the dock rules only match the
              panel itself, never a nested one. */}
          <ArticleTOC
            articleId={0}
            entries={tocEntries}
            dockMeasure="viewport"
            storageKey={`share:${shareURL}`}
            domIdSuffix="share"
            autoOpenOnScroll
          />
        </div>

        <PublicMedia article={article} sourceURL={sourceURL} />

        <section className="card public-reader-actions">
          {sourceURL
            ? (
              <a className="public-reader-primary-cta" href={sourceURL} target="_blank" rel="noopener noreferrer">
                阅读原文
              </a>
            )
            : <span className="text-muted">原文链接不可用</span>}
        </section>
      </article>

      <footer className="public-reader-footer">
        {isShortShareHost ? <a href={`${MAIN_SITE_ORIGIN}/?feedback=1`}>意见反馈</a> : <button type="button" className="btn-ghost" onClick={() => setFeedbackOpen(true)}>意见反馈</button>}
        <span className="text-muted">由 RSS Pal 提供</span>
        <div className="public-reader-ctas">
          <a href={useURL} onClick={() => emitFunnel('cta_click', 'share')}>使用 RSS Pal</a>
          {primaryIntent.kind === 'subscribe' && <a href={registerURL} onClick={() => emitFunnel('cta_click', 'share')}>订阅原始来源</a>}
        </div>
      </footer>
      {!isShortShareHost && <FeedbackModal open={feedbackOpen} onClose={() => setFeedbackOpen(false)} anonymous />}
    </main>
  )
}
