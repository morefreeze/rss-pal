import { afterEach, expect, it, vi } from 'vitest'
import { api, createArticleShare } from '../src/api/client'

afterEach(() => vi.restoreAllMocks())

it('includes the selected summary history ID in the share request', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({ data: { id: 'share' } })
  expect(await createArticleShare(42, null, 421)).toEqual({ id: 'share' })
  expect(post).toHaveBeenCalledWith('/articles/42/shares', {
    expires_at: null,
    summary_history_id: 421,
  })
})

it('preserves the request body when no history version is selected', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({ data: {} })
  await createArticleShare(42, null)
  expect(post).toHaveBeenCalledWith('/articles/42/shares', { expires_at: null })
})
