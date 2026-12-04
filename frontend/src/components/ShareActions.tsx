import { useEffect, useRef, useState } from 'react'
import { QRCodeSVG } from 'qrcode.react'
import UiIcon from './UiIcon'
import { buildXIntentURL, buildXPostText, type XPostInput } from '../utils/xShare'

type Props = XPostInput & { copyLink?: boolean; xAsButton?: boolean }

function XLogo() {
  return <svg viewBox="0 0 24 24" width="18" height="18" fill="currentColor" aria-hidden="true" focusable="false">
    <path d="M18.901 1.153h3.68l-8.04 9.19L24 22.846h-7.406l-5.8-7.584-6.64 7.584H.47l8.6-9.835L0 1.154h7.594l5.243 6.932 6.064-6.933ZM17.61 20.644h2.039L6.486 3.24H4.298L17.61 20.644Z" />
  </svg>
}

function WeChatLogo() {
  return <svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinejoin="round" aria-hidden="true" focusable="false">
    <path d="M13.8 9.1c1.1-.2 2.1-.1 3.1.1C16.5 5.7 13.2 3 9.2 3 4.9 3 1.5 5.9 1.5 9.5c0 2 1.1 3.8 2.9 5l-.8 2.8 3.1-1.6c.7.2 1.5.3 2.2.3" />
    <path d="M22.5 14.8c0-3.1-2.9-5.6-6.5-5.6s-6.5 2.5-6.5 5.6 2.9 5.6 6.5 5.6c.7 0 1.4-.1 2-.3l2.6 1.4-.6-2.4c1.5-1 2.5-2.6 2.5-4.3Z" />
    <g fill="currentColor" stroke="none">
      <circle cx="6.5" cy="7.7" r="1" /><circle cx="11.8" cy="7.7" r="1" />
      <circle cx="13.7" cy="13.4" r=".9" /><circle cx="18.3" cy="13.4" r=".9" />
    </g>
  </svg>
}

export default function ShareActions({ copyLink = true, xAsButton = false, ...input }: Props) {
  const text = buildXPostText(input)
  const [message, setMessage] = useState('')
  const [fallback, setFallback] = useState('')
  const [wechat, setWechat] = useState(false)
  const [busy, setBusy] = useState(false)
  const mounted = useRef(true)
  const sharing = useRef(false)
  const textarea = useRef<HTMLTextAreaElement>(null)
  useEffect(() => { mounted.current = true; return () => { mounted.current = false } }, [])
  useEffect(() => { if (fallback) { textarea.current?.focus(); textarea.current?.select() } }, [fallback])

  const copy = async (value: string, linkOnly = false, hint = '') => {
    try {
      if (!navigator.clipboard?.writeText) throw new Error('clipboard unavailable')
      await navigator.clipboard.writeText(value)
      if (!mounted.current) return
      setFallback('')
      setMessage(hint || (linkOnly ? '链接已复制' : '分享文案已复制'))
    } catch {
      if (!mounted.current) return
      setFallback(value)
      setMessage('复制失败，请长按或选中文案手动复制')
    }
  }

  const share = async (toWechat: boolean) => {
    if (sharing.current) return
    sharing.current = true
    setBusy(true)
    setMessage('')
    setFallback('')
    setWechat(toWechat)
    try {
      if (!navigator.share) throw new Error('native share unavailable')
      // Do not await anything before share: iOS requires the original click activation.
      // Keep the WeChat handoff to one URL item. Its recipient picker belongs to
      // the native extension; sending mixed items needlessly complicates that path.
      // Full article copy remains available through the separate copy action.
      await navigator.share(toWechat ? { url: input.shareURL } : {
        title: text.split('\n')[0],
        text: text.endsWith(input.shareURL) ? text.slice(0, -input.shareURL.length).trim() : text,
        url: input.shareURL,
      })
    } catch (error) {
      if (!mounted.current || (error as { name?: string })?.name === 'AbortError') return
      setWechat(toWechat)
      await copy(text, false, toWechat ? '文案已复制，请切换到微信粘贴发送' : '当前无法使用系统分享，分享文案已复制')
    } finally {
      sharing.current = false
      if (mounted.current) setBusy(false)
    }
  }

  const intent = buildXIntentURL(text)
  return <div className="social-share">
    <div className="social-share-buttons">
      <button type="button" className="secondary btn-sm" aria-label="复制分享文案" title="复制分享文案" onClick={() => void copy(text)}><UiIcon name="copy" /></button>
      {copyLink && <button type="button" className="secondary btn-sm" aria-label="复制链接" title="复制链接" onClick={() => void copy(input.shareURL, true)}><UiIcon name="link" /></button>}
      {xAsButton
        ? <button type="button" className="secondary btn-sm" aria-label="分享到 X" title="分享到 X" onClick={() => window.open(intent, '_blank', 'noopener,noreferrer')}><XLogo /></button>
        : <a className="public-reader-x-cta" aria-label="分享到 X" title="分享到 X" href={intent} target="_blank" rel="noopener noreferrer"><XLogo /></a>}
      <button type="button" className="secondary btn-sm" aria-label="分享到微信" title="分享到微信" disabled={busy} onClick={() => void share(true)}><WeChatLogo /></button>
      <button type="button" className="secondary btn-sm" aria-label="更多分享" title="更多分享" disabled={busy} onClick={() => void share(false)}><UiIcon name="share" /></button>
    </div>
    {message && <p role="status" className="text-muted text-sm">{message}</p>}
    {wechat && <div className="wechat-share-help">
      <QRCodeSVG value={input.shareURL} size={180} marginSize={4} role="img" aria-label="微信扫码阅读文章" />
      <p>用微信扫一扫，打开文章后分享给好友；手机上可复制文案，切换到微信粘贴发送。</p>
      {/MicroMessenger/i.test(navigator.userAgent) && <p>也可以在微信内打开文章后，点击右上角「…」分享。</p>}
    </div>}
    {fallback && <textarea ref={textarea} aria-label="手动复制分享文案" rows={4} readOnly value={fallback} onFocus={event => event.currentTarget.select()} />}
  </div>
}
