import { useState } from 'react'
import { starterSample } from '../data/starterPacks'
import './ZeroFeedOnboarding.css'

export default function StarterSamplePreview() {
  const [original, setOriginal] = useState(false)
  return <article className="starter-sample" aria-label="示例阅读预览">
    <p className="starter-eyebrow">示例预览 · 订阅后将按此样式展示你的文章</p>
    <h2>{starterSample.title}</h2>
    <p className="text-muted">{starterSample.source}</p>
    <div className="starter-views" role="group" aria-label="示例阅读视图">
      <button type="button" className={original ? 'secondary' : ''} aria-pressed={!original} onClick={() => setOriginal(false)}>AI 中文要点</button>
      <button type="button" className={original ? '' : 'secondary'} aria-pressed={original} onClick={() => setOriginal(true)}>原文摘录</button>
    </div>
    {original ? <blockquote lang="en">{starterSample.excerpt}</blockquote> : <ul>{starterSample.points.map(point => <li key={point}>{point}</li>)}</ul>}
    <p className="text-muted text-sm">内置示例，中文要点经编辑整理；不代表已订阅或实时生成。</p>
    <a href={starterSample.url} target="_blank" rel="noopener noreferrer">阅读完整原文 ↗</a>
  </article>
}
