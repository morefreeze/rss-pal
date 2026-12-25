import { useEffect, useId, useState, useSyncExternalStore } from 'react'
import { SummaryReveal, startSummaryWaiting } from '../utils/summaryReveal'
import { StreamingSummaryMarkdown } from './StreamingSummaryMarkdown'

export function RegeneratingSummary({ brief, detailed, detailedStarted, active, detailOpen, onToggleDetail, searchActive }: {
  brief: SummaryReveal
  detailed: SummaryReveal
  detailedStarted: boolean
  active: boolean
  detailOpen: boolean
  onToggleDetail: () => void
  searchActive: boolean
}) {
  const shownBrief = useSyncExternalStore(brief.subscribe, brief.getSnapshot)
  const shownDetailed = useSyncExternalStore(detailed.subscribe, detailed.getSnapshot)
  const started = !!(shownBrief.text.trim() || shownDetailed.text.trim())
  const [phrase, setPhrase] = useState('')
  useEffect(() => {
    if (started || !active) return
    return startSummaryWaiting(setPhrase)
  }, [brief, started, active])
  const showDetail = detailedStarted && (detailOpen || !shownBrief.text.trim())
  const detailID = useId() + '-summary-detail'
  return (
    <>
      <span className="summary-stream-sr" role="status">{active ? '正在重新生成总结' : '总结已保存'}</span>
      {!started && <div className="summary-stream-wait" aria-hidden="true" data-summary-wait>
        {active && phrase && <span key={phrase}>{phrase}</span>}
      </div>}
      {shownBrief.text.trim() && <StreamingSummaryMarkdown source={shownBrief.text} active={!shownBrief.finished} finished={shownBrief.finished} />}
      {shownBrief.text.trim() && detailedStarted && <button type="button" className="article-detailed-toggle" aria-expanded={detailOpen} aria-controls={detailID} disabled={searchActive} onClick={onToggleDetail}>
        {detailOpen ? '收起详细总结' : '展开详细总结'}
      </button>}
      {detailedStarted && active && shownBrief.finished && !shownDetailed.text.trim() && (
        <div className="summary-stream-transition" aria-hidden="true">接着整理详细总结…</div>
      )}
      {detailedStarted && <div id={detailID} hidden={!showDetail}>
        {showDetail && shownDetailed.text.trim() && <>{shownBrief.text.trim() && <hr />}<StreamingSummaryMarkdown source={shownDetailed.text} active={shownBrief.finished && !shownDetailed.finished} finished={shownDetailed.finished} /></>}
      </div>}
    </>
  )
}
