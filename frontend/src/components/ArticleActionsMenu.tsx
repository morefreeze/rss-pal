import UiIcon, { type UiIconName } from './UiIcon'
import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'

interface Props {
  onDelete: () => void
  actions?: { label: string; icon: UiIconName; onClick: () => void }[]
}

export default function ArticleActionsMenu({ onDelete, actions = [] }: Props) {
  const [open, setOpen] = useState(false)
  const rootRef = useRef<HTMLDivElement>(null)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const menuRef = useRef<HTMLDivElement>(null)
  const [position, setPosition] = useState<{ left: number; top: number; maxHeight?: number; maxWidth?: number }>({ left: 8, top: 8 })

  useLayoutEffect(() => {
    if (!open) return
    const updatePosition = () => {
      if (!triggerRef.current || !menuRef.current) return
      const anchor = triggerRef.current.getBoundingClientRect()
      const viewport = window.visualViewport
      const minLeft = (viewport?.offsetLeft ?? 0) + 8
      const minTop = (viewport?.offsetTop ?? 0) + 8
      const maxWidth = Math.max(0, (viewport?.width ?? window.innerWidth) - 16)
      const maxHeight = Math.max(0, (viewport?.height ?? window.innerHeight) - 16)
      // Apply the current limits before measuring, including when rotation
      // or browser zoom lets a previously constrained menu grow again.
      menuRef.current.style.maxWidth = `${maxWidth}px`
      menuRef.current.style.maxHeight = `${maxHeight}px`
      const panel = menuRef.current.getBoundingClientRect()
      const width = Math.min(panel.width, maxWidth)
      const height = Math.min(panel.height, maxHeight)
      const maxTop = minTop + maxHeight - height
      const below = anchor.bottom + 4
      setPosition({
        left: Math.max(minLeft, Math.min(anchor.right - width, minLeft + maxWidth - width)),
        top: Math.max(minTop, Math.min(below <= maxTop ? below : anchor.top - height - 4, maxTop)),
        maxWidth,
        maxHeight,
      })
    }
    updatePosition()
    window.addEventListener('resize', updatePosition)
    window.visualViewport?.addEventListener('resize', updatePosition)
    window.visualViewport?.addEventListener('scroll', updatePosition)
    return () => {
      window.removeEventListener('resize', updatePosition)
      window.visualViewport?.removeEventListener('resize', updatePosition)
      window.visualViewport?.removeEventListener('scroll', updatePosition)
    }
  }, [open])

  useEffect(() => {
    if (!open) return
    menuRef.current?.querySelector<HTMLButtonElement>('button')?.focus({ preventScroll: true })
    const onPointerDown = (e: PointerEvent) => {
      if (!rootRef.current?.contains(e.target as Node) && !menuRef.current?.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault()
        setOpen(false)
        triggerRef.current?.focus({ preventScroll: true })
      }
    }
    const onScroll = (e: Event) => {
      if (!(e.target instanceof Node) || !menuRef.current?.contains(e.target)) setOpen(false)
    }
    document.addEventListener('pointerdown', onPointerDown)
    document.addEventListener('keydown', onKey)
    window.addEventListener('scroll', onScroll, true)
    return () => {
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('keydown', onKey)
      window.removeEventListener('scroll', onScroll, true)
    }
  }, [open])

  return (
    <div ref={rootRef} style={{ position: 'relative', display: 'inline-block' }}>
      <button
        ref={triggerRef}
        type="button"
        className="secondary"
        onClick={() => setOpen(v => !v)}
        aria-haspopup="menu"
        aria-expanded={open}
        title="更多操作"
        aria-label="更多操作"
        style={{ fontSize: 13, padding: '4px 10px' }}
      >
        <UiIcon name="more" />
      </button>
      {open && createPortal(
        <div
          ref={menuRef}
          role="menu"
          style={{
            position: 'fixed',
            ...position,
            width: actions.length ? 180 : 140,
            overflowY: 'auto',
            overscrollBehavior: 'contain',
            background: 'var(--bg-elevated, white)',
            border: '1px solid var(--border, #e5e5e5)',
            borderRadius: 6,
            boxShadow: '0 6px 20px rgba(0,0,0,0.12)',
            zIndex: 1100,
            padding: 4,
          }}
        >
          {actions.map(action => <button key={action.label} type="button" role="menuitem"
            className="article-secondary-action" onClick={() => { setOpen(false); action.onClick() }}>
            <UiIcon name={action.icon} /> {action.label}
          </button>)}
          <button
            type="button"
            role="menuitem"
            onClick={() => {
              setOpen(false)
              onDelete()
            }}
            style={{
              display: 'block',
              width: '100%',
              minHeight: 44,
              textAlign: 'left',
              padding: '8px 12px',
              border: 'none',
              background: 'transparent',
              color: '#dc2626',
              fontSize: 14,
              cursor: 'pointer',
              borderRadius: 4,
            }}
            onMouseEnter={e => (e.currentTarget.style.background = 'rgba(220,38,38,0.08)')}
            onMouseLeave={e => (e.currentTarget.style.background = 'transparent')}
          >
            <UiIcon name="trash" /> 删除
          </button>
        </div>,
        document.body,
      )}
    </div>
  )
}
