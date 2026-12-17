import { render, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import RegisterPage from '../src/pages/RegisterPage'
import {
  clearPendingTryArticle,
  matchesPendingTryArticle,
  readPendingTryArticle,
  savePendingTryArticle,
} from '../src/utils/tryArticleHandoff'

const capturedReturnTo = vi.fn()

vi.mock('../src/api/client', () => ({
  getRegistrationConfig: vi.fn().mockResolvedValue({ available: true, site_key: 'k', provider: 'turnstile' }),
  register: vi.fn(),
}))

vi.mock('../src/api/accountAuth', () => ({
  getAuthMethods: vi.fn().mockResolvedValue({
    public_registration: true,
    legacy_password: false,
    email: true,
    qq: false,
    github: true,
    google: true,
    apple: false,
  }),
}))

vi.mock('../src/components/VerifiedAccountAccess', () => ({
  default: ({ returnTo }: { returnTo: string }) => {
    capturedReturnTo(returnTo)
    return <div data-testid="return-to">{returnTo}</div>
  },
}))

beforeEach(() => {
  clearPendingTryArticle()
  capturedReturnTo.mockReset()
})

describe('try-now article handoff', () => {
  it('saves, matches, expires, and rejects non-public URLs', () => {
    expect(savePendingTryArticle('http://127.0.0.1/secret')).toBe(false)
    expect(savePendingTryArticle('javascript:alert(1)')).toBe(false)
    expect(readPendingTryArticle()).toBeNull()

    const now = 1_700_000_000_000
    expect(savePendingTryArticle('https://example.com/long-post', now)).toBe(true)
    expect(readPendingTryArticle(now + 1000)).toBe('https://example.com/long-post')
    expect(matchesPendingTryArticle('https://example.com/long-post', now + 1000)).toBe(true)
    expect(matchesPendingTryArticle('https://example.com/other', now + 1000)).toBe(false)
    expect(readPendingTryArticle(now + 31 * 60 * 1000)).toBeNull()
  })

  it('upgrades generic /register to capture the pending try-now article across OAuth & email flows', async () => {
    savePendingTryArticle('https://example.com/deep-dive')
    render(
      <MemoryRouter initialEntries={['/register']}>
        <RegisterPage onLogin={vi.fn()} />
      </MemoryRouter>
    )
    await waitFor(() => expect(capturedReturnTo).toHaveBeenCalledWith('/capture?url=https%3A%2F%2Fexample.com%2Fdeep-dive'))
  })

  it('does not override an explicit pack or subscribe intent on /register', async () => {
    savePendingTryArticle('https://example.com/deep-dive')
    render(
      <MemoryRouter initialEntries={['/register?intent=pack&pack=chinese']}>
        <RegisterPage onLogin={vi.fn()} />
      </MemoryRouter>
    )
    await waitFor(() => expect(capturedReturnTo).toHaveBeenCalledWith('/feeds?pack=chinese'))
  })
})
