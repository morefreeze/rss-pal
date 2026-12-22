import UiIcon from './UiIcon'
import { SearchText } from './ArticleSearch'
import MarkdownArticle from './MarkdownArticle'
import SummaryMarkdown from './SummaryMarkdown'
import ReaderSettingsPanel, { type TOCAutoOpenSetting } from './ReaderSettingsPanel'
import { CodeWrapContext } from './CodeWrapContext'
import type { ReaderFontFamily } from '../hooks/useReaderSettings'
import { ReaderActionContext } from '../reader/ReaderActionContext'
import type { ReaderActionContextValue } from '../reader/types'
import { parsePublicationDate } from '../utils/publicationDate'

type ArticleLite = {
  title: string
  url: string
  published_at: string | null
  word_count: number
  reading_minutes: number
  content: string
  summary_brief: string
  summary_detailed: string
}

type Props = {
  focusTools?: boolean
  subscriptionBanner?: React.ReactNode
  article: ArticleLite
  fontSize: number
  fontFamily: ReaderFontFamily
  codeWrap: boolean
  summaryOpen: boolean
  summaryToggleDisabled?: boolean
  onToggleSummary: () => void
  onExit: () => void
  onFontSize: (n: number) => void
  onFontFamily: (f: ReaderFontFamily) => void
  onCodeWrap: (v: boolean) => void
  tocAutoOpen?: TOCAutoOpenSetting
  onTapBody?: () => void
  // Bottom-of-page navigation. Pass undefined to disable a direction.
  onPrev?: () => void
  onNext?: () => void
  onBack?: () => void
  readerActionContext?: ReaderActionContextValue
}

export default function ReadingLayout(props: Props) {
  const { article, fontSize, fontFamily, codeWrap, onExit, onTapBody, onPrev, onNext, onBack } = props

  const { summaryOpen, summaryToggleDisabled, onToggleSummary } = props

  const published = parsePublicationDate(article.published_at)
  const ff = fontFamily === 'serif'
    ? 'var(--font-serif)'
    : 'var(--font-sans)'

  // Tap on the article body (excluding links / buttons / inputs / details)
  // toggles chrome via the parent-supplied callback.
  const handleArticleClick: React.MouseEventHandler<HTMLElement> = (e) => {
    if (!onTapBody) return
    const target = e.target as HTMLElement
    if (target.closest('a, button, input, textarea, select, summary, [role="button"]')) return
    onTapBody()
  }

  return (
    <div className="reading-layout" style={{ fontFamily: ff }}>
      <div className="reading-toolbar">
        <button className="reading-exit" onClick={onExit} title="退出阅读模式 (Esc / r)"><UiIcon name="back" /> 退出阅读模式</button>
      </div>

      {props.subscriptionBanner}
      <article
        className="reading-article"
        style={{ fontSize }}
        onClick={handleArticleClick}
      >
        <h1 className="reading-title"><SearchText text={article.title} /></h1>
        <div className="reading-meta">
          {published && <time dateTime={article.published_at ?? undefined}>{published.toLocaleString('zh-CN')}</time>}
          {article.word_count > 0 && <span> · {article.word_count} 字</span>}
          {article.reading_minutes > 0 && <span> · 约 {article.reading_minutes} 分钟</span>}
          <span> · </span>
          <a href={article.url} target="_blank" rel="noopener noreferrer">原文链接</a>
        </div>

        {(article.summary_brief || article.summary_detailed) && (
          <div className="reading-summary">
            <button type="button" className="reading-summary-toggle" aria-expanded={summaryOpen} disabled={summaryToggleDisabled} onClick={onToggleSummary}>
              <UiIcon name={summaryOpen ? "chevronDown" : "chevronRight"} /> AI 摘要
            </button>
            {summaryOpen && (
              <div className="reading-summary-body">
                {article.summary_brief && <SummaryMarkdown source={article.summary_brief} />}
                {article.summary_detailed && (
                  <>
                    <hr />
                    <SummaryMarkdown source={article.summary_detailed} />
                  </>
                )}
              </div>
            )}
          </div>
        )}

        {article.content
          ? (props.readerActionContext ? (
            <ReaderActionContext.Provider value={props.readerActionContext}>
              <CodeWrapContext.Provider value={codeWrap}>
                <MarkdownArticle source={article.content} originalUrl={article.url} />
              </CodeWrapContext.Provider>
            </ReaderActionContext.Provider>
          ) : (
            <CodeWrapContext.Provider value={codeWrap}>
              <MarkdownArticle source={article.content} originalUrl={article.url} />
            </CodeWrapContext.Provider>
          ))
          : <div className="text-muted">暂无内容</div>
        }

        {(onPrev || onNext || onBack) && (
          <div className="reading-nav">
            <button
              type="button"
              className="reading-nav-btn"
              onClick={onPrev}
              disabled={!onPrev}
              title="上一篇"
            >
              <UiIcon name="chevronLeft" /> 上一篇
            </button>
            <button
              type="button"
              className="reading-nav-btn"
              onClick={onBack}
              disabled={!onBack}
              title="返回列表"
            >
              返回
            </button>
            <button
              type="button"
              className="reading-nav-btn"
              onClick={onNext}
              disabled={!onNext}
              title="下一篇"
            >
              下一篇 <UiIcon name="chevronRight" />
            </button>
          </div>
        )}
      </article>

      <ReaderSettingsPanel
        focusTools={props.focusTools}
        fontSize={fontSize}
        fontFamily={fontFamily}
        codeWrap={codeWrap}
        onFontSize={props.onFontSize}
        onFontFamily={props.onFontFamily}
        onCodeWrap={props.onCodeWrap}
        tocAutoOpen={props.tocAutoOpen}
      />
    </div>
  )
}
