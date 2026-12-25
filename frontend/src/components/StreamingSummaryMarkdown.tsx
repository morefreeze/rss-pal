import { memo, useMemo } from 'react'
import SummaryMarkdown from './SummaryMarkdown'

// Keep constructs with lazy/indented continuation together. A fenced block
// never closes just because a chunk contains a blank line inside its body.
const list = /^ {0,3}(?:[-+*•▸](?:\s|$)|\d{1,9}[.)](?:\s|$)|>)/
const fence = /^ {0,3}(`{3,}|~{3,})(.*)$/
const tableHeader = /^\s*\|?.+\|.+$/
const tableDivider = /^\s*\|?\s*:?-{1,}:?\s*(?:\|\s*:?-{1,}:?\s*)+\|?\s*$/

export function splitStreamingSummary(source: string): { stable: string[]; tail: string } {
  const lines = source.split('\n')
  const stable: string[] = []
  let from = 0
  let open = ''
  for (let i = 0; i < lines.length - 1; i++) {
    const line = lines[i]
    const marker = fence.exec(line)
    if (marker) {
      if (!open) open = marker[1]
      else if (marker[1][0] === open[0] && marker[1].length >= open.length && !marker[2].trim()) open = ''
    }
    if (open || line.trim() || i === from) continue
    if (list.test(lines[from]) || /^\s{4}/.test(lines[from])) {
      let next = i + 1
      while (next < lines.length && !lines[next].trim()) next++
      if (next === lines.length || list.test(lines[next]) || /^\s/.test(lines[next])) continue
      // Don't freeze a list while the next line is still arriving.
      if (next === lines.length - 1) continue
    }
    const block = lines.slice(from, i).join('\n').trimEnd()
    if (block.trim()) stable.push(block)
    from = i + 1
  }
  return { stable, tail: lines.slice(from).join('\n').replace(/^\n+/, '') }
}

const StableSummaryBlock = memo(function StableSummaryBlock({ source }: { source: string }) {
  return <SummaryMarkdown source={source} />
})

function pendingBlockSyntax(tail: string) {
  // GFM otherwise auto-links a partially received destination even though
  // the surrounding Markdown link is not complete.
  if (/\[[^\]\n]*\]\([^\n)]*$/.test(tail) || /(?:https?:\/\/|www\.)[^\s<>)]*$/.test(tail)) return true
  const lines = tail.split('\n')
  const opener = fence.exec(lines[0])
  if (opener && !lines.slice(1, -1).some(line => {
    const close = fence.exec(line)
    return close && close[1][0] === opener[1][0] && close[1].length >= opener[1].length && !close[2].trim()
  })) return true
  // A GFM table is provisional until its separator line is terminated.
  return lines.length < 3 && !!lines[1] && tableHeader.test(lines[0]) && /^[\s:|-]+$/.test(lines[1]) && (tableDivider.test(lines[1]) || lines[1].includes('-'))
}

export const StreamingSummaryMarkdown = memo(function StreamingSummaryMarkdown({ source, active, finished = false }: { source: string; active: boolean; finished?: boolean }) {
  const { stable, tail } = useMemo(() => splitStreamingSummary(source), [source])
  const caret = active && !!source.trim()
  return <div className="summary-stream-blocks">
    {stable.map((block, index) => <StableSummaryBlock key={index} source={block} />)}
    <div className="summary-stream-tail" data-summary-caret={caret || undefined}>
      {!finished && pendingBlockSyntax(tail) ? <p className="summary-stream-literal">{tail}</p> : <SummaryMarkdown source={tail} />}
    </div>
  </div>
})
