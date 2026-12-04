export interface StarterFeed { title: string; url: string; description: string }
export interface StarterPack {
  id: string; title: string; tagline: string; description: string; audience: string; category: string; feeds: StarterFeed[]
}

// Standard RSS/Atom entries from catalog migrations 046 and 062.
// No RSSHub, cookies, imported subscriptions, or shared feed IDs.
export const starterPacks: StarterPack[] = [
  { id: 'chinese', title: '中文科技与周刊',
    tagline: '从数字生活到科技新知，每天读一点值得关心的事。',
    description: '精选中文科技媒体，把效率工具、开源动态与产品趋势放在一处，用 AI 中文摘要先了解重点，再读感兴趣的全文。',
    audience: '关心科技与数字生活，希望建立日常阅读习惯的你', category: '中文科技', feeds: [
    { title: '少数派', url: 'https://sspai.com/feed', description: '数字生活与效率工具' },
    { title: 'Solidot', url: 'https://www.solidot.org/index.rss', description: '科技新闻与开源动态' },
    { title: '极客公园', url: 'https://www.geekpark.net/rss', description: '中文科技与产品趋势' },
  ] },
  { id: 'engineering', title: 'AI 与工程前沿',
    tagline: '连接 AI 研究、工程实践与开发者工具。',
    description: '从 GitHub 工程实践到 Lil’Log 技术长文，再到中文 AI 动态，用 AI 中文摘要跨过语言门槛，找到值得深入研究的内容。',
    audience: '关注 AI 进展、软件工程和开发工具的工程师与研究者', category: 'AI / 工程', feeds: [
    { title: 'The GitHub Blog', url: 'https://github.blog/feed/', description: '工程实践与开发工具' },
    { title: 'Lil’Log', url: 'https://lilianweng.github.io/index.xml', description: '机器学习与 AI 技术文章' },
    { title: '量子位', url: 'https://www.qbitai.com/feed', description: '中文 AI 业界动态' },
  ] },
  { id: 'product', title: '独立开发与产品思考',
    tagline: '从一个想法，到一个有人愿意用的产品。',
    description: '发现开发者社区的讨论、自托管开源应用和 Web 设计实践，用 AI 中文摘要筛选灵感，把注意力留给产品本身。',
    audience: '独立开发者、产品设计师，以及喜欢动手做东西的你', category: '产品 / 设计', feeds: [
    { title: 'Hacker News', url: 'https://news.ycombinator.com/rss', description: '开发者与创业者讨论' },
    { title: 'selfh.st', url: 'https://selfh.st/rss/', description: '自托管应用与开源软件' },
    { title: 'Smashing Magazine', url: 'https://www.smashingmagazine.com/feed/', description: 'Web 产品、设计与用户体验' },
  ] },
]

export const findStarterPack = (slug: string | undefined): StarterPack | undefined => starterPacks.find(pack => pack.id === slug)

// Built-in editorial demo, independent of landing page samples and user articles.
export const starterSample = {
  title: 'Attention? Attention!',
  source: 'Lil’Log · Lilian Weng',
  url: 'https://lilianweng.github.io/posts/2018-06-24-attention/',
  points: ['注意力机制让模型在生成输出时，按需关注输入中的不同部分。', 'Transformer 通过自注意力建模序列关系，减少对循环结构的依赖。'],
  excerpt: 'Attention is, to some extent, motivated by how we pay visual attention to different regions of an image…',
}
