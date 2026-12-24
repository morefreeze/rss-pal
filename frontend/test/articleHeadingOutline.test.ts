import { describe, expect, test } from 'vitest'
import { articleHeadingOutline, findArticleAnchors } from '../src/util/articleAnchors'

const outline = (source: string) => articleHeadingOutline(source)

describe('articleHeadingOutline', () => {
  test('anchors match the ids the renderer assigns to the same blocks', () => {
    const source = [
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
    // Headings land on every other block: 001, 003, 005. An implementation that
    // counted headings instead of reading block anchors would emit 001..003 and
    // every jump would miss.
    expect(outline(source)).toEqual([
      { anchor: 'article-section-001', title: '第一节', level: 1 },
      { anchor: 'article-section-003', title: '第二节', level: 1 },
      { anchor: 'article-section-005', title: '第三节', level: 1 },
    ])
    const headingIDs = findArticleAnchors(source).filter(anchor => anchor.kind === 'heading').map(anchor => anchor.id)
    expect(outline(source).map(entry => entry.anchor)).toEqual(headingIDs)
  })

  test('unwraps the empty-link source-table form used by many blogs', () => {
    const source = [
      '## [](https://nicksxs.me/2024/01/01/post.html#anchor "标题")中文标题',
      '',
      '正文。',
      '',
      '## [](https://nicksxs.me/2024/01/01/post.html#anchor-2 "第二")第二章 `code`',
      '',
      '正文。',
      '',
      '### [](https://nicksxs.me/2024/01/01/post.html#anchor-3 "第三")**强调** 与 [有文字](https://x.example/y) 的标题',
    ].join('\n')
    expect(outline(source)).toEqual([
      { anchor: 'article-section-001', title: '中文标题', level: 1 },
      { anchor: 'article-section-003', title: '第二章 code', level: 1 },
      { anchor: 'article-section-005', title: '强调 与 有文字 的标题', level: 2 },
    ])
  })

  test('collapses heading levels to the two rows the rail can indent', () => {
    const source = ['# 一级', '', '正文。', '', '### 三级', '', '正文。', '', '###### 六级', '', '正文。'].join('\n')
    expect(outline(source).map(entry => entry.level)).toEqual([1, 2, 2])
  })

  test('treats depth as relative to the shallowest heading present', () => {
    // Fixture-shaped article: one `#` title and many `##` sections. The sections
    // are children of the title, so they indent one row; nothing is level 3.
    const titled = ['# 文章标题', '', '正文。', '', '## 第一节', '', '正文。', '', '## 第二节', '', '正文。'].join('\n')
    expect(outline(titled).map(entry => entry.level)).toEqual([1, 2, 2])
    // An article that only uses `##` has no shallower heading to nest under, so
    // every row stays at the top level instead of indenting under nothing.
    const flat = ['## 甲', '', '正文。', '', '## 乙', '', '正文。', '', '## 丙', '', '正文。'].join('\n')
    expect(outline(flat).map(entry => entry.level)).toEqual([1, 1, 1])
  })

  test('ignores headings inside code fences and indented code', () => {
    const source = [
      '## 真标题',
      '',
      '```md',
      '## 代码里的标题',
      '```',
      '',
      '    #### 缩进代码不是标题',
      '',
      '## 第二个真标题',
      '',
      '正文。',
      '',
      '## 第三个真标题',
    ].join('\n')
    expect(outline(source).map(entry => entry.title)).toEqual(['真标题', '第二个真标题', '第三个真标题'])
  })

  test('strips CommonMark closing sequences, HTML and escapes', () => {
    const source = ['## 标题一 ##', '', '正文。', '', '## <span>标题二</span>', '', '正文。', '', '## 3 \\< 5 &amp; 标题三'].join('\n')
    expect(outline(source).map(entry => entry.title)).toEqual(['标题一', '标题二', '3 < 5 & 标题三'])
  })

  test('keeps at most thirty entries and truncates long titles', () => {
    const long = '很长'.repeat(40)
    const blocks = Array.from({ length: 34 }, (_, index) => `## ${index === 0 ? long : `章节${index}`}\n\n正文。`)
    const entries = outline(blocks.join('\n\n'))
    expect(entries).toHaveLength(30)
    expect(entries[0].title).toHaveLength(60)
    expect(entries[0].title.endsWith('…')).toBe(true)
    expect(entries[29].title).toBe('章节29')
  })

  test('returns nothing below the three-entry floor or without headings', () => {
    expect(outline('')).toEqual([])
    expect(outline('只有一段正文，没有任何标题。')).toEqual([])
    expect(outline('## 唯一\n\n正文。')).toEqual([])
    expect(outline('## 甲\n\n正文。\n\n## 乙\n\n正文。')).toEqual([])
    // A heading whose only content is an image carries no anchor, so it is not
    // a navigable entry either — which leaves two, below the floor.
    expect(outline('## ![图](https://x.example/a.png)\n\n正文。\n\n## 甲\n\n正文。\n\n## 乙\n\n正文。')).toEqual([])
  })

  test('tolerates CRLF bodies and blank heading text', () => {
    const source = '## 甲\r\n\r\n正文。\r\n\r\n##\r\n\r\n正文。\r\n\r\n## 乙\r\n\r\n正文。\r\n\r\n## 丙'
    expect(outline(source).map(entry => entry.title)).toEqual(['甲', '乙', '丙'])
  })
})
