import UiIcon from './UiIcon'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import {
  ArticleTagsResponse,
  UserTag,
  addArticleTag,
  dismissSuggestion,
  getArticleTags,
  listTags,
  removeArticleTag,
} from '../api/client'
import TagChip from './TagChip'

interface Props {
  articleId: number
  compact?: boolean
  children?: ReactNode
}

export default function TagBar({ articleId, compact = false, children }: Props) {
  const [data, setData] = useState<ArticleTagsResponse | null>(null)
  const [allTags, setAllTags] = useState<UserTag[]>([])
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState('')
  const [showSuggestedTags, setShowSuggestedTags] = useState(false)
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    setShowSuggestedTags(false)
    getArticleTags(articleId).then(setData).catch(() => setData(null))
    listTags().then(setAllTags).catch(() => setAllTags([]))
  }, [articleId])

  useEffect(() => {
    if (editing) inputRef.current?.focus()
  }, [editing])

  const manualNames = new Set(data?.manual.map(t => t.name))
  const suggestions = allTags
    .filter(t => t.name.toLowerCase().includes(draft.trim().toLowerCase()))
    .filter(t => !manualNames.has(t.name))
    .slice(0, 8)

  const submit = async (raw?: string) => {
    const name = (raw ?? draft).trim()
    if (!name) return
    await addArticleTag(articleId, name)
    window.dispatchEvent(new Event('article-content-changed'))
    setDraft('')
    setEditing(false)
    const fresh = await getArticleTags(articleId)
    setData(fresh)
    listTags().then(setAllTags)
  }

  const removeManual = async (tagId: number) => {
    await removeArticleTag(articleId, tagId)
    window.dispatchEvent(new Event('article-content-changed'))
    setData(d => (d ? { ...d, manual: d.manual.filter(t => t.id !== tagId) } : d))
  }

  return (
    <>
      <div className={compact ? 'article-tag-controls' : undefined} style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8, margin: compact ? '8px 0' : '12px 0' }}>
        {data && <TagChip name={data.source.title} variant="source" />}
        {data?.manual.map(t => (
          <TagChip
            key={t.id}
            name={t.name}
            variant="manual"
            onRemove={() => removeManual(t.id)}
          />
        ))}
        {data && (!editing ? (
          <button
            type="button"
            onClick={() => setEditing(true)}
            className="tag-add-btn"
          >
            + 添加
          </button>
        ) : (
          <div style={{ position: 'relative' }}>
            <input
              ref={inputRef}
              value={draft}
              onChange={e => setDraft(e.target.value)}
              onKeyDown={e => {
                if (e.key === 'Enter') submit()
                if (e.key === 'Escape') { setEditing(false); setDraft('') }
              }}
              onBlur={() => setTimeout(() => setEditing(false), 150)}
              placeholder="输入新建或选择已有"
              maxLength={64}
              className="tag-input"
            />
            {suggestions.length > 0 && (
              <div className="tag-suggest-dropdown">
                {suggestions.map(s => (
                  <button
                    key={s.id}
                    type="button"
                    onMouseDown={e => { e.preventDefault(); submit(s.name) }}
                  >
                    {s.name}
                  </button>
                ))}
              </div>
            )}
          </div>
        ))}
        {compact && data && data.suggestions.length > 0 && <button type="button" className="tag-add-btn" aria-expanded={showSuggestedTags} aria-controls={`suggested-tags-${articleId}`} onClick={() => setShowSuggestedTags(value => !value)}>
          AI 建议标签 ({data.suggestions.length})
        </button>}
        {children}
      </div>
      {data && data.suggestions.length > 0 && (!compact || showSuggestedTags) && (
        <div id={`suggested-tags-${articleId}`} style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: 8, margin: '4px 0 12px', fontSize: 12, color: 'var(--fg-muted)' }}>
          <span>AI 建议:</span>
          {data.suggestions.map(name => (
            <span key={name} style={{ display: 'inline-flex', alignItems: 'center', gap: 2 }}>
              <TagChip
                name={name}
                variant="suggestion"
                onAdopt={async () => {
                  await addArticleTag(articleId, name)
                  window.dispatchEvent(new Event('article-content-changed'))
                  const fresh = await getArticleTags(articleId)
                  setData(fresh)
                  listTags().then(setAllTags)
                }}
              />
              <button
                type="button"
                title="忽略此建议"
                onClick={async () => {
                  await dismissSuggestion(articleId, name)
                  const fresh = await getArticleTags(articleId)
                  setData(fresh)
                }}
                className="btn-text btn-sm"
                style={{ padding: 0 }}
              >
                <UiIcon name="close" size={14} />
              </button>
            </span>
          ))}
          <button
            type="button"
            onClick={async () => {
              await Promise.all(data.suggestions.map(n => dismissSuggestion(articleId, n)))
              const fresh = await getArticleTags(articleId)
              setData(fresh)
            }}
            className="btn-text btn-sm"
            style={{ textDecoration: 'underline' }}
          >
            全部忽略
          </button>
        </div>
      )}
    </>
  )
}
