const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');
const item = JSON.parse(fs.readFileSync(0, 'utf8'));
const source = file => fs.readFileSync(path.join(__dirname, '../static', file), 'utf8');

async function verify() {
  for (const page of ['index', 'review']) {
    const dashboard = page === 'index';
    const dom = new JSDOM(source(`${page}.html`), {
      url: `http://localhost/${dashboard ? '' : `review/${item.id}`}`, runScripts: 'outside-only'
    });
    const w = dom.window;
    try {
      let sent;
      const queue = {items:[item]};
      w.HTMLElement.prototype.scrollIntoView = () => {};
      w.__REVIEW_BOOTSTRAP__ = {item};
      w.fetch = async (_, options) => {
        if (options?.body) sent = JSON.parse(options.body);
        const data = !sent && dashboard ? {ops:{}, db:{}, goal:{}, publish_queue:queue} : {ok:true, item, queue};
        return {ok:true, json:async () => data};
      };
      w.eval(source(dashboard ? 'app.js' : 'review.js'));
      await new Promise(resolve => setImmediate(resolve));
      const root = w.document.querySelector(dashboard ? '#queue-list' : '#review-root');
      for (const text of [item.slug, item.category, item.description, item.compliance_warnings[0]]) {
        assert(root.textContent.includes(text), `${page} should render ${text}`);
      }
      root.querySelector(dashboard ? '[data-qact=edit]' : '#act-edit').click();
      const prefix = dashboard ? 'qf' : 'ef';
      const get = id => w.document.getElementById(id);
      for (const key of ['slug', 'category', 'description']) {
        assert.equal(get(`${prefix}-${key}`).value, item[key]);
        get(`${prefix}-${key}`).value = `new-${key}`;
      }
      get(dashboard ? 'queue-form' : 'inline-edit-form').dispatchEvent(new w.Event('submit', {cancelable:true}));
      assert.equal(sent.platform, 'blog');
      assert.equal(sent.reopen, true);
      for (const key of ['slug','category','description']) assert.equal(sent[key], `new-${key}`);
      await new Promise(resolve => setImmediate(resolve));
    } finally {
      w.close();
    }
  }
}
verify().catch(err => { console.error(err); process.exitCode = 1; });
