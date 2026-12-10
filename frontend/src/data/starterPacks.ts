export interface StarterFeed { title: string; url: string; description: string }
export interface StarterPack {
  id: string; title: string; tagline: string; description: string; audience: string; category: string; feeds: StarterFeed[]
}

// Standard RSS/Atom entries verified in public_feed_catalog (check_status = ok).
// No RSSHub, cookies, imported subscriptions, or shared feed IDs.
export const starterPacks: StarterPack[] = [
  { id: 'chinese', title: '中文科技与周刊',
    tagline: '从每周科技周刊到一手译介，把高质量中文信源收进一处。',
    description: '精选阮一峰周刊、宝玉译介、少数派与 Solidot，用 AI 中文摘要先抓重点，再读感兴趣的全文。',
    audience: '希望建立稳定中文科技阅读习惯的开发者与效率控', category: '中文科技', feeds: [
    { title: '阮一峰的网络日志', url: 'https://www.ruanyifeng.com/blog/atom.xml', description: '科技爱好者周刊与深度随笔' },
    { title: '宝玉的分享', url: 'https://baoyu.io/feed.xml', description: '硅谷 AI 与软件工程一手长文译介' },
    { title: '少数派', url: 'https://sspai.com/feed', description: '数字生活与效率工具实践' },
    { title: 'Solidot', url: 'https://www.solidot.org/index.rss', description: '科技新闻与开源动态' },
  ] },
  { id: 'engineering', title: 'AI 与工程前沿',
    tagline: '直连 OpenAI 官方、AI 研究博客与一线工程实践。',
    description: '把 OpenAI 官方发布、Lil’Log 硬核长文、GitHub 工程实践与中文 AI 动向放在一处，用 30 秒中文要点跨过英文长文门槛。',
    audience: '关注 AI 进展、软件工程与开发工具的工程师和研究者', category: 'AI / 工程', feeds: [
    { title: 'OpenAI News', url: 'https://openai.com/news/rss.xml', description: 'OpenAI 官方发布与模型动态' },
    { title: 'Lil’Log', url: 'https://lilianweng.github.io/index.xml', description: '机器学习与 AI Agent 硬核长文' },
    { title: 'The GitHub Blog', url: 'https://github.blog/feed/', description: '工程实践与开发者工具演进' },
    { title: '量子位', url: 'https://www.qbitai.com/feed', description: '中文 AI 业界与研究动态' },
  ] },
  { id: 'product', title: '独立开发与产品思考',
    tagline: '从一个想法，到一个有人愿意天天打开的产品。',
    description: '聚合 Hacker News、Lenny 产品增长专栏、selfh.st 自托管清单与 Smashing Magazine 设计实践，把注意力留给产品打磨。',
    audience: '独立开发者、产品经理、设计师，以及喜欢动手做产品的人', category: '产品 / 独立开发', feeds: [
    { title: 'Hacker News', url: 'https://news.ycombinator.com/rss', description: '全球开发者与创业者每日讨论' },
    { title: 'Lenny’s Newsletter', url: 'https://www.lennysnewsletter.com/feed', description: '顶级产品增长与创业实战方法' },
    { title: 'selfh.st', url: 'https://selfh.st/rss/', description: '自托管应用与开源软件精选' },
    { title: 'Smashing Magazine', url: 'https://www.smashingmagazine.com/feed/', description: 'Web 产品、设计与前端体验' },
  ] },
  { id: 'ai-deep', title: '硅谷 AI 深度洞察',
    tagline: '告别二手惊叹体快讯，直接读懂一线学者与产业观察。',
    description: '覆盖 Ethan Mollick 实用 AI 研究、Last Week in AI 周报、Platformer 硅谷深度报道与极客公园商业趋势，每天 5 分钟对齐前沿认知。',
    audience: '想跟紧全球 AI 商业与应用落地的技术负责人和从业者', category: 'AI 产业洞察', feeds: [
    { title: 'One Useful Thing', url: 'https://www.oneusefulthing.org/feed', description: 'Ethan Mollick 的 AI 实用研究与解读' },
    { title: 'Last Week in AI', url: 'https://lastweekin.ai/feed', description: '每周全球 AI 进展精选汇总' },
    { title: 'Platformer', url: 'https://www.platformer.news/feed', description: '硅谷科技公司与 AI 产业观察' },
    { title: '极客公园', url: 'https://www.geekpark.net/rss', description: '中文科技与 AI 产品趋势' },
  ] },
  { id: 'science-ideas', title: '科学前沿与深度思辨',
    tagline: '跳出短期热点，读点能沉淀五年的科学与人文长文。',
    description: '汇聚 Nature、Science 权威科学动态与 Aeon、The Honest Broker 深度专栏，用结构化中文要点轻松初筛英文长篇。',
    audience: '喜欢跨学科阅读、科学前沿与深度人文思考的长期主义读者', category: '科学 / 思辨', feeds: [
    { title: 'Nature 最新研究', url: 'https://www.nature.com/nature.rss', description: 'Nature 期刊前沿科学发现与评论' },
    { title: 'Science', url: 'https://www.science.org/rss/news_current.xml', description: '全球前沿科学研究新闻' },
    { title: 'Aeon', url: 'https://aeon.co/feed.rss', description: '哲学、文化与跨学科深度长文' },
    { title: 'The Honest Broker', url: 'https://www.honest-broker.com/feed', description: '文化、媒介与独立思考专栏' },
  ] },
  { id: 'geek-life', title: '极客与数字生活',
    tagline: '苹果生态、电子阅读、游戏文化与极客幽默一次收齐。',
    description: '把 MacRumors、书伴、机核与 xkcd 装进安静的订阅流，周末翻一翻也能收获轻松有趣的好内容。',
    audience: '热爱数码硬件、电子阅读与极客文化的生活玩家', category: '极客生活', feeds: [
    { title: 'MacRumors', url: 'https://www.macrumors.com/macrumors.xml', description: 'Apple 生态产品与软硬件更新' },
    { title: '书伴', url: 'https://bookfere.com/feed', description: '电子书、墨水屏与阅读工具' },
    { title: '机核', url: 'https://www.gcores.com/rss', description: '游戏文化、播客与专题故事' },
    { title: 'xkcd', url: 'https://xkcd.com/rss.xml', description: '程序员与科学迷经典极客漫画' },
  ] },
]

export const findStarterPack = (slug: string | undefined): StarterPack | undefined => starterPacks.find(pack => pack.id === slug)

function escapeXML(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&apos;')
}

export function buildPacksOPML(packs: StarterPack[], title = 'RSS Pal 官方精选订阅合集'): string {
  const created = new Date().toUTCString()
  const groups = packs.map(pack => {
    const children = pack.feeds.map(feed =>
      `      <outline type="rss" text="${escapeXML(feed.title)}" title="${escapeXML(feed.title)}" xmlUrl="${escapeXML(feed.url)}" description="${escapeXML(feed.description)}" />`
    ).join('\n')
    return `    <outline text="${escapeXML(pack.title)}" title="${escapeXML(pack.title)}">\n${children}\n    </outline>`
  }).join('\n')
  return `<?xml version="1.0" encoding="UTF-8"?>\n<opml version="2.0">\n  <head>\n    <title>${escapeXML(title)}</title>\n    <dateCreated>${created}</dateCreated>\n    <docs>https://rss.morefreeze.top/packs</docs>\n  </head>\n  <body>\n${groups}\n  </body>\n</opml>\n`
}

// Built-in editorial demo, independent of landing page samples and user articles.
export const starterSample = {
  title: 'Attention? Attention!',
  source: 'Lil’Log · Lilian Weng',
  url: 'https://lilianweng.github.io/posts/2018-06-24-attention/',
  points: ['注意力机制让模型在生成输出时，按需关注输入中的不同部分。', 'Transformer 通过自注意力建模序列关系，减少对循环结构的依赖。'],
  excerpt: 'Attention is, to some extent, motivated by how we pay visual attention to different regions of an image…',
}
