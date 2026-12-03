export interface LandingSample {
  id: string
  category: string
  title: string
  originalTitle: string
  source: string
  url: string
  publishedAt: string
  dateLabel: string
  conclusion: string
  points: string[]
  audience: string
  excerpt: string
  excerptNote: string
}

// Curated, source-checked examples, not live account data or a production AI run.
// Keep quotations short; the source link provides the complete original article.
export const landingSamples: LandingSample[] = [
  {
    id: 'effective-agents', category: 'AI · 工程',
    title: '构建 Agent，先从简单方案开始',
    originalTitle: 'Building effective agents', source: 'Anthropic Engineering',
    url: 'https://www.anthropic.com/research/building-effective-agents',
    publishedAt: '2024-12-19', dateLabel: '2024.12.19',
    conclusion: '先用最简单的方案解决问题，只有效果确实需要时，再增加 Agent 的自主性与复杂度。',
    points: [
      '工作流按预设路径执行；Agent 则由模型动态决定步骤和工具使用。',
      '任务明确时，提示词链、路由等组合方式更可控；许多场景用单次调用配合检索就足够。',
      '更强的自主性往往伴随更多延迟和成本，要用实际任务效果判断是否值得。',
    ],
    audience: '正在设计 AI 应用、评估是否需要 Agent 的开发者。',
    excerpt: 'When building applications with LLMs, we recommend finding the simplest solution possible, and only increasing complexity when needed.',
    excerptNote: '摘自「When (and when not) to use agents」。这是 2024 年的架构经验，文中工具信息已有更新。',
  },
  {
    id: 'do-things', category: '独立开发 · 产品',
    title: '早期产品，值得做一些无法规模化的事',
    originalTitle: "Do Things that Don't Scale", source: 'Paul Graham',
    url: 'https://paulgraham.com/ds.html',
    publishedAt: '2013-07', dateLabel: '2013.07',
    conclusion: '早期增长往往需要创始人亲自推动：找到第一批用户，帮助他们用起来，并从反馈中改进产品。',
    points: [
      '不要只等用户自己上门，主动招募、现场帮助安装，都可能是起步的关键。',
      '小团队能提供大公司难以做到的细致服务，产品还不完美时也能创造好的体验。',
      '先亲手理解用户需求，再逐渐自动化；早期人工投入的价值在于学习与反馈。',
    ],
    audience: '寻找第一批用户的独立开发者和小团队。',
    excerpt: "The most common unscalable thing founders have to do at the start is to recruit users manually.",
    excerptNote: '摘自「Recruit」。作者以 Stripe、Airbnb 等早期经历说明观点，并非所有产品的增长保证。',
  },
  {
    id: 'monolith-first', category: '技术 · 架构',
    title: '先做单体，等边界清楚后再拆分',
    originalTitle: 'Monolith First', source: 'Martin Fowler',
    url: 'https://martinfowler.com/bliki/MonolithFirst.html',
    publishedAt: '2015-06-03', dateLabel: '2015.06.03',
    conclusion: '新项目的业务边界尚不稳定时，单体通常更利于快速反馈；微服务的管理成本需要足够的复杂度来支撑。',
    points: [
      '微服务增加运维和协作成本，对简单系统可能拖慢迭代。',
      '跨服务调整功能比在单体内重构更难，先理解业务边界再拆分更稳妥。',
      '单体也需要模块化；作者明确承认证据有限，有经验的团队或替换现有系统时可能有不同选择。',
    ],
    audience: '正在为新项目选择架构、权衡拆分时机的工程团队。',
    excerpt: 'But even experienced architects working in familiar domains have great difficulty getting boundaries right at the beginning.',
    excerptNote: '摘自文章对服务边界的讨论。作者同时列出了反对观点，建议结合团队经验判断。',
  },
]
