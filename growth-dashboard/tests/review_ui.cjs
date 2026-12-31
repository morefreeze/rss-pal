// JSDOM check for the /review KPI strip, 12-day SVG chart and target block.
// Run with REVIEW_UI_DEPS pointing at a node_modules that contains jsdom:
//   REVIEW_UI_DEPS=.../node_modules node tests/review_ui.cjs
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');

const STATIC = path.join(__dirname, '..', 'static');
const read = name => fs.readFileSync(path.join(STATIC, name), 'utf8');
const html = read('review.html');
const script = read('review.js');
const WEEK = ['周一', '周二', '周三', '周四', '周五', '周六', '周日'];

function insightFixture() {
  const start = Date.UTC(2026, 11, 25);
  const dates = Array.from({ length: 12 }, (_, i) => {
    const day = new Date(start + i * 86400000);
    const iso = day.toISOString().slice(0, 10);
    const weekday = WEEK[(day.getUTCDay() + 6) % 7];
    return {
      date: iso, short: iso.slice(5), weekday, label: `${iso.slice(5)} ${weekday}`,
      full_label: `${iso} ${weekday}`, is_today: i === 6, is_future: i > 6,
    };
  });
  const published = [1, 0, 2, 3, 2, 4, 2, 0, 0, 0, 0, 0];
  const approved = [1, 1, 2, 3, 2, 4, 5, 2, 1, 0, 0, 0];
  const pending = [0, 0, 0, 1, 0, 0, 1, 1, 2, 3, 1, 0];
  const days = dates.map((day, i) => ({
    date: day.date, label: day.label, is_today: i === 6, is_future: i > 6,
    published: published[i], approved: approved[i], pending: pending[i],
    published_items: i === 6 ? ['sent-today'] : [],
    approved_items: i === 6 ? ['sent-today', 'ai-approved'] : [],
    pending_items: i === 6 ? ['pending-today'] : [],
  }));
  return {
    generated_at_cst: '2026-12-31 11:20:00',
    today_date: '2026-12-31',
    window: {
      start_date: '2026-12-25', end_date: '2027-01-05', today_date: '2026-12-31',
      today_index: 6, past_days: 7, future_days: 5, days: 12,
    },
    dates,
    series: { published, approved, pending },
    days,
    counts: { published_past: 12, approved_past: 13, pending_past: 1, published_future: 0, approved_future: 3, pending_future: 7 },
    definitions: {},
    kpi: {
      total_users: 39, baseline_users: 12, target_users: 112, goal_net_new: 100,
      net_new: 27, remaining: 73, progress_pct: 27.0,
      new_24h: 2, new_72h: 4, new_7d: 5,
      landing_uv_today: 6, landing_uv_7d: 31,
      db_source: 'live', source_label: '实时生产库', data_stale: false,
      fetched_at_cst: '2026-12-31 11:18:00',
    },
  };
}

const itemFixture = (overrides = {}) => ({
  id: 'post-reddit-rss', platform: 'reddit', content_type: 'long_form', status: 'pending_review',
  title: '把 RSS 阅读器搬到自建服务器', body: '正文段落。', scheduled_at: '2027-01-02 10:16',
  revision: 3, can_edit: true, image_urls: [], topics: [], compliance_warnings: [],
  target_title: 'r/selfhosted', target_url: 'https://www.reddit.com/r/selfhosted/submit',
  target_author: '', target_context: '', require_human_approval: false,
  human_review: { decision: null, note: '' }, ai_review: {}, publish_result: {},
  ...overrides,
});

function boot(bootstrap, url = 'http://localhost/review/post-reddit-rss') {
  const dom = new JSDOM(html, { url, runScripts: 'outside-only' });
  const w = dom.window;
  w.HTMLElement.prototype.scrollIntoView = () => {};
  w.__REVIEW_BOOTSTRAP__ = bootstrap;
  w.fetch = async () => ({ ok: true, json: async () => ({}) });
  w.eval(script);
  return { dom, w, doc: w.document };
}

function testKpiAndChart() {
  const insight = insightFixture();
  const { dom, doc } = boot({ item_id: 'post-reddit-rss', item: itemFixture(), error: null, insight });
  try {
    const section = doc.querySelector('#review-insight');
    assert(section, 'review-insight section must exist');
    assert.equal(section.hidden, false, 'KPI band must be visible');

    assert.equal(doc.querySelector('#kpi-total-users').textContent.trim(), '39');
    assert.equal(doc.querySelector('#kpi-net-new').textContent.trim(), '+27');
    assert.match(doc.querySelector('#kpi-new-users').textContent, /2\s*\/\s*5/);
    assert.match(doc.querySelector('#kpi-target').textContent, /27%/);
    assert.match(doc.querySelector('#kpi-progress-fill').style.width, /27%/);
    assert.match(doc.querySelector('#review-kpi').textContent, /净增目标 100/);
    assert.match(doc.querySelector('#review-kpi').textContent, /实时生产库/);

    const svg = doc.querySelector('#review-chart svg');
    assert(svg, 'native SVG chart must render');
    assert.equal(svg.querySelectorAll('.chart-hit').length, 12, 'one hover target per day');
    assert.equal(svg.querySelectorAll('.chart-line').length, 3, 'published/approved/pending lines');
    assert(svg.querySelectorAll('.chart-line.is-pending').length === 1, 'pending line');
    assert.match(svg.querySelector('.chart-line.is-pending').getAttribute('d') || '', /^M/);
    assert(svg.querySelector('.chart-today-line'), 'today vertical divider');
    assert(svg.querySelector('.chart-today-band'), 'today column band');
    assert.match(svg.textContent, /今天/);
    assert.match(svg.textContent, /过去 7 天/);
    assert.match(svg.textContent, /未来 5 天/);
    assert.match(svg.textContent, /12-31/);
    assert.match(svg.textContent, /周四/);
    assert.match(svg.textContent, /12-25/, 'window starts six days before today');
    assert.match(svg.textContent, /01-05/, 'window ends five days after today');
    assert.equal(doc.querySelectorAll('#review-chart-legend .legend-item').length, 3);
    assert.match(doc.querySelector('#review-chart-legend').textContent, /已发布/);
    assert.match(doc.querySelector('#review-chart-legend').textContent, /待审批/);

    const hit = [...svg.querySelectorAll('.chart-hit')][6];
    hit.dispatchEvent(new doc.defaultView.Event('pointerenter'));
    const tip = doc.querySelector('#review-chart-tooltip');
    assert.equal(tip.hidden, false, 'hovering today opens the tooltip');
    assert.match(tip.textContent, /12-31 周四 · 今天/);
    assert.match(tip.textContent, /已发布2/);
    assert.match(tip.textContent, /待审批1/);
    assert.match(tip.textContent, /pending-today/);
  } finally {
    dom.window.close();
  }
}

function testNoLegacyBoard() {
  const { dom, doc } = boot({ item_id: 'post-reddit-rss', item: itemFixture(), error: null, insight: insightFixture() });
  try {
    assert.equal(doc.querySelector('#review-board, .review-board, .kpi-strip'), null);
    assert.equal(doc.body.textContent.includes('审批看板'), false);
    assert.equal(doc.body.textContent.includes('审批状态统计'), false);
  } finally {
    dom.window.close();
  }
}

function testTargetBlock() {
  const insight = insightFixture();
  const { dom, doc } = boot({ item_id: 'post-reddit-rss', item: itemFixture(), error: null, insight });
  try {
    const root = doc.querySelector('#review-root');
    assert.match(root.textContent, /发布目标/, 'non-comment post shows the publish target');
    assert.match(root.textContent, /r\/selfhosted/);
    const links = [...root.querySelectorAll('.comment-target a')];
    assert(links.some(link => link.href === 'https://www.reddit.com/r/selfhosted/submit'));
    assert.equal((root.textContent.match(/发布目标/g) || []).length, 1);
    assert.equal(root.textContent.includes('拟发评论草稿'), false);
  } finally {
    dom.window.close();
  }
}

function testCommentKeepsTargetThread() {
  const { dom, doc } = boot({
    item_id: 'post-reddit-rss', error: null, insight: insightFixture(),
    item: itemFixture({
      content_type: 'comment', target_title: '求推荐支持全文的 RSS 阅读器',
      target_url: 'https://www.reddit.com/r/rss/comments/abc', target_author: 'someone',
    }),
  });
  try {
    const root = doc.querySelector('#review-root');
    assert.match(root.textContent, /目标原帖/);
    assert.match(root.textContent, /拟发评论草稿/);
    assert.equal(root.textContent.includes('发布目标'), false);
  } finally {
    dom.window.close();
  }
}

async function testNoInsightHidesBand() {
  const { dom, doc } = boot({ item_id: '', item: null, error: null }, 'http://localhost/review');
  try {
    assert.equal(doc.querySelector('#review-insight').hidden, true, 'band stays hidden without data');
    await new Promise(resolve => setImmediate(resolve));
    assert.match(doc.querySelector('#review-root').textContent, /请从增长看板选择稿件/);
  } finally {
    dom.window.close();
  }
}

testKpiAndChart();
testNoLegacyBoard();
testTargetBlock();
testCommentKeepsTargetThread();
testNoInsightHidesBand()
  .then(() => console.log('review ui ok'))
  .catch(err => { console.error(err); process.exitCode = 1; });
