import { flattenImageAltBlankLines } from './imageAlt'

export const ARTICLE_ANCHOR_RE = /^#article-section-(?:00[1-9]|0[1-9][0-9]|[1-9][0-9]{2,})$/

const ARTICLE_ANCHOR_PREFIX = 'article-section-'
const ATX_HEADING_RE = /^ {0,3}#{1,6}(?:\s|$)/
const LIST_ITEM_RE = /^\s*(?:[*+-]|[0-9]+[.)])\s+/
const BLOCKQUOTE_RE = /^ {0,3}>\s?/
const IMAGE_RE = /!\[[^\]]*\]\([^)]+\)/g
const LINK_RE = /\[([^\]]*)\]\([^)]+\)/g

export type ArticleAnchorKind = 'paragraph' | 'heading' | 'blockquote' | 'list'
export type ArticleAnchor = { id: string, kind: ArticleAnchorKind, line: number }

export type ArticleHeadingOutlineEntry = { anchor: string, title: string, level: 1 | 2 }

const MIN_OUTLINE_ENTRIES = 3
const MAX_OUTLINE_ENTRIES = 30
const MAX_OUTLINE_TITLE_LENGTH = 60
const ATX_HEADING_PARTS_RE = /^ {0,3}(#{1,6})(?:[ \t]+([\s\S]*))?$/
const HEADING_CLOSING_SEQUENCE_RE = /[ \t]+#+[ \t]*$/

type ArticleAnchorLine = { text: string, ending: string }
type ArticleBlockKind = ArticleAnchorKind | 'none'

export function parseArticleAnchor(href: string | undefined): string | null {
  return href && ARTICLE_ANCHOR_RE.test(href) ? href.slice(1) : null
}

// Canonical, idempotent normalization shared in behavior with the backend
// prompt annotator. Callers render and scan this form without mutating the
// stored author Markdown.
export function normalizeArticleAnchorSource(source: string): string {
  return flattenImageAltBlankLines(source)
}

function articleAnchorID(index: number): string {
  return `${ARTICLE_ANCHOR_PREFIX}${index.toString().padStart(3, '0')}`
}

function splitLines(source: string): ArticleAnchorLine[] {
  if (!source) return []
  const lines: ArticleAnchorLine[] = []
  let start = 0
  while (start < source.length) {
    const end = source.indexOf('\n', start)
    if (end < 0) {
      lines.push({ text: source.slice(start), ending: '' })
      break
    }
    const text = source.slice(start, end)
    lines.push(text.endsWith('\r') ? { text: text.slice(0, -1), ending: '\r\n' } : { text, ending: '\n' })
    start = end + 1
  }
  return lines
}

function fenceStart(line: string): { char: string, length: number } | null {
  const trimmed = line.replace(/^ +/, '')
  if (trimmed.length < 3 || (trimmed[0] !== '`' && trimmed[0] !== '~')) return null
  const char = trimmed[0]
  let length = 0
  while (trimmed[length] === char) length++
  return length >= 3 ? { char, length } : null
}

function isFence(line: string, char: string, minimumLength: number): boolean {
  const trimmed = line.replace(/^ +/, '')
  if (trimmed.length < minimumLength || trimmed[0] !== char) return false
  let length = 0
  while (trimmed[length] === char) length++
  return length >= minimumLength && trimmed.slice(length).trim() === ''
}

function isTopLevelIndentedCode(line: string): boolean {
  return /^ {4}|^\t/.test(line)
}

function lineKind(line: string, active: ArticleBlockKind): { kind: ArticleBlockKind, start: boolean } {
  if (ATX_HEADING_RE.test(line)) return { kind: 'heading', start: true }
  if (LIST_ITEM_RE.test(line)) return { kind: 'list', start: true }
  if (BLOCKQUOTE_RE.test(line)) return { kind: 'blockquote', start: active !== 'blockquote' }
  if (active === 'list' && (/^ /.test(line) || /^\t/.test(line))) return { kind: 'list', start: false }
  return { kind: 'paragraph', start: active !== 'paragraph' }
}

function isThematicBreak(line: string): boolean {
  const trimmed = line.trim()
  if (trimmed.length < 3 || !['-', '*', '_'].includes(trimmed[0])) return false
  const char = trimmed[0]
  let count = 0
  for (const candidate of trimmed) {
    if (candidate === char) count++
    else if (candidate !== ' ' && candidate !== '\t') return false
  }
  return count >= 3
}

function isImageOnly(line: string, kind: ArticleBlockKind): boolean {
  let text = line
  if (kind === 'heading') text = text.trim().replace(/^#+/, '').trim()
  else if (kind === 'list') text = text.replace(LIST_ITEM_RE, '')
  else if (kind === 'blockquote') text = text.replace(BLOCKQUOTE_RE, '')
  return text.replace(IMAGE_RE, '').replace(LINK_RE, '$1').trim() === ''
}

function paragraphHasMeaningfulContinuation(lines: ArticleAnchorLine[], start: number): boolean {
  for (let i = start + 1; i < lines.length; i++) {
    const line = lines[i]
    if (line.text.trim() === '' || isThematicBreak(line.text) || fenceStart(line.text) || isTopLevelIndentedCode(line.text)) return false
    if (lineKind(line.text, 'paragraph').kind !== 'paragraph') return false
    if (!isImageOnly(line.text, 'paragraph')) return true
  }
  return false
}

function listHasContinuation(lines: ArticleAnchorLine[], blankLine: number): boolean {
  for (let i = blankLine + 1; i < lines.length; i++) {
    const text = lines[i].text
    if (text.trim() === '') continue
    return /^ /.test(text) || /^\t/.test(text)
  }
  return false
}

function nextActiveBlock(kind: ArticleBlockKind, imageOnly: boolean, active: ArticleBlockKind): ArticleBlockKind {
  return imageOnly && kind === 'blockquote' && active !== 'blockquote' ? 'none' : kind
}

// Returns out-of-band source positions. It deliberately never mutates author
// Markdown: ReactMarkdown's remark plugin applies these records to AST blocks.
export function findArticleAnchors(source: string): ArticleAnchor[] {
  const lines = splitLines(normalizeArticleAnchorSource(source))
  const anchors: ArticleAnchor[] = []
  let active: ArticleBlockKind = 'none'
  let fence: { char: string, length: number } | null = null

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]
    if (fence) {
      if (isFence(line.text, fence.char, fence.length)) fence = null
      continue
    }
    const openedFence = fenceStart(line.text)
    if (openedFence) {
      active = 'none'
      fence = openedFence
      continue
    }
    if (line.text.trim() === '' || isThematicBreak(line.text)) {
      active = active === 'list' && listHasContinuation(lines, i) ? 'list' : 'none'
      continue
    }
    if (isTopLevelIndentedCode(line.text) && !(active === 'list' && LIST_ITEM_RE.test(line.text))) {
      active = 'none'
      continue
    }

    const { kind, start } = lineKind(line.text, active)
    let imageOnly = isImageOnly(line.text, kind)
    if (imageOnly && kind === 'paragraph' && active !== 'paragraph' && paragraphHasMeaningfulContinuation(lines, i)) imageOnly = false
    if (start && !imageOnly && kind !== 'none') anchors.push({ id: articleAnchorID(anchors.length + 1), kind, line: i + 1 })
    active = nextActiveBlock(kind, imageOnly, active)
  }
  return anchors
}

// Kept as the cleanup-pipeline API: body markdown must remain byte-for-byte
// author content; IDs are assigned out-of-band by createArticleAnchorRemarkPlugin.
export function annotateArticleMarkdown(source: string): string {
  return source
}

const NAMED_ENTITIES: Record<string, string> = {
  amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ',
}

function decodeEntities(text: string): string {
  return text.replace(/&(#x?[0-9a-fA-F]+|[a-zA-Z]+);/g, (match, body: string) => {
    if (body.startsWith('#x') || body.startsWith('#X')) {
      const code = Number.parseInt(body.slice(2), 16)
      return Number.isFinite(code) ? String.fromCodePoint(code) : match
    }
    if (body.startsWith('#')) {
      const code = Number.parseInt(body.slice(1), 10)
      return Number.isFinite(code) ? String.fromCodePoint(code) : match
    }
    return NAMED_ENTITIES[body.toLowerCase()] ?? match
  })
}

// Reduce a heading line to the plain label a navigation list can show. This is
// deliberately shallow: it unwraps links (including the empty-label form used by
// source tables of contents, `## [](https://...#anchor "标题")中文标题`), images,
// code and emphasis, and never touches the stored Markdown.
function plainHeadingTitle(raw: string): string {
  let text = raw.replace(HEADING_CLOSING_SEQUENCE_RE, '')
  text = text.replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
  text = text.replace(/!\[([^\]]*)\]\[[^\]]*\]/g, '$1')
  text = text.replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
  text = text.replace(/\[([^\]]*)\]\[[^\]]*\]/g, '$1')
  text = text.replace(/`+([^`]*)`+/g, '$1')
  text = text.replace(/(\*\*|__)([^\s*_](?:[^*_]*?[^\s*_])?)\1/g, '$2')
  text = text.replace(/(\*|_)([^\s*_](?:[^*_]*?[^\s*_])?)\1/g, '$2')
  text = text.replace(/<[^>]+>/g, '')
  text = text.replace(/\\([\\`*_{}[\]()#+\-.!<>|~])/g, '$1')
  return decodeEntities(text).replace(/\s+/g, ' ').trim()
}

// Derive a reader outline from the body's own headings, using the exact same
// block scan that assigns `article-section-NNN` ids, so every entry is a live
// jump target. Headings are the only source: paragraphs and list items are not
// chapter boundaries a reader can navigate by.
//
// Levels collapse to two rows (`#`/`##` → 1, deeper → 2) because the rail only
// has room for two indents, and the result is empty below the reader's floor of
// three entries — a two-item "table of contents" is noise, not navigation.
export function articleHeadingOutline(source: string): ArticleHeadingOutlineEntry[] {
  if (!source) return []
  const lines = splitLines(normalizeArticleAnchorSource(source))
  const candidates: Array<{ anchor: string, title: string, depth: number }> = []
  const seen = new Set<string>()
  for (const anchor of findArticleAnchors(source)) {
    if (anchor.kind !== 'heading' || seen.has(anchor.id)) continue
    const match = ATX_HEADING_PARTS_RE.exec(lines[anchor.line - 1]?.text ?? '')
    const title = match ? plainHeadingTitle(match[2] ?? '') : ''
    if (!title) continue
    seen.add(anchor.id)
    candidates.push({
      anchor: anchor.id,
      title: title.length > MAX_OUTLINE_TITLE_LENGTH
        ? `${title.slice(0, MAX_OUTLINE_TITLE_LENGTH - 1)}…`
        : title,
      depth: match?.[1].length ?? 1,
    })
    if (candidates.length >= MAX_OUTLINE_ENTRIES) break
  }
  if (candidates.length < MIN_OUTLINE_ENTRIES) return []
  // Depth is relative, not absolute: many articles start their sections at `##`
  // with no `#` at all, and mapping those to level 2 would indent every row
  // under nothing. The shallowest heading present is the outline's top row.
  const shallowest = Math.min(...candidates.map(candidate => candidate.depth))
  return candidates.map(candidate => ({
    anchor: candidate.anchor,
    title: candidate.title,
    level: candidate.depth === shallowest ? 1 : 2,
  }))
}

type MarkdownNode = {
  type?: string
  value?: string
  url?: string
  position?: { start?: { line?: number }, end?: { line?: number } }
  children?: MarkdownNode[]
  data?: { hProperties?: Record<string, unknown> }
}

export function createArticleAnchorRemarkPlugin(anchors: ArticleAnchor[]) {
  return () => (tree: MarkdownNode) => {
    const candidates: MarkdownNode[] = []
    const collect = (node: MarkdownNode) => {
      if (node.type === 'heading' || node.type === 'paragraph' || node.type === 'blockquote' || node.type === 'listItem' || node.type === 'table') candidates.push(node)
      node.children?.forEach(collect)
    }
    collect(tree)

    const used = new Set<MarkdownNode>()
    for (const anchor of anchors) {
      const node = candidates.find((candidate) => {
        if (used.has(candidate)) return false
        const start = candidate.position?.start?.line
        const end = candidate.position?.end?.line ?? start
        if (!start || !end || anchor.line < start || anchor.line > end) return false
        if (anchor.kind === 'blockquote') return candidate.type === 'blockquote'
        if (anchor.kind === 'list') return candidate.type === 'listItem' && start === anchor.line
        return start === anchor.line && (candidate.type === 'heading' || candidate.type === 'table' || candidate.type === 'paragraph')
      })
      if (!node) continue
      used.add(node)
      node.data ??= {}
      node.data.hProperties = { ...node.data.hProperties, id: anchor.id, className: 'article-section-anchor' }
    }
  }
}

// Resolve legacy source-page fragments against rendered headings without
// changing the stored Markdown or the canonical IDs used by AI summaries.
export function createSourceTOCRemarkPlugin(originalUrl?: string) {
  return () => (tree: MarkdownNode) => {
    const headings = new Map<string, string>()
    const usedSlugs = new Set<string>()
    const links: MarkdownNode[] = []
    const text = (node: MarkdownNode): string => node.value ?? node.children?.map(text).join('') ?? ''
    const visit = (node: MarkdownNode) => {
      if (node.type === 'heading') {
        const base = text(node).toLowerCase().replace(/[^\p{L}\p{N}\p{M}_\- ]/gu, '').replace(/ /g, '-')
        let slug = base
        let suffix = 0
        while (usedSlugs.has(slug)) slug = `${base}-${++suffix}`
        usedSlugs.add(slug)
        const id = node.data?.hProperties?.id
        if (slug && typeof id === 'string') headings.set(slug, id)
      }
      if (node.type === 'link' || node.type === 'definition') links.push(node)
      node.children?.forEach(visit)
    }
    visit(tree)
    for (const node of links) {
      if (!node.url) continue
      try {
        const target = new URL(node.url, originalUrl ?? 'https://reader.invalid/')
        const source = originalUrl ? new URL(originalUrl) : null
        if (!node.url.startsWith('#') && (!source || target.origin !== source.origin || target.pathname !== source.pathname || target.search !== source.search)) continue
        const id = headings.get(decodeURIComponent(target.hash.slice(1)))
        if (id) node.url = `#${id}`
        else if (source && node.url.startsWith('#') && !parseArticleAnchor(node.url)) node.url = target.href
      } catch { /* Invalid or unknown fragments keep their original destination. */ }
    }
  }
}
