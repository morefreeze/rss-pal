import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import ReaderSettingsPanel from '../src/components/ReaderSettingsPanel'

it('keeps focus settings open off-hover and consumes Escape before article navigation', () => {
  const navigate = vi.fn(), size = vi.fn()
  window.addEventListener('keydown', navigate)
  try {
    render(<ReaderSettingsPanel focusTools fontSize={16} fontFamily="sans" codeWrap={false}
      onFontSize={size} onFontFamily={vi.fn()} onCodeWrap={vi.fn()} />)
    const top = screen.getByRole('button', { name: '回到顶部' })
    fireEvent.click(screen.getByRole('button', { name: '阅读设置' }))
    fireEvent.mouseLeave(top.parentElement!)
    fireEvent.click(screen.getByRole('button', { name: 'A+' }))
    expect(size).toHaveBeenCalledWith(17)
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(navigate).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(top)
  } finally {
    window.removeEventListener('keydown', navigate)
  }
})
