import { useEffect, useRef, useState } from 'react'
import type { ReaderFontFamily } from '../hooks/useReaderSettings'
import { useBreakpoint } from '../hooks/useBreakpoint'
import UiIcon from './UiIcon'
import { prefersReducedMotion } from '../util/articleAnchorJump'
import './ReaderSettingsPanel.css'

export type TOCAutoOpenSetting = { enabled: boolean; onChange: (enabled: boolean) => void }

type Props = {
  focusTools?: boolean
  fontSize: number
  fontFamily: ReaderFontFamily
  codeWrap: boolean
  onFontSize: (n: number) => void
  onFontFamily: (f: ReaderFontFamily) => void
  onCodeWrap: (v: boolean) => void
  tocAutoOpen?: TOCAutoOpenSetting
}

export default function ReaderSettingsPanel({
  fontSize, fontFamily, codeWrap, onFontSize, onFontFamily, onCodeWrap, tocAutoOpen, focusTools = false,
}: Props) {
  const [open, setOpen] = useState(false)
  const [touchExpanded, setTouchExpanded] = useState(false)
  const bp = useBreakpoint()
  const ref = useRef<HTMLDivElement>(null)

  useEffect(() => {
    if (!open && !touchExpanded) return
    const onClick = (e: MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) { setOpen(false); setTouchExpanded(false) }
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.preventDefault()
      e.stopPropagation() // dismiss settings, not the enclosing article
      setOpen(false)
      setTouchExpanded(false)
      if (focusTools) ref.current?.querySelector<HTMLButtonElement>('.reader-tools-top')?.focus()
    }
    document.addEventListener('mousedown', onClick)
    document.addEventListener('keydown', onKey, true)
    return () => {
      document.removeEventListener('mousedown', onClick)
      document.removeEventListener('keydown', onKey, true)
    }
  }, [open, touchExpanded, focusTools])

  const body = (
    <>
      <div className="text-sm text-muted" style={{ marginBottom: 6 }}>字号</div>
      <div className="flex gap-2" style={{ marginBottom: 14 }}>
        <button className="btn-ghost btn-sm" onClick={() => onFontSize(fontSize - 1)} disabled={fontSize <= 12} style={{ flex: 1 }}>A−</button>
        <div style={{ flex: 2, padding: 4, textAlign: 'center', border: '1px solid var(--border)', borderRadius: 4, fontSize: 12 }}>
          {fontSize} px
        </div>
        <button className="btn-ghost btn-sm" onClick={() => onFontSize(fontSize + 1)} disabled={fontSize >= 24} style={{ flex: 1, fontSize: 14 }}>A+</button>
      </div>

      <div className="text-sm text-muted" style={{ marginBottom: 6 }}>字体</div>
      <div className="flex gap-2" style={{ marginBottom: 14 }}>
        <button
          className={fontFamily === 'sans' ? 'btn-sm' : 'btn-ghost btn-sm'}
          onClick={() => onFontFamily('sans')}
          style={{ flex: 1 }}
        >Sans</button>
        <button
          className={fontFamily === 'serif' ? 'btn-sm' : 'btn-ghost btn-sm'}
          onClick={() => onFontFamily('serif')}
          style={{ flex: 1, fontFamily: 'var(--font-serif)' }}
        >Serif</button>
      </div>

      <div className="text-sm text-muted" style={{ marginBottom: 6 }}>代码块自动换行</div>
      <div className="flex gap-2">
        <button
          className={!codeWrap ? 'btn-sm' : 'btn-ghost btn-sm'}
          onClick={() => onCodeWrap(false)}
          style={{ flex: 1 }}
        >横向滚动</button>
        <button
          className={codeWrap ? 'btn-sm' : 'btn-ghost btn-sm'}
          onClick={() => onCodeWrap(true)}
          style={{ flex: 1 }}
        >自动换行</button>
      </div>
      {tocAutoOpen && (
        <div style={{ marginTop: 14 }}>
          <label className="text-sm flex gap-2" style={{ alignItems: 'center', minHeight: 32 }}>
            <input
              type="checkbox"
              style={{ width: 'auto' }}
              checked={tocAutoOpen.enabled}
              onChange={event => tocAutoOpen.onChange(event.target.checked)}
              aria-describedby="reader-toc-auto-open-help"
            />
            滚动时自动展开目录
          </label>
          <p id="reader-toc-auto-open-help" className="text-sm text-muted" style={{ margin: '4px 0 0' }}>
            适用于所有文章。关闭后滚动不会展开目录，仍可点右侧细条手动展开。
          </p>
        </div>
      )}
    </>
  )

  const fab = (
    <button
      className="reader-settings-trigger"
      aria-expanded={open}
      onClick={() => setOpen(o => !o)}
      aria-label="阅读设置"
      title="阅读设置"
      style={{ width: 48, height: 48, borderRadius: '50%', padding: 0, fontWeight: 700 }}
    >Aa</button>
  )

  const top = focusTools && (
    <button type="button" className="reader-tools-top" aria-label="回到顶部" title="回到顶部 · 阅读设置"
      onClick={() => {
        if (window.matchMedia('(hover: none)').matches) setTouchExpanded(v => !v)
        const options = { top: 0, behavior: prefersReducedMotion() ? 'instant' : 'smooth' } as const
        ref.current?.closest('.workspace-reader')?.scrollTo(options)
        window.scrollTo(options)
      }}><UiIcon name="up" /></button>
  )
  const cluster = focusTools ? 'reader-focus-tools' : undefined

  if (bp === 'phone') {
    return (
      <div ref={ref} className={cluster} data-expanded={open || touchExpanded} style={{
        position: 'fixed',
        right: 16,
        bottom: 'var(--article-floating-bottom, calc(56px + env(safe-area-inset-bottom) + 16px))',
        zIndex: 1100,
      }}>
        {top}
        {fab}
        {open && (
          <>
            <div
              onClick={() => setOpen(false)}
              style={{ position: 'fixed', inset: 0, background: 'rgba(0,0,0,0.35)', zIndex: 1199 }}
            />
            <div
              role="dialog"
              aria-label="阅读设置"
              style={{
                position: 'fixed',
                left: 0, right: 0, bottom: 0,
                background: 'var(--surface)',
                borderTop: '1px solid var(--border)',
                borderTopLeftRadius: 16,
                borderTopRightRadius: 16,
                padding: '8px 16px calc(env(safe-area-inset-bottom) + 16px)',
                zIndex: 1200,
                boxShadow: '0 -4px 16px rgba(0,0,0,0.18)',
              }}
            >
              <div
                aria-hidden="true"
                style={{
                  width: 36, height: 4, borderRadius: 2,
                  background: 'var(--border)',
                  margin: '8px auto 14px',
                }}
              />
              {body}
            </div>
          </>
        )}
      </div>
    )
  }

  return (
    <div ref={ref} className={cluster} data-expanded={open || touchExpanded} style={{ position: 'fixed', right: 24, bottom: focusTools ? 'var(--article-floating-bottom, 88px)' : 24, zIndex: 1100 }}>
      {top}
      {fab}
      {open && (
        <div role="dialog" aria-label="阅读设置" style={{
          position: 'absolute',
          right: 0,
          bottom: focusTools ? 108 : 64,
          width: 240,
          background: 'var(--surface)',
          color: 'var(--fg)',
          border: '1px solid var(--border)',
          borderRadius: 10,
          padding: 14,
          boxShadow: '0 8px 24px rgba(0,0,0,0.18)',
        }}>
          {body}
        </div>
      )}
    </div>
  )
}
