import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { fetchFeedbackAttachmentBlob, type FeedbackAttachmentDTO } from '../api/feedback'
import './FeedbackModal.css'

export default function FeedbackAttachmentImage({ feedbackId, attachment, admin = false }: {
  feedbackId: number
  attachment: FeedbackAttachmentDTO
  admin?: boolean
}) {
  const [url, setURL] = useState('')
  const [error, setError] = useState(false)
  const [expanded, setExpanded] = useState(false)
  const [attempt, setAttempt] = useState(0)
  const closeButton = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    let disposed = false
    let objectURL = ''
    setURL(''); setError(false); setExpanded(false)
    fetchFeedbackAttachmentBlob(feedbackId, attachment.id, admin).then(blob => {
      if (disposed) return
      objectURL = URL.createObjectURL(blob)
      setURL(objectURL)
    }).catch(() => { if (!disposed) setError(true) })
    return () => { disposed = true; if (objectURL) URL.revokeObjectURL(objectURL) }
  }, [feedbackId, attachment.id, admin, attempt])
  useEffect(() => {
    if (!expanded) return
    const opener = document.activeElement as HTMLElement | null
    const overflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    closeButton.current?.focus()
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') { event.preventDefault(); setExpanded(false) }
      if (event.key === 'Tab') { event.preventDefault(); closeButton.current?.focus() }
    }
    document.addEventListener('keydown', onKey)
    return () => { document.removeEventListener('keydown', onKey); document.body.style.overflow = overflow; if (opener?.isConnected) opener.focus() }
  }, [expanded])
  if (error) return <button type="button" className="btn-ghost" onClick={() => setAttempt(value => value + 1)}>截图加载失败，点击重试</button>
  if (!url) return <span className="text-muted text-sm">正在加载截图…</span>
  return <>
    <button type="button" className="feedback-thumbnail btn-ghost" aria-label={`放大截图 ${attachment.id}`} onClick={() => setExpanded(true)}><img src={url} alt={`反馈截图 ${attachment.id}`} /></button>
    {expanded && createPortal(<div className="feedback-lightbox" role="dialog" aria-modal="true" aria-label="截图预览" onMouseDown={event => { if (event.target === event.currentTarget) setExpanded(false) }}>
      <button ref={closeButton} type="button" className="btn-primary" onClick={() => setExpanded(false)}>关闭预览</button>
      <img src={url} alt={`反馈截图 ${attachment.id} 原图`} />
    </div>, document.body)}
  </>
}
