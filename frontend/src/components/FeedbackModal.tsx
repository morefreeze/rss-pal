import { useEffect, useRef, useState, type FormEvent } from 'react'
import { createPortal } from 'react-dom'
import axios from 'axios'
import { getRegistrationConfig } from '../api/client'
import { feedbackCategoryLabels, submitFeedback, submitPublicFeedback, type FeedbackCategory } from '../api/feedback'
import { verifyTencentCaptcha } from '../utils/tencentCaptcha'
import { toast } from '../utils/toast'
import RegistrationChallenge from './RegistrationChallenge'
import UiIcon from './UiIcon'
import './FeedbackModal.css'

interface Props {
  open: boolean
  onClose: () => void
  anonymous?: boolean
  defaultCategory?: FeedbackCategory
  onSubmitted?: () => void
}
interface Screenshot { file: File; url: string }

// Redact share capability tokens (/share/<token>, /s/<code>) before attaching page_url.
export function redactFeedbackPageURL(pathname: string): string {
  const segments = pathname.split('/')
  for (let i = 0; i + 1 < segments.length; i += 1) {
    if (segments[i] === 'share' && segments[i + 1]) {
      segments[i + 1] = ':token'
      i += 1
    } else if (segments[i] === 's' && segments[i + 1]) {
      segments[i + 1] = ':code'
      i += 1
    }
  }
  return [...segments.join('/')].slice(0, 500).join('')
}

function isCanceledError(cause: unknown): boolean {
  if (axios.isCancel(cause)) return true
  const err = cause as { code?: string; name?: string } | null | undefined
  return err?.code === 'ERR_CANCELED' || err?.name === 'CanceledError' || err?.name === 'AbortError'
}

// Mount a fresh form for each opening; closing also disposes previews and captcha.
export default function FeedbackModal(props: Props) {
  if (!props.open) return null
  return createPortal(<FeedbackForm {...props} />, document.body)
}

function FeedbackForm({ onClose, anonymous = !localStorage.getItem('token'), defaultCategory = 'bug', onSubmitted }: Props) {
  const [category, setCategory] = useState<FeedbackCategory>(defaultCategory)
  const [title, setTitle] = useState('')
  const [content, setContent] = useState('')
  const [contact, setContact] = useState('')
  const [includeContext, setIncludeContext] = useState(true)
  const [screenshots, setScreenshots] = useState<Screenshot[]>([])
  const screenshotsRef = useRef<Screenshot[]>([])
  const [config, setConfig] = useState<Awaited<ReturnType<typeof getRegistrationConfig>> | null>(null)
  const [configError, setConfigError] = useState(false)
  const [proof, setProof] = useState('')
  const [attempt, setAttempt] = useState(0)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [receiptId, setReceiptId] = useState<number | null>(null)
  const locked = useRef(false)
  const disposed = useRef(false)
  const controller = useRef<AbortController | null>(null)
  const dialog = useRef<HTMLElement>(null)
  const closeRef = useRef(onClose)
  closeRef.current = onClose
  const handleClose = () => {
    controller.current?.abort()
    closeRef.current()
  }

  useEffect(() => {
    disposed.current = false
    const opener = document.activeElement as HTMLElement | null
    const previousOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    dialog.current?.querySelector<HTMLElement>('button')?.focus()
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') { event.preventDefault(); handleClose(); return }
      if (event.key !== 'Tab') return
      const nodes = Array.from(dialog.current?.querySelectorAll<HTMLElement>('button:not(:disabled), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), a[href], iframe, [tabindex="0"]') || [])
      const first = nodes[0], last = nodes[nodes.length - 1]
      if (event.shiftKey && (document.activeElement === first || !dialog.current?.contains(document.activeElement))) { event.preventDefault(); last?.focus() }
      else if (!event.shiftKey && (document.activeElement === last || !dialog.current?.contains(document.activeElement))) { event.preventDefault(); first?.focus() }
    }
    document.addEventListener('keydown', onKey)
    return () => {
      disposed.current = true
      controller.current?.abort()
      screenshotsRef.current.forEach(image => URL.revokeObjectURL(image.url))
      document.removeEventListener('keydown', onKey)
      document.body.style.overflow = previousOverflow
      if (opener?.isConnected) opener.focus()
    }
  }, [])

  useEffect(() => {
    if (!anonymous) return
    let active = true
    getRegistrationConfig().then(value => {
      if (!active) return
      if (!value.available || !value.site_key || (value.provider && !['tencent', 'turnstile'].includes(value.provider))) setConfigError(true)
      else setConfig({ ...value, provider: value.provider || 'turnstile' })
    }).catch(() => { if (active) setConfigError(true) })
    return () => { active = false }
  }, [anonymous])

  const addScreenshots = (files: File[]) => {
    if (locked.current || !files.length) return
    setError('')
    if (screenshotsRef.current.length + files.length > 3) { setError('最多上传 3 张截图'); return }
    if (files.some(file => !['image/png', 'image/jpeg', 'image/webp'].includes(file.type))) { setError('仅支持 PNG、JPEG、WebP 格式图片'); return }
    if (files.some(file => file.size > 5 * 1024 * 1024 || file.size === 0)) { setError('截图不能为空，单张截图不能超过 5MB'); return }
    const next = [...screenshotsRef.current, ...files.map(file => ({ file, url: URL.createObjectURL(file) }))]
    screenshotsRef.current = next
    setScreenshots(next)
  }
  const removeScreenshot = (index: number) => {
    URL.revokeObjectURL(screenshotsRef.current[index].url)
    screenshotsRef.current = screenshotsRef.current.filter((_, i) => i !== index)
    setScreenshots(screenshotsRef.current)
  }

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (locked.current) return
    setError('')
    if (!content.trim() || [...content.trim()].length > 5000) { setError('请填写反馈内容，最多 5000 个字符'); return }
    if ([...title.trim()].length > 200 || [...contact.trim()].length > 200) { setError('标题和联系方式最多各 200 个字符'); return }
    if (anonymous && (!config || configError || (config.provider === 'turnstile' && !proof))) return
    locked.current = true
    setBusy(true)
    try {
      const form = new FormData()
      form.append('category', category)
      form.append('title', title.trim())
      form.append('content', content.trim())
      form.append('contact', contact.trim())
      if (includeContext) {
        // Never include query/hash or share capability tokens in page_url.
        form.append('page_url', redactFeedbackPageURL(window.location.pathname))
        form.append('client_context', JSON.stringify({
          viewport: `${window.innerWidth}x${window.innerHeight}`,
          user_agent: [...navigator.userAgent].slice(0, 300).join(''),
          language: [...navigator.language].slice(0, 32).join(''),
          platform: [...navigator.platform].slice(0, 64).join(''),
          theme: [...(document.body.dataset.theme || '')].slice(0, 32).join(''),
        }))
      }
      screenshotsRef.current.forEach(({ file }) => form.append('attachments', file))
      const abortController = new AbortController()
      controller.current = abortController
      const captcha = anonymous && config?.provider === 'tencent'
        ? await verifyTencentCaptcha(config.site_key, abortController.signal) : proof
      if (disposed.current || abortController.signal.aborted) return
      const receipt = anonymous
        ? await submitPublicFeedback(form, captcha, abortController.signal)
        : await submitFeedback(form, abortController.signal)
      if (disposed.current || abortController.signal.aborted) return
      setReceiptId(receipt.id)
      screenshotsRef.current.forEach(image => URL.revokeObjectURL(image.url))
      screenshotsRef.current = []
      setScreenshots([])
      if (!anonymous) toast.success(`反馈已提交 #${receipt.id}`)
      onSubmitted?.()
    } catch (cause) {
      if (disposed.current || controller.current?.signal.aborted || isCanceledError(cause)) return
      const response = (cause as { response?: { status?: number; data?: { code?: string; error?: string } } })?.response
      setError(response?.status === 413 ? '截图总大小超出服务器限制，请减少数量或压缩后重试'
        : response?.status === 429 ? '提交过于频繁，请稍后再试'
        : response?.status === 403 && response.data?.code === 'captcha_required' ? '请重新完成人机验证'
        : response?.data?.error || (cause instanceof Error && anonymous && config?.provider === 'tencent' ? cause.message : '提交失败，请检查网络后重试'))
    } finally {
      if (!disposed.current) {
        locked.current = false
        setBusy(false)
        // Tokens are single-use, including when a later upload validation step fails.
        if (anonymous) { setProof(''); setAttempt(value => value + 1) }
      }
    }
  }

  return <div className="share-dialog-overlay feedback-overlay" onMouseDown={event => { if (event.target === event.currentTarget) handleClose() }}>
    <section className="share-dialog feedback-dialog" role="dialog" aria-modal="true" aria-labelledby="feedback-title" ref={dialog}>
      <header className="share-dialog-header feedback-header">
        <h2 id="feedback-title">意见反馈</h2>
        <button type="button" className="btn-ghost" aria-label="关闭反馈" onClick={handleClose}><UiIcon name="close" /></button>
      </header>
      <div className="share-dialog-body feedback-body">
        {receiptId !== null ? <div className="feedback-success" role="status">
          <h3>反馈已提交 #{receiptId}</h3>
          <p>感谢你帮助改进 RSS Pal。{anonymous ? '请保存反馈编号；匿名反馈暂不支持在线查看处理进度。' : '可在设置 → 意见反馈中查看处理进度和管理员回复。'}</p>
          <button className="btn-primary" type="button" onClick={handleClose}>完成</button>
        </div> : <form aria-label="反馈表单" onSubmit={submit} onPaste={event => {
          const files = Array.from(event.clipboardData.items).filter(item => item.kind === 'file').map(item => item.getAsFile()).filter((file): file is File => file !== null)
          if (files.length) { event.preventDefault(); addScreenshots(files) }
        }}>
          <p className="text-muted">遇到问题或有新想法？告诉我们。请勿上传密码、密钥或敏感个人信息。</p>
          <fieldset className="feedback-fields" disabled={busy}>
            <label>反馈类型<select value={category} onChange={event => setCategory(event.target.value as FeedbackCategory)}>{Object.entries(feedbackCategoryLabels).map(([value, label]) => <option key={value} value={value}>{label}</option>)}</select></label>
            <label>标题（选填）<input value={title} onChange={event => setTitle(event.target.value)} placeholder="一句话描述问题或建议" /></label>
            <label>反馈内容<textarea rows={5} value={content} onChange={event => setContent(event.target.value)} aria-describedby="feedback-counter" placeholder="发生了什么？你期待的结果是什么？" /></label>
            <span className="text-muted text-sm feedback-counter" id="feedback-counter">{[...content].length}/5000</span>
            <label>添加截图<input type="file" accept="image/png,image/jpeg,image/webp" multiple onChange={event => { addScreenshots(Array.from(event.target.files || [])); event.target.value = '' }} /></label>
            <p className="text-muted text-sm">最多 3 张，每张不超过 5MB；支持 PNG、JPEG、WebP，也可粘贴截图。</p>
            <div className="feedback-images">{screenshots.map((image, index) => <div className="feedback-upload" key={image.url}>
              <img src={image.url} alt={`截图 ${index + 1}`} />
              <button type="button" className="btn-ghost" aria-label={`移除截图 ${index + 1}`} onClick={() => removeScreenshot(index)}><UiIcon name="close" size={16} /></button>
            </div>)}</div>
            <label>联系方式（选填）<input value={contact} onChange={event => setContact(event.target.value)} placeholder="邮箱或其他联系方式" /></label>
            <label className="feedback-context-choice"><input type="checkbox" checked={includeContext} onChange={event => setIncludeContext(event.target.checked)} /><span>附带当前页面与环境信息（不含网址查询参数）</span></label>
          </fieldset>
          {anonymous && !config && !configError && <p role="status">正在加载人机验证…</p>}
          {anonymous && configError && <p className="feedback-error" role="alert">验证服务暂时不可用，无法提交匿名反馈，请稍后重试。</p>}
          {anonymous && config?.provider === 'turnstile' && <RegistrationChallenge key={attempt} action="feedback" siteKey={config.site_key} onVerify={setProof} />}
          {anonymous && config?.provider === 'tencent' && <p className="text-muted text-sm">提交时将进行人机验证。</p>}
          {error && <p className="feedback-error" role="alert">{error}</p>}
          <div className="feedback-actions"><button type="button" className="btn-ghost" onClick={handleClose}>取消</button><button className="btn-primary" type="submit" disabled={busy || (anonymous && (!config || configError || (config.provider === 'turnstile' && !proof)))}>{busy ? '提交中…' : '提交反馈'}</button></div>
        </form>}
      </div>
    </section>
  </div>
}
