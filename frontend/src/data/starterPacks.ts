export interface StarterFeed { title: string; url: string; description: string }
export interface StarterPack { id: string; title: string; feeds: StarterFeed[] }

// Standard RSS/Atom entries from catalog migrations 046 and 062.
// No RSSHub, cookies, imported subscriptions, or shared feed IDs.
export const starterPacks: StarterPack[] = [
  { id: 'chinese', title: '中文科技与周刊', feeds: [
    { title: '少数派', url: 'https://sspai.com/feed', description: '数字生活与效率工具' },
    { title: 'Solidot', url: 'https://www.solidot.org/index.rss', description: '科技新闻与开源动态' },
    { title: '极客公园', url: 'https://www.geekpark.net/rss', description: '中文科技与产品趋势' },
  ] },
  { id: 'engineering', title: 'AI 与工程前沿', feeds: [
    { title: 'The GitHub Blog', url: 'https://github.blog/feed/', description: '工程实践与开发工具' },
    { title: 'Lil’Log', url: 'https://lilianweng.github.io/index.xml', description: '机器学习与 AI 技术文章' },
    { title: '量子位', url: 'https://www.qbitai.com/feed', description: '中文 AI 业界动态' },
  ] },
  { id: 'product', title: '独立开发与产品思考', feeds: [
    { title: 'Hacker News', url: 'https://news.ycombinator.com/rss', description: '开发者与创业者讨论' },
    { title: 'selfh.st', url: 'https://selfh.st/rss/', description: '自托管应用与开源软件' },
    { title: 'Smashing Magazine', url: 'https://www.smashingmagazine.com/feed/', description: 'Web 产品、设计与用户体验' },
  ] },
]

// Built-in editorial demo, independent of landing page samples and user articles.
export const starterSample = {
  title: 'Attention? Attention!',
  source: 'Lil’Log · Lilian Weng',
  url: 'https://lilianweng.github.io/posts/2018-06-24-attention/',
  points: ['注意力机制让模型在生成输出时，按需关注输入中的不同部分。', 'Transformer 通过自注意力建模序列关系，减少对循环结构的依赖。'],
  excerpt: 'Attention is, to some extent, motivated by how we pay visual attention to different regions of an image…',
}
