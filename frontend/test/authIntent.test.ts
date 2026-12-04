import { expect, it } from 'vitest'
import { starterPacks } from '../src/data/starterPacks'
import { authPath, authSearch, parseAuthIntent, postAuthURL } from '../src/utils/authIntent'
import { safeAccountReturn } from '../src/api/accountAuth'

it.each(starterPacks)('preserves $id through both authentication entry points and account completion', pack => {
  const search = `?intent=pack&pack=${pack.id}&share=s%3AAbcd12345678`
  const intent = parseAuthIntent(search)
  expect(intent).toEqual({ kind: 'pack', returnTo: '/feeds', pack: pack.id, shareRef: 's:Abcd12345678' })
  expect(authSearch(intent)).toBe(search)
  expect(authPath('login', intent)).toBe(`/login${search}`)
  expect(authPath('register', intent)).toBe(`/register${search}`)
  expect(postAuthURL(intent)).toBe(`/feeds?pack=${pack.id}`)
  expect(safeAccountReturn(postAuthURL(intent))).toBe(`/feeds?pack=${pack.id}`)
})

it.each(['?intent=pack', '?intent=pack&pack=', '?intent=pack&pack=unknown', '?intent=pack&pack=engineering&pack=engineering', '?intent=pack&intent=use&pack=chinese', '?intent=pack&pack=%ZZ', '?intent=pack&pack=chinese%00', '?intent=pack&pack=../chinese', '?intent=pack&pack=Engineering'])('fails closed for %s', search => {
  expect(parseAuthIntent(search)).toEqual({ kind: 'use', returnTo: '/articles' })
})
