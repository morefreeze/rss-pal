// @vitest-environment-options { "url": "https://r.morefreeze.top/" }
import { StrictMode } from 'react'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useNavigate } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import SharePage from '../src/pages/SharePage'
import { X_MAX_WEIGHT, xWeightedLength } from '../src/utils/xShare'

const axiosMock = vi.hoisted(() => ({ get: vi.fn() }))
const privateAPIMocks = vi.hoisted(() => ({
  getArticleTOC: vi.fn(),
  updateProgress: vi.fn(),
  recordReadDuration: vi.fn(),
  getArticleTags: vi.fn(),
  recordExploreArticleEvent: vi.fn(),
}))

vi.mock('axios', () => ({ default: axiosMock }))
vi.mock('../src/api/client', () => privateAPIMocks)

function sharedSnapshot(overrides: Record<string, unknown> = {}) {
  return {
    title: 'Shared title',
    url: 'https://source.example/post?from=share',
    feed_title: 'Source feed',
    published_at: '2026-09-08T01:02:03Z',
    word_count: 1234,
    reading_minutes: 6,
    summary_brief: 'Brief summary',
    summary_detailed: 'Detailed summary',
    content: '# Full body\n\n[Outbound](https://outside.example/read)',
    snapshotted_at: '2026-09-08T02:03:04Z',
    ...overrides,
  }
}

type ShareKind = 'long' | 'short'

const LIFECYCLE_CASES: Array<{
  kind: ShareKind
  initial: string
  first: string
  second: string
}> = [
  {
    kind: 'long',
    initial: '/share/stale_token',
    first: '/share/first',
    second: '/share/second',
  },
  {
    kind: 'short',
    initial: '/Aa0000000000',
    first: '/Dd3333333333',
    second: '/Ee4444444444',
  },
]

function NavigateToFresh({ kind }: { kind: ShareKind }) {
  const navigate = useNavigate()
  const freshPath = kind === 'short' ? '/Bb1111111111' : '/share/fresh_token'
  const missingPath = kind === 'short' ? '/Cc2222222222' : '/share/missing_token'
  return (
    <>
      <button onClick={() => navigate(freshPath)}>next token</button>
      <button onClick={() => navigate(missingPath)}>missing token</button>
    </>
  )
}

function renderSharePage(
  path = '/share/v1_token',
  withNavigator = false,
  strict = false,
  kind: ShareKind = 'long',
) {
  const tree = (
    <MemoryRouter initialEntries={[path]}>
      {withNavigator && <NavigateToFresh kind={kind} />}
      <Routes>
        <Route
          path={kind === 'short' ? '/:shortCode' : '/share/:token'}
          element={<SharePage kind={kind} />}
        />
      </Routes>
    </MemoryRouter>
  )
  return render(strict ? <StrictMode>{tree}</StrictMode> : tree)
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((onResolve, onReject) => {
    resolve = onResolve
    reject = onReject
  })
  return { promise, resolve, reject }
}

beforeEach(() => {
  window.history.replaceState({}, '', '/')
  axiosMock.get.mockReset()
  Object.values(privateAPIMocks).forEach(mock => mock.mockReset())
})

afterEach(() => {
  document.querySelectorAll('meta[name="referrer"]').forEach(meta => meta.remove())
})

describe('SharePage public reader', () => {
  it('exposes all five share icons with exact accessible names and hover hints', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot() })
    renderSharePage()
    await screen.findByRole('heading', { name: 'Shared title' })
    for (const name of ['复制分享文案', '复制链接', '分享到 X', '分享到微信', '更多分享']) {
      const control = screen.getByRole(name === '分享到 X' ? 'link' : 'button', { name, exact: true })
      expect(control.getAttribute('aria-label')).toBe(name)
      expect(control.getAttribute('title')).toBe(name)
      expect(control.querySelector('svg[aria-hidden="true"]')).not.toBeNull()
      expect(control.textContent).toBe('')
    }
  })

  it.each([null, '', '0001-01-01T00:00:00Z', 'invalid date'])('omits unknown publication dates (%s)', async published_at => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ published_at }) })
    const { container } = renderSharePage()
    await screen.findByRole('heading', { name: 'Shared title' })
    expect(container.querySelector('.public-reader-meta time')).toBeNull()
  })

  it('shows short video duration beside reading metrics on a public share', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ media_type:'video/youtube', media_duration_seconds:97 }) })
    renderSharePage()
    expect(await screen.findByText('视频 1:37')).toBeTruthy()
    expect(screen.getByText(/1,234 字 · 6 分钟/)).toBeTruthy()
  })

  it('renders source, published and reading metadata, both summaries, full markdown, and safe outbound links', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot() })
    renderSharePage()

    expect(await screen.findByRole('heading', { name: 'Shared title' })).toBeTruthy()
    expect(screen.getByText('Source feed')).toBeTruthy()
    expect(screen.getByText(/2026/)).toBeTruthy()
    expect(screen.getByText(/1,234 字/)).toBeTruthy()
    expect(screen.getByText(/6 分钟/)).toBeTruthy()
    expect(screen.getByText('Brief summary')).toBeTruthy()
    expect(screen.getByText('Detailed summary')).toBeTruthy()
    expect(screen.getByRole('heading', { name: 'Full body' })).toBeTruthy()

    expect(axiosMock.get).toHaveBeenCalledWith('/api/share/v1_token', { signal: expect.any(AbortSignal) })
    const original = screen.getByRole('link', { name: '阅读原文' })
    expect(original.getAttribute('href')).toBe('https://source.example/post?from=share')
    expect(original.getAttribute('target')).toBe('_blank')
    expect(original.getAttribute('rel')).toBe('noopener noreferrer')
    const markdownLink = screen.getByRole('link', { name: 'Outbound' })
    expect(markdownLink.getAttribute('target')).toBe('_blank')
    expect(markdownLink.getAttribute('rel')).toBe('noopener noreferrer')
  })

  it('encodes the route token and renders both same-origin authentication intents', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot() })
    renderSharePage('/share/token%2Fwith%20spaces')

    await screen.findByRole('link', { name: '使用 RSS Pal' })
    expect(screen.getByRole('link', { name: '使用 RSS Pal' }).getAttribute('href')).toBe(
      'https://rss.morefreeze.top/register?intent=use',
    )
    expect(screen.getByRole('link', { name: '订阅原始来源' }).getAttribute('href')).toBe(
      'https://rss.morefreeze.top/register?intent=subscribe&source=https%3A%2F%2Fsource.example%2Fpost%3Ffrom%3Dshare',
    )
    expect(axiosMock.get).toHaveBeenCalledWith('/api/share/token%2Fwith%20spaces', { signal: expect.any(AbortSignal) })
  })

  it('opens X with a ready canonical public-share post', async () => {
    window.history.replaceState({}, '', '/share/v1_token?utm_source=bad#article-section-001')
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        summary_brief: '**Brief summary** with [context](https://private.example/feed)',
        feed_url: 'https://feed.example/rss?token=feed-secret',
      }),
    })
    renderSharePage('/share/v1_token?utm_source=bad#article-section-001')

    const shareToX = await screen.findByRole('link', { name: '分享到 X' })
    expect(shareToX.getAttribute('target')).toBe('_blank')
    expect(shareToX.getAttribute('rel')).toBe('noopener noreferrer')

    const intent = new URL(shareToX.getAttribute('href')!)
    expect(intent.origin + intent.pathname).toBe('https://x.com/intent/post')
    const post = intent.searchParams.get('text')!
    expect(post).toContain('Shared title')
    expect(post).toContain('Brief summary with context')
    expect(post).toContain(`${window.location.origin}/share/v1_token`)
    expect(post).not.toContain('utm_source')
    expect(post).not.toContain('article-section')
    expect(post).not.toContain('private.example')
    expect(post).not.toContain('feed-secret')
    expect(xWeightedLength(post)).toBeLessThanOrEqual(X_MAX_WEIGHT)
  })

  it('builds authentication CTAs only from the public article URL and ignores private extra fields', async () => {
    const articleURL = 'https://article.example/public-post'
    const feedURL = 'https://feed.example/rss?token=feed-secret'
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        url: articleURL,
        feed_url: feedURL,
        editor_note: 'editor-note-secret',
      }),
    })
    const { container } = renderSharePage()

    expect((await screen.findByRole('link', { name: '阅读原文' })).getAttribute('href')).toBe(articleURL)
    expect(screen.getByRole('link', { name: '订阅原始来源' }).getAttribute('href')).toBe(
      `https://rss.morefreeze.top/register?intent=subscribe&source=${encodeURIComponent(articleURL)}`,
    )
    expect(container.textContent).not.toContain(feedURL)
    expect(container.textContent).not.toContain('editor-note-secret')
    expect(container.querySelector(`[href*="feed-secret"]`)).toBeNull()
  })

  it.each([
    'javascript:alert(1)',
    'data:text/html,bad',
    'file:///etc/passwd',
    'https://user:secret@source.example/post',
    'http://localhost/post',
    'http://localhost./post',
    'https://preview.localhost/post',
    'http://10.1.2.3/post',
    'http://127.0.0.1/post',
    'http://[::1]/post',
    'https://8.8.8.8/post',
    'https://[2606:4700:4700::1111]/post',
  ])('never makes an unsafe source URL clickable or forwards it to subscribe: %s', async sourceURL => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        url: sourceURL,
        media_url: '/api/media/youtube/private-ticket',
        media_type: 'video/youtube',
      }),
    })
    renderSharePage()

    await screen.findByRole('heading', { name: 'Shared title' })
    expect(screen.queryByRole('link', { name: '阅读原文' })).toBeNull()
    expect(screen.queryByRole('link', { name: '前往原网站播放' })).toBeNull()
    expect(screen.queryByRole('link', { name: '订阅原始来源' })).toBeNull()
    expect(screen.getByRole('link', { name: '免费使用 RSS Pal' }).getAttribute('href')).toBe(
      'https://rss.morefreeze.top/register?intent=use',
    )
  })

  it('trims a safe source URL before rendering and preserving its subscribe intent', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ url: '  HTTPS://source.example/post  ' }) })
    renderSharePage()

    expect((await screen.findByRole('link', { name: '阅读原文' })).getAttribute('href')).toBe(
      'HTTPS://source.example/post',
    )
    expect(screen.getByRole('link', { name: '订阅原始来源' }).getAttribute('href')).toBe(
      `https://rss.morefreeze.top/register?intent=subscribe&source=${encodeURIComponent('HTTPS://source.example/post')}`,
    )
  })

  it('does not forward an oversized source value into the authentication intent', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ url: `https://source.example/${'x'.repeat(2049)}` }) })
    renderSharePage()

    const use = await screen.findByRole('link', { name: '免费使用 RSS Pal' })
    expect(use.getAttribute('href')).toBe('https://rss.morefreeze.top/register?intent=use')
    expect(screen.queryByRole('link', { name: '订阅原始来源' })).toBeNull()
  })

  it('limits the encoded subscription source and does not double-encode a normal source', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ url: `https://source.example/${'中'.repeat(2000)}` }) })
    const oversized = renderSharePage()
    expect((await screen.findByRole('link', { name: '免费使用 RSS Pal' })).getAttribute('href')).toBe(
      'https://rss.morefreeze.top/register?intent=use',
    )
    expect(screen.queryByRole('link', { name: '订阅原始来源' })).toBeNull()
    oversized.unmount()

    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ url: 'https://source.example/文章?q=阅读' }) })
    renderSharePage()
    const normal = await screen.findByRole('link', { name: '订阅原始来源' })
    expect(normal.getAttribute('href')).toBe(
      `https://rss.morefreeze.top/register?intent=subscribe&source=${encodeURIComponent('https://source.example/文章?q=阅读')}`,
    )
    expect(normal.getAttribute('href')).not.toContain('%25E6')
  })

  it('opens public summary links safely while preserving internal article-anchor navigation', async () => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        summary_brief: '[Brief external](https://brief.example/read) [Jump](#article-section-001)',
        summary_detailed: '[Detailed external](https://detailed.example/read)',
      }),
    })
    renderSharePage()

    const brief = await screen.findByRole('link', { name: 'Brief external' })
    const detailed = screen.getByRole('link', { name: 'Detailed external' })
    for (const link of [brief, detailed]) {
      expect(link.getAttribute('target')).toBe('_blank')
      expect(link.getAttribute('rel')).toBe('noopener noreferrer')
    }
    const internal = screen.getByRole('link', { name: '跳转原文' })
    expect(internal.getAttribute('href')).toBe('#article-section-001')
    expect(internal.getAttribute('target')).toBeNull()
    expect(internal.getAttribute('rel')).toBeNull()
  })

  it('uses VideoEmbed for a public stored YouTube embed', async () => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        media_url: 'https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ?start=12',
        media_type: 'video/youtube',
      }),
    })
    renderSharePage()

    const frame = await screen.findByTitle('youtube video dQw4w9WgXcQ')
    expect(frame.getAttribute('src')).toContain('https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ')
    expect(frame.getAttribute('referrerpolicy')).toBe('no-referrer')
  })

  it('uses the RSS Pal relay for Lenny Substack podcast enclosures on a public share', async () => {
    const mediaURL = 'https://api.substack.com/feed/podcast/224221477/e714fff25978e0a4d943e3d0fd317f24.mp3'
    const sourceURL = 'https://www.lennysnewsletter.com/p/claude-code-obsidian-my-familys-ai'
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ url: sourceURL, media_url: mediaURL, media_type: 'audio/mpeg' }) })
    const { container } = renderSharePage()
    await screen.findByText('音频节目')
    const relay = new URL(container.querySelector('audio')!.src)
    expect(relay.origin).toBe('https://rss.morefreeze.top')
    expect(relay.pathname).toBe('/api/proxy/media')
    expect(relay.searchParams.get('url')).toBe(mediaURL)
    expect(relay.searchParams.get('source')).toBe(sourceURL)
  })

  it('uses a native audio element for public http(s) audio', async () => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        media_url: 'https://media.example/episode.mp3',
        media_type: 'audio/mpeg',
        media_duration_seconds: 125,
      }),
    })
    const { container } = renderSharePage()

    await screen.findByRole('heading', { name: 'Shared title' })
    const audio = container.querySelector('audio')
    expect(audio?.getAttribute('src')).toBe('https://media.example/episode.mp3')
    expect(audio?.hasAttribute('controls')).toBe(true)
    expect(audio?.getAttribute('preload')).toBe('none')
    expect(screen.getByText('2分05秒')).toBeTruthy()
  })

  it.each([
    'http://localhost/episode.mp3',
    'http://localhost./episode.mp3',
    'https://media.localhost/episode.mp3',
    'http://0.0.0.0/episode.mp3',
    'http://10.1.2.3/episode.mp3',
    'http://100.64.0.1/episode.mp3',
    'http://127.0.0.1/episode.mp3',
    'http://169.254.1.2/episode.mp3',
    'http://172.16.1.2/episode.mp3',
    'http://192.168.1.2/episode.mp3',
    'http://2130706433/episode.mp3',
    'http://[::1]/episode.mp3',
    'http://[fe80::1]/episode.mp3',
    'http://[fc00::1]/episode.mp3',
    'http://[fd00::1]/episode.mp3',
    'https://rss.example/api%2Fmedia%2Fyoutube%2Fprivate-ticket',
    'https://rss.example/api%252Fmedia%252Fyoutube%252Fprivate-ticket',
    'https://rss.example/bad%ZZpath/episode.mp3',
  ])('does not preload non-public or encoded private media: %s', async mediaURL => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ media_url: mediaURL, media_type: 'audio/mpeg' }) })
    const { container } = renderSharePage()

    await screen.findByRole('heading', { name: 'Shared title' })
    expect(container.querySelector('audio,video,iframe')).toBeNull()
    expect(screen.getByText('前往原网站播放')).toBeTruthy()
  })

  it.each([
    ['HTTP://media.example/episode.mp3', 'http://media.example/episode.mp3'],
    ['  https://media.example/episode.mp3  ', 'https://media.example/episode.mp3'],
  ])('accepts and normalizes public audio URL %s', async (mediaURL, expected) => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({ media_url: mediaURL, media_type: 'audio/mpeg' }),
    })
    const { container } = renderSharePage()

    await screen.findByRole('heading', { name: 'Shared title' })
    expect(container.querySelector('audio')?.getAttribute('src')).toBe(expected)
  })

  it.each([
    ['/api/media/youtube/private-ticket', 'video/youtube'],
    ['/local/media.mp3', 'audio/mpeg'],
    ['file:///etc/passwd', 'audio/mpeg'],
    ['javascript:alert(1)', 'audio/mpeg'],
    ['data:audio/mpeg;base64,AAAA', 'audio/mpeg'],
    ['blob:https://source.example/id', 'audio/mpeg'],
    ['//media.example/episode.mp3', 'audio/mpeg'],
    ['https://user:secret@media.example/episode.mp3', 'audio/mpeg'],
    ['https://rss.example/api/media/youtube/private-ticket', 'audio/mpeg'],
  ])('replaces non-public media %s with an origin link and no playback surface', async (mediaURL, mediaType) => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({ media_url: mediaURL, media_type: mediaType }),
    })
    const { container } = renderSharePage()

    const fallback = await screen.findByRole('link', { name: '前往原网站播放' })
    expect(fallback.getAttribute('href')).toBe('https://source.example/post?from=share')
    expect(fallback.getAttribute('target')).toBe('_blank')
    expect(fallback.getAttribute('rel')).toBe('noopener noreferrer')
    expect(container.querySelector('video,audio,iframe')).toBeNull()
  })

  it('never calls progress, preference, event, or tag APIs', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot() })
    renderSharePage()
    await screen.findByRole('heading', { name: 'Full body' })

    expect(privateAPIMocks.updateProgress).not.toHaveBeenCalled()
    expect(privateAPIMocks.recordReadDuration).not.toHaveBeenCalled()
    expect(privateAPIMocks.getArticleTags).not.toHaveBeenCalled()
    expect(privateAPIMocks.recordExploreArticleEvent).not.toHaveBeenCalled()
  })

  it('opens a ready 140-weight X post from one exact short share URL', async () => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        title: '中文标题',
        summary_brief: `这是一个超长中文摘要前缀${'摘要内容'.repeat(100)}`,
      }),
    })
    renderSharePage('/Aa0000000000?utm_source=bad#article-section-001', false, false, 'short')

    const shareToX = await screen.findByRole('link', { name: '分享到 X' })
    expect(axiosMock.get).toHaveBeenCalledWith('/api/s/Aa0000000000', {
      signal: expect.any(AbortSignal),
    })
    expect(fireEvent.click(shareToX)).toBe(true)
    const intent = new URL(shareToX.getAttribute('href')!)
    expect(intent.origin + intent.pathname).toBe('https://x.com/intent/post')
    const post = intent.searchParams.get('text')!
    expect(post).toContain('中文标题')
    expect(post).toContain('这是一个超长中文摘要前缀')
    expect(post).toContain('https://r.morefreeze.top/Aa0000000000')
    expect(post.endsWith('https://r.morefreeze.top/Aa0000000000')).toBe(true)
    expect(post).not.toContain('utm_source')
    expect(post).not.toContain('article-section')
    expect(xWeightedLength(post)).toBeLessThanOrEqual(X_MAX_WEIGHT)
  })

  it.each([
    'A'.repeat(11),
    'A'.repeat(13),
    'Aa00000_0000',
  ])('rejects an invalid short code before making a request: %s', async shortCode => {
    renderSharePage(`/${shortCode}`, false, false, 'short')

    expect(await screen.findByText('分享链接无效或已过期')).toBeTruthy()
    expect(screen.getByRole('link', { name: '了解 RSS Pal' }).getAttribute('href')).toBe('https://rss.morefreeze.top/')
    expect(screen.getByRole('link', { name: '免费开始使用' }).getAttribute('href')).toBe('https://rss.morefreeze.top/register')
    expect(axiosMock.get).not.toHaveBeenCalled()
  })

  it.each(LIFECYCLE_CASES)('shows the exact unavailable message without retry for a $kind 404', async ({ kind, initial }) => {
    axiosMock.get.mockRejectedValue({ response: { status: 404 } })
    renderSharePage(initial, false, false, kind)

    expect(await screen.findByText('分享链接无效或已过期')).toBeTruthy()
    expect(screen.getByRole('link', { name: '了解 RSS Pal' }).getAttribute('href')).toBe('https://rss.morefreeze.top/')
    expect(screen.getByRole('link', { name: '免费开始使用' }).getAttribute('href')).toBe('https://rss.morefreeze.top/register')
    expect(screen.queryByRole('button', { name: '重试' })).toBeNull()
  })

  it.each(LIFECYCLE_CASES.flatMap(({ kind, initial }) => [
    { kind, initial, failure: 'network', error: new Error('network') },
    { kind, initial, failure: '500', error: { response: { status: 500 } } },
  ]))('offers retry after a $kind $failure failure and can recover', async ({ kind, initial, error }) => {
    axiosMock.get
      .mockRejectedValueOnce(error)
      .mockResolvedValueOnce({ data: sharedSnapshot() })
    renderSharePage(initial, false, false, kind)

    fireEvent.click(await screen.findByRole('button', { name: '重试' }))
    expect(await screen.findByRole('heading', { name: 'Shared title' })).toBeTruthy()
    expect(axiosMock.get).toHaveBeenCalledTimes(2)
  })

  it.each(LIFECYCLE_CASES)('does not let a stale $kind response replace the newer snapshot', async ({ kind, initial }) => {
    const stale = deferred<{ data: ReturnType<typeof sharedSnapshot> }>()
    const fresh = deferred<{ data: ReturnType<typeof sharedSnapshot> }>()
    axiosMock.get
      .mockReturnValueOnce(stale.promise)
      .mockReturnValueOnce(fresh.promise)
    renderSharePage(initial, true, false, kind)

    fireEvent.click(screen.getByRole('button', { name: 'next token' }))
    fresh.resolve({ data: sharedSnapshot({ title: 'Fresh title' }) })
    expect(await screen.findByRole('heading', { name: 'Fresh title' })).toBeTruthy()

    stale.resolve({ data: sharedSnapshot({ title: 'Stale title' }) })
    await act(async () => { await stale.promise })
    expect(screen.queryByRole('heading', { name: 'Stale title' })).toBeNull()
    expect(screen.getByRole('heading', { name: 'Fresh title' })).toBeTruthy()
  })

  it.each(LIFECYCLE_CASES)('aborts an obsolete $kind request without showing retry state', async ({ kind, initial }) => {
    const obsolete = deferred<{ data: ReturnType<typeof sharedSnapshot> }>()
    const fresh = deferred<{ data: ReturnType<typeof sharedSnapshot> }>()
    axiosMock.get
      .mockReturnValueOnce(obsolete.promise)
      .mockReturnValueOnce(fresh.promise)
    renderSharePage(initial, true, false, kind)
    const obsoleteSignal = axiosMock.get.mock.calls[0]?.[1]?.signal as AbortSignal | undefined

    fireEvent.click(screen.getByRole('button', { name: 'next token' }))
    expect(obsoleteSignal?.aborted).toBe(true)
    obsolete.reject(new Error('canceled'))
    await act(async () => { await obsolete.promise.catch(() => undefined) })
    expect(screen.queryByRole('button', { name: '重试' })).toBeNull()

    fresh.resolve({ data: sharedSnapshot({ title: 'Fresh after cancel' }) })
    expect(await screen.findByRole('heading', { name: 'Fresh after cancel' })).toBeTruthy()
  })

  it.each(LIFECYCLE_CASES)('uses a reentrant head lease across two mounted $kind share pages and restores every original meta', async ({ kind, first: firstPath, second: secondPath }) => {
    document.title = 'Original title'
    const firstMeta = document.createElement('meta')
    firstMeta.name = 'referrer'
    firstMeta.content = 'origin'
    const secondMeta = document.createElement('meta')
    secondMeta.name = 'referrer'
    document.head.append(firstMeta, secondMeta)
    axiosMock.get
      .mockResolvedValueOnce({ data: sharedSnapshot({ title: 'First owner' }) })
      .mockResolvedValueOnce({ data: sharedSnapshot({ title: 'Second owner' }) })

    const first = renderSharePage(firstPath, false, false, kind)
    const second = renderSharePage(secondPath, false, false, kind)
    await waitFor(() => expect(document.title).toBe('Second owner - RSS Pal'))
    expect(firstMeta.content).toBe('no-referrer')
    expect(secondMeta.content).toBe('no-referrer')

    first.unmount()
    expect(document.title).toBe('Second owner - RSS Pal')
    expect(firstMeta.content).toBe('no-referrer')
    expect(secondMeta.content).toBe('no-referrer')

    second.unmount()
    expect(document.title).toBe('Original title')
    expect(firstMeta.getAttribute('content')).toBe('origin')
    expect(secondMeta.hasAttribute('content')).toBe(false)
  })

  it.each(LIFECYCLE_CASES)('resets a loaded $kind article title when navigation starts and keeps it generic after 404', async ({ kind, initial }) => {
    axiosMock.get
      .mockResolvedValueOnce({ data: sharedSnapshot({ title: 'Previous article' }) })
      .mockRejectedValueOnce({ response: { status: 404 } })
    renderSharePage(initial, true, false, kind)
    await waitFor(() => expect(document.title).toBe('Previous article - RSS Pal'))

    fireEvent.click(screen.getByRole('button', { name: 'missing token' }))
    expect(document.title).toBe('RSS Pal')
    expect(await screen.findByText('分享链接无效或已过期')).toBeTruthy()
    expect(screen.getByRole('link', { name: '了解 RSS Pal' }).getAttribute('href')).toBe('https://rss.morefreeze.top/')
    expect(screen.getByRole('link', { name: '免费开始使用' }).getAttribute('href')).toBe('https://rss.morefreeze.top/register')
    expect(document.title).toBe('RSS Pal')
  })

  it.each(LIFECYCLE_CASES)('keeps the $kind head lease balanced and aborts pending work under StrictMode', async ({ kind, initial }) => {
    document.title = 'Strict baseline'
    const pending = deferred<{ data: ReturnType<typeof sharedSnapshot> }>()
    axiosMock.get.mockReturnValue(pending.promise)
    const view = renderSharePage(initial, false, true, kind)
    const calls = axiosMock.get.mock.calls
    const activeSignal = calls[calls.length - 1]?.[1]?.signal as AbortSignal | undefined

    expect(document.querySelectorAll('meta[name="referrer"]')).toHaveLength(1)
    expect(document.querySelector('meta[name="referrer"]')?.getAttribute('content')).toBe('no-referrer')
    view.unmount()
    expect(activeSignal?.aborted).toBe(true)
    expect(document.querySelector('meta[name="referrer"]')).toBeNull()
    expect(document.title).toBe('Strict baseline')

    pending.reject(new Error('canceled'))
    await act(async () => { await pending.promise.catch(() => undefined) })
  })

  it('blocks unsafe markdown link protocols and never emits unsafe media src values', async () => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        content: '[bad](javascript:alert(1))',
        media_url: 'file:///etc/passwd',
        media_type: 'audio/mpeg',
      }),
    })
    const { container } = renderSharePage()

    await screen.findByRole('heading', { name: 'Shared title' })
    expect(container.querySelector('a[href^="javascript:"]')).toBeNull()
    expect(container.querySelector('audio[src^="file:"],video[src^="file:"],iframe[src^="file:"]')).toBeNull()
  })

  it.each(LIFECYCLE_CASES)('installs $kind no-referrer metadata and restores an existing value plus the document title', async ({ kind, initial }) => {
    const meta = document.createElement('meta')
    meta.name = 'referrer'
    meta.content = 'origin'
    document.head.append(meta)
    document.title = 'Before share'
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot() })

    const view = renderSharePage(initial, false, false, kind)
    await waitFor(() => expect(document.title).toBe('Shared title - RSS Pal'))
    expect(meta.content).toBe('no-referrer')

    view.unmount()
    expect(document.title).toBe('Before share')
    expect(meta.isConnected).toBe(true)
    expect(meta.content).toBe('origin')
  })

  it.each(LIFECYCLE_CASES)('removes a created $kind referrer element and ignores a late response after unmount', async ({ kind, initial }) => {
    const response = deferred<{ data: ReturnType<typeof sharedSnapshot> }>()
    axiosMock.get.mockReturnValue(response.promise)
    document.title = 'Before late response'

    const view = renderSharePage(initial, false, false, kind)
    expect(document.querySelector('meta[name="referrer"]')?.getAttribute('content')).toBe('no-referrer')
    view.unmount()
    expect(document.querySelector('meta[name="referrer"]')).toBeNull()
    expect(document.title).toBe('Before late response')

    response.resolve({ data: sharedSnapshot({ title: 'Too late' }) })
    await act(async () => { await response.promise })
    expect(document.title).toBe('Before late response')
  })
})

it('places exactly one share toolbar at the beginning, before the article title', async () => {
  axiosMock.get.mockResolvedValueOnce({data: sharedSnapshot()})
  renderSharePage()
  const copy = await screen.findByRole('button', {name: '复制分享文案'})
  const heading = screen.getByRole('heading', {name: 'Shared title'})
  expect(copy.compareDocumentPosition(heading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(screen.getAllByRole('button', {name: '分享到微信'})).toHaveLength(1)
  expect(document.querySelector('.public-reader-actions .social-share')).toBeNull()
  expect(screen.getByRole('link', {name: '阅读原文'})).toBeTruthy()
})

it.each(['long', 'short'] as const)('shows the share creator above the title on %s links', async kind => {
 axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ sharer_name: '爱读书的人' }) })
 localStorage.setItem('user', JSON.stringify({ id: 777, nickname: '当前访问者' }))
 renderSharePage(kind === 'short' ? '/Aa0000000000' : '/share/v1_token', false, false, kind)
 const attribution = await screen.findByText('来自 爱读书的人 的分享')
 const heading = screen.getByRole('heading', { name: 'Shared title' })
 expect(attribution.compareDocumentPosition(heading) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
 expect(screen.queryByText('来自 当前访问者 的分享')).toBeNull()
 localStorage.removeItem('user')
})
it('renders HTML in share names as plain text', async () => {
 axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ sharer_name: '<img src=x onerror=alert(1)>' }) })
 renderSharePage()
 expect(await screen.findByText('来自 <img src=x onerror=alert(1)> 的分享')).toBeTruthy()
 expect(document.querySelector('img[src="x"]')).toBeNull()
})

it.each(['admin', ' Admin ', '', '   ', null, undefined])('hides empty or default admin sharer names (%s)', async sharer_name => {
  axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ sharer_name }) })
  renderSharePage()
  await screen.findByRole('heading', { name: 'Shared title' })
  expect(screen.queryByText(/^来自 .* 的分享$/)).toBeNull()
})

it.each(['morefreeze', '爱读书的人', ' morefreeze '])('displays a trimmed personal sharer name (%s)', async sharer_name => {
  axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ sharer_name }) })
  renderSharePage()
  const attribution = await screen.findByText(`来自 ${sharer_name.trim()} 的分享`)
  expect(attribution.textContent).toBe(`来自 ${sharer_name.trim()} 的分享`)
})

it.each([
  { feed_title: '⭐ 网摘', url: 'https://source.example/post?from=share' },
  { feed_title: ' 网摘 ', url: 'https://source.example/post?from=share' },
  { feed_title: ' ⭐ 网摘 ', url: 'https://mp.weixin.qq.com/s/zoS7GlReWPhfCjENGxXCdg' },
  { feed_title: 'Source feed', url: 'https://mp.weixin.qq.com/s/zoS7GlReWPhfCjENGxXCdg' },
  { feed_title: 'Source feed', url: 'https://NEWS.MP.WEIXIN.QQ.COM./s/example' },
])('offers use intent for non-subscribable shares while retaining the original ($feed_title, $url)', async article => {
  axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ ...article, registration_allowed: true }) })
  renderSharePage('/Aa0000000000', false, false, 'short')
  const primary = await screen.findByRole('link', { name: '免费使用 RSS Pal' })
  const expected = 'https://rss.morefreeze.top/register?intent=use&share=s%3AAa0000000000'
  expect(primary.classList.contains('public-reader-primary-cta')).toBe(true)
  expect(primary.getAttribute('href')).toBe(expected)
  expect(screen.getByRole('link', { name: '已有账号？登录' }).getAttribute('href')).toBe(expected.replace('/register?', '/login?'))
  expect(screen.getByRole('link', { name: '使用 RSS Pal' }).getAttribute('href')).toBe(expected)
  expect(screen.getByRole('link', { name: '阅读原文' }).getAttribute('href')).toBe(article.url)
  expect(screen.queryByRole('link', { name: '免费订阅此来源' })).toBeNull()
  expect(screen.queryByRole('link', { name: '订阅原始来源' })).toBeNull()
  expect(screen.getByText('用 RSS Pal 收藏长文、订阅你关注的博客和网站，自动抓取全文并提炼中文要点。')).toBeTruthy()
})

it.each(['https://mp.weixin.qq.com.example/post', 'https://notmp.weixin.qq.com/post'])('keeps subscribe intent for unrelated hostnames (%s)', async url => {
  axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ url }) })
  renderSharePage()
  const primary = await screen.findByRole('link', { name: '免费订阅此来源' })
  expect(new URL(primary.getAttribute('href')!).searchParams.get('intent')).toBe('subscribe')
  expect(screen.getByRole('link', { name: '订阅原始来源' }).getAttribute('href')).toBe(primary.getAttribute('href'))
})

it.each(['long', 'short'] as const)('places the registration card after the summary and preserves the %s invitation in both auth paths', async kind => {
  const id = kind === 'short' ? 'Aa0000000000' : 'Abcd1234'
  axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ registration_allowed: true }) })
  renderSharePage(kind === 'short' ? `/${id}` : `/share/${id}`, false, false, kind)
  const primary = await screen.findByRole('link', { name: '免费订阅此来源' })
  const card = screen.getByRole('complementary', { name: '用 RSS Pal 阅读' })
  expect(screen.getByText('Detailed summary').compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(card.compareDocumentPosition(screen.getByRole('heading', { name: 'Full body' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  const register = new URL(primary.getAttribute('href')!)
  const login = new URL(screen.getByRole('link', { name: '已有账号？登录' }).getAttribute('href')!)
  expect(register.origin).toBe('https://rss.morefreeze.top')
  expect(register.pathname).toBe('/register')
  expect(login.origin).toBe(register.origin)
  expect(login.pathname).toBe('/login')
  expect(login.search).toBe(register.search)
  expect(register.searchParams.get('intent')).toBe('subscribe')
  expect(register.searchParams.get('source')).toBe('https://source.example/post?from=share')
  expect(register.searchParams.get('share')).toBe(`${kind === 'short' ? 's' : 't'}:${id}`)
  expect(register.searchParams.has('next')).toBe(false)
  expect(screen.getByRole('link', { name: '订阅原始来源' }).getAttribute('href')).toBe(register.href)
  const use = new URL(screen.getByRole('link', { name: '免费使用 RSS Pal' }).getAttribute('href')!)
  expect(use.pathname).toBe('/register')
  expect(use.searchParams.get('intent')).toBe('use')
  expect(use.searchParams.get('share')).toBe(register.searchParams.get('share'))
  expect(screen.getByRole('link', { name: '使用 RSS Pal' }).getAttribute('href')).toBe(use.href)
})

it('places the use CTA directly after the heading when summary and safe source are absent', async () => {
  axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ summary_brief: '', summary_detailed: '', url: 'javascript:alert(1)', registration_allowed: true }) })
  renderSharePage('/Aa0000000000', false, false, 'short')
  const primary = await screen.findByRole('link', { name: '免费使用 RSS Pal' })
  const card = screen.getByRole('complementary', { name: '用 RSS Pal 阅读' })
  expect(card.previousElementSibling?.classList.contains('public-reader-heading')).toBe(true)
  // The body now sits in the outline/dock wrapper, whose first child is the
  // article content card itself.
  const doc = card.nextElementSibling
  expect(doc?.classList.contains('public-reader-doc')).toBe(true)
  expect(doc?.firstElementChild?.classList.contains('public-reader-content')).toBe(true)
  const expected = 'https://rss.morefreeze.top/register?intent=use&share=s%3AAa0000000000'
  expect(primary.getAttribute('href')).toBe(expected)
  expect(screen.getByRole('link', { name: '已有账号？登录' }).getAttribute('href')).toBe(expected.replace('/register?', '/login?'))
  expect(screen.queryByRole('link', { name: '免费订阅此来源' })).toBeNull()
  expect(screen.queryByRole('link', { name: '订阅原始来源' })).toBeNull()
})

const SHARE_TOC_BODY = [
  '## 第一节',
  '',
  '第一段正文。',
  '',
  '## 第二节',
  '',
  '第二段正文。',
  '',
  '## 第三节',
  '',
  '第三段正文。',
].join('\n')

describe('SharePage table of contents', () => {
  const setViewport = (width: number) => {
    Object.defineProperty(window, 'innerWidth', { value: width, configurable: true })
    window.dispatchEvent(new Event('resize'))
  }

  beforeEach(() => {
    window.localStorage.clear()
    // jsdom has no layout: jumping must not throw, and the call is the assertion.
    HTMLElement.prototype.scrollIntoView = vi.fn()
    Object.defineProperty(window, 'innerWidth', { value: 1024, configurable: true })
  })

  afterEach(() => {
    Object.defineProperty(window, 'innerWidth', { value: 1024, configurable: true })
  })

  it('prefers the server-cached outline and never asks for a derivation', async () => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        content: SHARE_TOC_BODY,
        toc: {
          entries: [
            { anchor: 'article-section-003', title: '服务端·第二节', level: 1 },
            { anchor: 'article-section-005', title: '服务端·第三节', level: 1 },
            { anchor: 'article-section-001', title: '服务端·第一节', level: 1 },
          ],
        },
      }),
    })
    renderSharePage('/Ab1111111111', false, false, 'short')
    const nav = await screen.findByRole('navigation', { name: '文章目录' })
    const items = nav.querySelectorAll('.toc-rail-item')
    expect([...items].map(item => item.textContent)).toEqual(['服务端·第二节', '服务端·第三节', '服务端·第一节'])
    // The share host is anonymous: the derive endpoint would be a 401 and would
    // spend the shared page limiter's budget.
    expect(privateAPIMocks.getArticleTOC).not.toHaveBeenCalled()
  })

  it('derives the outline from the frozen body when no cache is delivered', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ content: SHARE_TOC_BODY }) })
    renderSharePage('/Ac2222222222', false, false, 'short')
    const nav = await screen.findByRole('navigation', { name: '文章目录' })
    const items = [...nav.querySelectorAll('.toc-rail-item')]
    expect(items.map(item => item.textContent)).toEqual(['第一节', '第二节', '第三节'])
    // Derived anchors must line up with the ids the renderer assigned, or every
    // entry would be a dead link.
    expect([...items].map(item => item.getAttribute('title'))).toEqual(['第一节', '第二节', '第三节'])
    expect(document.getElementById('article-section-001')?.textContent).toBe('第一节')
    expect(document.getElementById('article-section-003')?.textContent).toBe('第二节')
    expect(privateAPIMocks.getArticleTOC).not.toHaveBeenCalled()
  })

  it('jumps and pulses the matching body block when an entry is clicked', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ content: SHARE_TOC_BODY }) })
    renderSharePage('/Ad3333333333', false, false, 'short')
    const nav = await screen.findByRole('navigation', { name: '文章目录' })
    const target = document.getElementById('article-section-003')!
    fireEvent.click(within(nav).getByRole('button', { name: '第二节' }))
    expect(target.classList.contains('article-anchor-highlight')).toBe(true)
    expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalled()
    expect(within(nav).getByRole('button', { name: '第二节' }).getAttribute('aria-current')).toBe('location')
  })

  it('docks on a wide viewport and wires the strip to the panel by id', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ content: SHARE_TOC_BODY }) })
    renderSharePage('/Ae4444444444', false, false, 'short')
    const nav = await screen.findByRole('navigation', { name: '文章目录' })
    expect(nav.id).toBe('article-toc-share')
    expect(nav.getAttribute('data-docked')).toBe('true')
    expect(nav.getAttribute('data-open')).toBe('true')
    expect(screen.getByRole('button', { name: '收起文章目录' }).getAttribute('aria-controls')).toBe('article-toc-share')
  })

  it('hides the outline entirely below the entry floor', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ content: '## 唯一\n\n只有一段正文。' }) })
    renderSharePage('/Af5555555555', false, false, 'short')
    await screen.findByRole('heading', { name: 'Shared title' })
    expect(screen.queryByRole('navigation', { name: '文章目录' })).toBeNull()
    expect(screen.queryByRole('button', { name: '展开文章目录' })).toBeNull()
    expect(privateAPIMocks.getArticleTOC).not.toHaveBeenCalled()
  })

  it('falls back to the body when the cached outline is too short or unusable', async () => {
    axiosMock.get.mockResolvedValue({
      data: sharedSnapshot({
        content: SHARE_TOC_BODY,
        toc: { entries: [{ anchor: 'not-an-anchor', title: '坏数据', level: 1 }] },
      }),
    })
    renderSharePage('/Ag6666666666', false, false, 'short')
    const items = [...(await screen.findByRole('navigation', { name: '文章目录' })).querySelectorAll('.toc-rail-item')]
    expect(items.map(item => item.textContent)).toEqual(['第一节', '第二节', '第三节'])
  })

  it('keeps the phone drawer behind the right-edge strip', async () => {
    axiosMock.get.mockResolvedValue({ data: sharedSnapshot({ content: SHARE_TOC_BODY }) })
    setViewport(390)
    renderSharePage('/Ah7777777777', false, false, 'short')
    const strip = await screen.findByRole('button', { name: '展开文章目录' })
    const nav = screen.getByRole('navigation', { name: '文章目录' })
    expect(nav.getAttribute('data-docked')).toBe('false')
    expect(nav.getAttribute('data-open')).toBe('false')
    fireEvent.click(strip)
    expect(screen.getByRole('button', { name: '收起文章目录' }).getAttribute('aria-expanded')).toBe('true')
    expect(nav.getAttribute('data-open')).toBe('true')
    fireEvent.click(within(nav).getByRole('button', { name: '第二节' }))
    expect(nav.getAttribute('data-open')).toBe('false')
    expect(privateAPIMocks.getArticleTOC).not.toHaveBeenCalled()
  })
})
