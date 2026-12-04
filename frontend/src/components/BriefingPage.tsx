import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useNavigate } from 'react-router-dom'
import {
  getBriefingIndex,
  getDailyDigest,
  getWeeklyDigest,
  type BriefingIndex,
  type BriefingTab,
  type DailyDigest,
  type WeeklyDigest,
} from '../api/client'
import { parsePublicationDate } from '../utils/publicationDate'
import { writeNav } from '../utils/articleNav'
import { weeklyEmptyStateMessage } from '../util/weeklyGenerationStatus'
import {
  formatBriefingDateLong,
  formatBriefingDateShort,
  formatWeekRangeLong,
  formatWeekRangeShort,
  formatYMD,
  getNavigableBriefingPeriods,
  monthRelativeWeekNumber,
  shiftYMD,
  stripBriefingMarkdown,
} from '../utils/briefingDates'
import { useReadingWorkspace, WorkspaceSidebar, WorkspaceOverview } from '../workspace/ReadingWorkspaceContext'
import BriefingTabs from './BriefingTabs'
import BriefingCalendar from './BriefingCalendar'
import BriefingWCardStrip from './BriefingWCardStrip'
import ReadingMeta from './ReadingMeta'
import SummaryMarkdown from './SummaryMarkdown'
import UiIcon from './UiIcon'
import './BriefingPage.css'

export default function BriefingPage({ kind }: { kind: BriefingTab }) {
  const workspace = useReadingWorkspace()
  const location = useLocation()
  const navigate = useNavigate()
  const paramKey = kind === 'daily' ? 'date' : 'week'
  const period = useMemo(
    () => new URLSearchParams(location.search).get(paramKey) || undefined,
    [location.search, paramKey],
  )
  const [digestState, setDigestState] = useState<{
    kind: BriefingTab
    requestedPeriod?: string
    shownPeriod: string
    digest: DailyDigest | WeeklyDigest
  } | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const [briefingIndex, setBriefingIndex] = useState<BriefingIndex | null>(null)
  const [calendarOpen, setCalendarOpen] = useState(false)
  const calendarRef = useRef<HTMLDivElement>(null)
  const loadedRef = useRef<{ kind: BriefingTab; period: string; retry: number } | null>(null)
  const autoOpenedKeyRef = useRef<string | null>(null)

  const digestMatchesRoute = Boolean(
    digestState
    && digestState.kind === kind
    && (!period || digestState.requestedPeriod === period || digestState.shownPeriod === period),
  )
  const digest = digestMatchesRoute ? digestState!.digest : null
  const isFetchingIssue = loading || (!digest && !error)

  useEffect(() => {
    if (
      period
      && loadedRef.current
      && loadedRef.current.kind === kind
      && loadedRef.current.period === period
      && loadedRef.current.retry === retry
    ) {
      return
    }
    let active = true
    setLoading(true)
    setError('')
    setDigestState(null)
    const request = kind === 'daily' ? getDailyDigest(period) : getWeeklyDigest(period)
    request
      .then(value => {
        if (!active) return
        const resolved = 'shown_date' in value ? value.shown_date : value.week_start
        loadedRef.current = { kind, period: resolved, retry }
        setDigestState({ kind, requestedPeriod: period, shownPeriod: resolved, digest: value })
      })
      .catch(() => {
        if (!active) return
        loadedRef.current = null
        setError(kind === 'daily' ? '日报加载失败，请重试。' : '周报加载失败，请重试。')
      })
      .finally(() => {
        if (active) setLoading(false)
      })
    return () => { active = false }
  }, [kind, period, retry])

  // Fetch recent index for prev/next stepping and weekly sidebar archive.
  useEffect(() => {
    let active = true
    const anchor = formatYMD(new Date())
    const from = kind === 'daily' ? shiftYMD(anchor, -35) : shiftYMD(anchor, -90)
    const to = shiftYMD(anchor, 7)
    getBriefingIndex(kind, from, to)
      .then(data => { if (active) setBriefingIndex(data) })
      .catch(() => { /* optional index; stepper gracefully disables */ })
    return () => { active = false }
  }, [kind])

  useEffect(() => {
    if (workspace && !workspace.isListVisible) { setCalendarOpen(false); return }
    if (!calendarOpen) return
    const onPointer = (event: MouseEvent) => {
      if (!calendarRef.current?.contains(event.target as Node)) setCalendarOpen(false)
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); setCalendarOpen(false) }
    }
    document.addEventListener('mousedown', onPointer)
    document.addEventListener('keydown', onKey)
    return () => { document.removeEventListener('mousedown', onPointer); document.removeEventListener('keydown', onKey) }
  }, [calendarOpen, workspace?.isListVisible])

  const daily = digest && 'shown_date' in digest ? digest : null
  const weekly = digest && 'week_start' in digest ? digest : null
  const shownPeriod = daily?.shown_date || weekly?.week_start || period || ''
  const issuePath = shownPeriod ? `/${kind}?${paramKey}=${shownPeriod}` : `/${kind}`
  const issueKey = `${kind}:${shownPeriod}`
  const title = kind === 'weekly' ? '本周精选' : daily?.mode === 'live' ? '今日精选' : '本日精选'
  const showFallbackNotice = Boolean(daily?.pending && daily.shown_date !== daily.requested_date)
  const navPeriods = useMemo(
    () => getNavigableBriefingPeriods(kind, briefingIndex, shownPeriod),
    [kind, briefingIndex, shownPeriod],
  )

  const saveEntry = () => {
    if (!digest) return
    writeNav(digest.articles.map(article => article.id), null)
    try { sessionStorage.setItem('articleEntryPath', issuePath) } catch { /* Browser storage can be unavailable. */ }
  }

  // On desktop/tablet split view, entering a briefing issue auto-opens its first
  // article unless the user explicitly requested the overview ("本期导语").
  useEffect(() => {
    if (!workspace?.isActive || workspace.isPhone) return
    if (workspace.isReaderOpen) {
      autoOpenedKeyRef.current = issueKey
      return
    }
    if (workspace.showBriefingOverview) {
      autoOpenedKeyRef.current = issueKey
      return
    }
    if (isFetchingIssue || !digest || digest.articles.length === 0 || !shownPeriod) return
    if (autoOpenedKeyRef.current === issueKey) return
    autoOpenedKeyRef.current = issueKey
    const first = digest.articles[0]
    writeNav(digest.articles.map(article => article.id), null)
    try { sessionStorage.setItem('articleEntryPath', issuePath) } catch { /* Browser storage can be unavailable. */ }
    navigate(`/articles/${first.id}`, {
      replace: true,
      state: { from: issuePath, articlePreview: first },
    })
  }, [
    workspace?.isActive,
    workspace?.isPhone,
    workspace?.isReaderOpen,
    workspace?.showBriefingOverview,
    isFetchingIssue,
    digest,
    shownPeriod,
    issueKey,
    issuePath,
    navigate,
  ])

  const pickPeriod = (value: string) => {
    autoOpenedKeyRef.current = null
    setCalendarOpen(false)
    navigate(`/${kind}?${paramKey}=${value}`)
    workspace?.getListScrollElement()?.scrollTo?.(0, 0)
  }

  const openOverview = () => {
    autoOpenedKeyRef.current = issueKey
    navigate(issuePath, { state: { showBriefingOverview: true } })
  }

  const periodLabelShort = shownPeriod
    ? kind === 'daily'
      ? formatBriefingDateShort(shownPeriod)
      : `W${monthRelativeWeekNumber(shownPeriod)} · ${formatWeekRangeShort(shownPeriod)}`
    : ''
  const periodLabelLong = shownPeriod
    ? kind === 'daily'
      ? formatBriefingDateLong(shownPeriod)
      : formatWeekRangeLong(shownPeriod)
    : ''
  const emptyMessage = weekly && weekly.articles.length === 0
    ? weeklyEmptyStateMessage(weekly)
    : daily?.pending && daily.articles.length === 0
      ? '日报生成中，稍后刷新。'
      : '当期暂无入选文章。'

  const calendarAnchorDate = shownPeriod || briefingIndex?.today_label || formatYMD(new Date())
  const weekAnchorDate = shownPeriod || briefingIndex?.this_week_start || formatYMD(new Date())
  const canJumpLatest = Boolean(navPeriods.latest && shownPeriod && navPeriods.latest !== shownPeriod)
  const overviewSelected = Boolean(workspace && !workspace.isPhone && !workspace.isReaderOpen)
  const introPreview = digest?.intro_text
    ? stripBriefingMarkdown(digest.intro_text)
    : daily?.mode === 'live'
      ? '今日还在收集中，明早 5 点后生成正式导语。'
      : digest && digest.articles.length === 0
        ? emptyMessage
        : '导语暂未生成，点击查看本期概览。'

  const mobilePeriodPopover = (
    <div className="briefing-period-control" ref={calendarRef}>
      <button
        type="button"
        className="briefing-stepper-btn"
        aria-label="选择日期"
        title="选择日期"
        aria-expanded={calendarOpen}
        onClick={() => setCalendarOpen(open => !open)}
      >
        <UiIcon name="calendar" size={14} />
      </button>
      {calendarOpen && (
        <div className="briefing-calendar-popover">
          <BriefingCalendar
            variant="popover"
            currentDate={calendarAnchorDate}
            onPick={pickPeriod}
            onClose={() => setCalendarOpen(false)}
          />
        </div>
      )}
    </div>
  )

  return (
    <div className="briefing-page">
      {workspace && (
        <WorkspaceSidebar>
          <div className="briefing-sidebar">
            <BriefingTabs current={kind} />
            <div className="briefing-sidebar-section">
              <h3 className="saved-section-title">
                {kind === 'daily' ? '归档日历' : '近期周报'}
              </h3>
              {canJumpLatest && navPeriods.latest && (
                <button
                  type="button"
                  className="briefing-latest-btn"
                  onClick={() => pickPeriod(navPeriods.latest!)}
                >
                  最新一期
                </button>
              )}
            </div>
            {kind === 'daily' ? (
              <BriefingCalendar
                variant="inline"
                currentDate={calendarAnchorDate}
                onPick={pickPeriod}
              />
            ) : (
              <BriefingWCardStrip
                variant="list"
                currentWeekStart={weekAnchorDate}
                onPick={pickPeriod}
                index={briefingIndex}
              />
            )}
          </div>
        </WorkspaceSidebar>
      )}

      <header className="briefing-list-header">
        {(!workspace || workspace.isPhone) && <BriefingTabs current={kind} />}
        <div className="briefing-list-header-row">
          <div className="briefing-list-title-group">
            <div className="briefing-list-title-line">
              <h2>{kind === 'daily' ? '日报' : '周报'}</h2>
              {daily?.mode === 'live' && (
                <span className="briefing-status-pill">收集中</span>
              )}
              {showFallbackNotice && (
                <span className="briefing-status-pill briefing-status-pill--pending">回退</span>
              )}
            </div>
            {periodLabelShort && (
              <span className="briefing-list-period">{periodLabelShort}</span>
            )}
          </div>
          <div className="briefing-period-stepper" aria-label="切换期数">
            <button
              type="button"
              className="briefing-stepper-btn"
              aria-label="上一期"
              title="上一期"
              disabled={!navPeriods.prev}
              onClick={() => { if (navPeriods.prev) pickPeriod(navPeriods.prev) }}
            >
              <UiIcon name="chevronLeft" size={14} />
            </button>
            <button
              type="button"
              className="briefing-stepper-btn"
              aria-label="下一期"
              title="下一期"
              disabled={!navPeriods.next}
              onClick={() => { if (navPeriods.next) pickPeriod(navPeriods.next) }}
            >
              <UiIcon name="chevronRight" size={14} />
            </button>
            {(!workspace || workspace.isPhone) && kind === 'daily' && mobilePeriodPopover}
          </div>
        </div>
        {(!workspace || workspace.isPhone) && kind === 'weekly' && (
          <BriefingWCardStrip
            variant="strip"
            currentWeekStart={weekAnchorDate}
            onPick={pickPeriod}
            index={briefingIndex}
          />
        )}
      </header>

      {isFetchingIssue ? (
        <div className="card" role="status">加载中…</div>
      ) : error ? (
        <div className="card" role="alert">
          {error}{' '}
          <button type="button" onClick={() => setRetry(value => value + 1)}>重试</button>
        </div>
      ) : digest && (
        <>
          <WorkspaceOverview>
            <article className="briefing-overview" aria-label="本期简报概览">
              <div className="briefing-overview-hero">
                <div className="briefing-overview-kicker">
                  <span className="briefing-overview-badge">{kind === 'daily' ? '日报' : '周报'}</span>
                  {periodLabelLong && <span>{periodLabelLong}</span>}
                  {daily?.mode === 'live' && <span className="briefing-status-pill">收集中</span>}
                  {digest.articles.length > 0 && <span>· 共 {digest.articles.length} 篇精选</span>}
                </div>
                <div className="briefing-overview-headline-row">
                  <h1>{title}</h1>
                  {workspace && !workspace.isPhone && digest.articles.length > 0 && (
                    <Link
                      to={`/articles/${digest.articles[0].id}`}
                      state={{ from: issuePath, articlePreview: digest.articles[0] }}
                      onClick={saveEntry}
                      className="briefing-start-btn"
                    >
                      开始阅读
                    </Link>
                  )}
                </div>
              </div>

              {showFallbackNotice && daily && (
                <p role="status" className="briefing-notice">
                  {daily.requested_date} 的日报还在生成中，当前展示 {daily.shown_date} 的内容。
                </p>
              )}
              {daily?.mode === 'live' && (
                <p className="briefing-notice">
                  今日还在收集中，明早 5 点后生成正式日报（含 AI 导语）。
                </p>
              )}

              {digest.intro_text ? (
                <section className="briefing-intro-card" aria-label="AI 导语">
                  <div className="briefing-intro-label">
                    <UiIcon name="spark" size={14} />
                    <span>AI 导语</span>
                  </div>
                  <div className="briefing-intro">
                    <SummaryMarkdown source={digest.intro_text} />
                  </div>
                </section>
              ) : digest.articles.length > 0 && daily?.mode !== 'live' ? (
                <p className="briefing-notice">导语暂未生成，可以先阅读本期入选文章。</p>
              ) : null}

              {digest.articles.length === 0 ? (
                <p className="briefing-overview-empty">{emptyMessage}</p>
              ) : workspace && !workspace.isPhone && (
                <section className="briefing-toc" aria-label="本期精选目录">
                  <h2 className="briefing-toc-heading">本期精选目录</h2>
                  <div className="briefing-toc-list">
                    {digest.articles.map((article, idx) => {
                      const date = parsePublicationDate(article.published_at)
                      return (
                        <Link
                          key={article.id}
                          to={`/articles/${article.id}`}
                          state={{ from: issuePath, articlePreview: article }}
                          onClick={saveEntry}
                          className="briefing-toc-item"
                        >
                          <span className="briefing-toc-num">{String(idx + 1).padStart(2, '0')}</span>
                          <div className="briefing-toc-body">
                            <div className="briefing-toc-title">{article.title}</div>
                            <div className="briefing-toc-meta">
                              <span>{article.source?.title || article.feed_title}</span>
                              {date && <span>{date.toLocaleDateString('zh-CN')}</span>}
                              <ReadingMeta
                                wordCount={article.word_count}
                                readingMinutes={article.reading_minutes}
                                mediaType={article.media_type}
                                mediaDurationSeconds={article.media_duration_seconds}
                              />
                            </div>
                            {article.summary_brief && (
                              <div className="briefing-toc-summary">
                                <SummaryMarkdown source={article.summary_brief} />
                              </div>
                            )}
                          </div>
                        </Link>
                      )
                    })}
                  </div>
                </section>
              )}
            </article>
          </WorkspaceOverview>

          {workspace && !workspace.isPhone && (
            <button
              type="button"
              className="briefing-overview-entry"
              aria-current={overviewSelected ? 'page' : undefined}
              data-selected={overviewSelected || undefined}
              onClick={openOverview}
            >
              <span className="briefing-overview-entry-head">
                <span className="briefing-overview-entry-label">
                  <UiIcon name="spark" size={14} />
                  <span>{daily?.mode === 'live' && !digest.intro_text ? '今日速览' : '本期导语'}</span>
                </span>
                <span className="briefing-overview-entry-count">{digest.articles.length} 篇</span>
              </span>
              <span className="briefing-overview-entry-preview">{introPreview}</span>
            </button>
          )}

          {digest.articles.length > 0 && (
            <div className="briefing-list-section-label">
              <span>本期精选</span>
              <span>{digest.articles.length} 篇</span>
            </div>
          )}

          <div className="briefing-article-list">
            {digest.articles.map((article, idx) => {
              const date = parsePublicationDate(article.published_at)
              const selected = workspace?.selectedArticleId === article.id
              const plainSummary = article.summary_brief ? stripBriefingMarkdown(article.summary_brief) : ''
              return (
                <Link
                  key={article.id}
                  to={`/articles/${article.id}`}
                  state={{ from: issuePath, articlePreview: article }}
                  onClick={saveEntry}
                  className="card briefing-article-row"
                  data-article-card
                  data-article-id={article.id}
                  aria-current={selected ? 'page' : undefined}
                  data-selected={selected || undefined}
                >
                  <div className="workspace-article-meta">
                    <span className="briefing-article-index">{String(idx + 1).padStart(2, '0')}</span>
                    <span>{article.source?.title || article.feed_title || '精选文章'}</span>
                    {date && <time>{date.toLocaleDateString('zh-CN', { month: 'numeric', day: 'numeric' })}</time>}
                  </div>
                  <div className="article-card-title">{article.title}</div>
                  {plainSummary && (
                    <div className="article-card-summary text-muted text-sm">{plainSummary}</div>
                  )}
                  <div className="briefing-article-foot">
                    <ReadingMeta
                      wordCount={article.word_count}
                      readingMinutes={article.reading_minutes}
                      mediaType={article.media_type}
                      mediaDurationSeconds={article.media_duration_seconds}
                    />
                  </div>
                </Link>
              )
            })}
            {digest.articles.length === 0 && workspace && !workspace.isPhone && (
              <p className="briefing-empty-inline">{emptyMessage}</p>
            )}
          </div>
        </>
      )}
    </div>
  )
}
