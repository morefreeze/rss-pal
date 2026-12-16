import { newsletter } from '../src/api/newsletter'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { it, expect, vi } from 'vitest'
import axios from 'axios'
import { MemoryRouter, Routes, Route } from 'react-router-dom'
import { api } from '../src/api/client'
import Admin from '../src/pages/admin/AdminNewsletterPage'
import Archive from '../src/pages/NewsletterArchivePage'
import Reader from '../src/pages/NewsletterIssuePage'
const article = {
  id: 8,
  url: 'https://example.org/post',
  title: '模型的边界',
  section_key: 'ai',
  like_count: 3,
  save_count: 0,
  editor_comment: '值得精读',
  ai_score: 91,
  ai_section: 'ai',
  ai_summary: '导读',
}
const issue = {
  id: 1,
  issue_number: 2,
  title: '年度精选',
  slug: 'best',
  period_start: '2026-12-01',
  period_end: '2026-12-07',
  sections: [{ key: 'ai', title: 'AI 前沿' }],
  items: [article],
  editorial: '**本周观察** <script>alert(1)</script>',
}
it('submits a validated subscription without JWT and links to RSS', async () => {
  vi.spyOn(axios, 'get').mockResolvedValue({ data: { issues: [issue] } })
  const post = vi
    .spyOn(axios, 'post')
    .mockResolvedValue({ data: { ok: true, message: '订阅成功' } })
  render(
    <MemoryRouter>
      <Archive />
    </MemoryRouter>,
  )
  expect(
    (await screen.findByText(/年度精选/)).closest('a')?.getAttribute('href'),
  ).toBe('/newsletter/best')
  expect(screen.getByText(/RSS 订阅/).getAttribute('href')).toBe(
    '/newsletter/rss.xml',
  )
  fireEvent.click(screen.getByText('邮箱订阅'))
  expect(post).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('邮箱地址'), {
    target: { value: 'a@example.org' },
  })
  fireEvent.click(screen.getByText('邮箱订阅'))
  expect(await screen.findByText('订阅成功')).toBeTruthy()
  expect(post).toHaveBeenCalledWith('/api/public/newsletter/subscribe', {
    email: 'a@example.org',
    source: 'web',
  })
})
function read() {
  render(
    <MemoryRouter initialEntries={['/newsletter/best']}>
      <Routes>
        <Route path="/newsletter/:slug" element={<Reader />} />
      </Routes>
    </MemoryRouter>,
  )
}
it('renders safe editorial, positive signals and previous issue', async () => {
  vi.spyOn(axios, 'get').mockResolvedValue({
    data: { issue, prev_slug: 'first' },
  })
  read()
  expect((await screen.findByText('本周观察')).tagName).toBe('STRONG')
  expect(document.querySelector('script')).toBeNull()
  expect(screen.getByText('3 人点赞')).toBeTruthy()
  expect(screen.queryByText(/人收藏/)).toBeNull()
  expect(screen.getByText(/上一期/).getAttribute('href')).toBe(
    '/newsletter/first',
  )
})
it('offers archive recovery on private or missing issues', async () => {
  vi.spyOn(axios, 'get').mockRejectedValue({ response: { status: 404 } })
  read()
  expect(await screen.findByText(/尚未发布/)).toBeTruthy()
  expect(screen.getByText('返回归档页').getAttribute('href')).toBe(
    '/newsletter',
  )
})
it('filters the pool, adds an AI pick and saves issue metadata', async () => {
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: url.endsWith('/issues')
      ? { issues: [issue] }
      : url.endsWith('/candidates')
        ? { candidates: [article], total: 1 }
        : url.endsWith('/subscribers')
          ? { active_count: 5 }
          : { issue },
  }))
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { item: article } })
  const put = vi.spyOn(api, 'put').mockResolvedValue({ data: { issue } })
  render(<Admin />)
  fireEvent.change(await screen.findByLabelText('标题'), {
    target: { value: '新标题' },
  })
  fireEvent.click(screen.getByText('保存本期'))
  await screen.findByText('本期已保存')
  expect(put).toHaveBeenCalledWith(
    '/admin/newsletter/issues/1',
    expect.objectContaining({ title: '新标题' }),
  )
  fireEvent.change(screen.getByLabelText('排序'), {
    target: { value: 'community' },
  })
  await waitFor(() =>
    expect(get).toHaveBeenCalledWith('/admin/newsletter/candidates', {
      params: expect.objectContaining({ sort: 'community', issue_id: 1 }),
    }),
  )
  fireEvent.click(await screen.findByText('加入本期'))
  expect(post).toHaveBeenCalledWith(
    '/admin/newsletter/issues/1/items',
    expect.objectContaining({
      section_key: 'ai',
      url: article.url,
      summary: '导读',
    }),
  )
  await screen.findByText('已更新')
})
function renderDraft(withNext = false) {
  const draft = { ...issue, status: 'draft' }
  const next = { ...issue, id: 2, title: '已发布一期', status: 'published' }
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: url.endsWith('/issues')
      ? { issues: withNext ? [draft, next] : [draft] }
      : url.endsWith('/candidates')
        ? { candidates: [article], total: 1 }
        : url.endsWith('/subscribers')
          ? { active_count: 0 }
          : { issue: url.endsWith('/2') ? next : draft },
  }))
  render(<Admin />)
}
it('updates sections, protects occupied sections, syncs dropdowns and persists section order', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockImplementation(async (_, data) => ({
      data: { issue: { ...issue, ...(data as object) } },
    }))
  renderDraft()
  fireEvent.click(await screen.findByText(/编辑板块/))
  const change = (label: string, value: string) =>
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
  change('板块标题 1', '模型进展')
  change('板块简介 1', '本周进展')
  fireEvent.click(screen.getByText('新增板块'))
  change('板块标题 2', '随笔')
  change('板块简介 2', '编辑推荐')
  expect(
    (screen.getAllByText('删除板块')[0] as HTMLButtonElement).disabled,
  ).toBe(true)
  fireEvent.click(screen.getAllByText('上移板块')[1])
  for (const label of ['所属板块', '补录板块', '加入板块']) {
    expect((await screen.findByLabelText(label)).textContent).toBe(
      '随笔模型进展',
    )
  }
  fireEvent.click(screen.getByText('新增板块'))
  fireEvent.click(screen.getAllByText('删除板块')[2])
  fireEvent.click(screen.getByText('保存本期'))
  await screen.findByText('本期已保存')
  expect(put).toHaveBeenCalledWith(
    '/admin/newsletter/issues/1',
    expect.objectContaining({
      sections: [
        {
          key: expect.stringMatching(/^[a-z][a-z0-9_]{0,63}$/),
          title: '随笔',
          description: '编辑推荐',
          sort_order: 0,
        },
        {
          key: 'ai',
          title: '模型进展',
          description: '本周进展',
          sort_order: 1,
        },
      ],
    }),
  )
})
it.each([true, false])(
  'confirms draft deletion and resolves remaining issues (next=%s)',
  async (withNext) => {
    const remove = vi
      .spyOn(api, 'delete')
      .mockResolvedValue({ data: { deleted: true } })
    vi.spyOn(window, 'confirm')
      .mockReturnValueOnce(false)
      .mockReturnValueOnce(true)
    renderDraft(withNext)
    fireEvent.click(await screen.findByText('删除草稿'))
    expect(remove).not.toHaveBeenCalled()
    fireEvent.click(screen.getByText('删除草稿'))
    await screen.findByText('草稿已删除')
    expect(remove).toHaveBeenCalledWith('/admin/newsletter/issues/1')
    expect(screen.queryByText('删除草稿')).toBeNull()
    if (withNext) expect(screen.getByDisplayValue('已发布一期')).toBeTruthy()
    else expect(screen.getByText(/新建一期，开始选择文章/)).toBeTruthy()
  },
)
it('numbers reordered articles independently within each section', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({ data: { issue } })
  const items = ['ai', 'tech', 'tech', 'ai'].map((section_key, id) => ({
    id,
    section_key,
  }))
  await newsletter.reorder(1, items)
  expect(post).toHaveBeenCalledWith(
    '/admin/newsletter/issues/1/items/reorder',
    {
      items: items.map((item, index) => ({
        ...item,
        sort_order: index < 2 ? 0 : 1,
      })),
    },
  )
})
