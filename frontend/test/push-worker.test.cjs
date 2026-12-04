const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const vm = require('node:vm')
const { test } = require('node:test')

function worker() {
  const handlers = new Map()
  const badges = []
  const shown = []
  const opened = []
  const self = {
    addEventListener: (type, handler) => handlers.set(type, handler),
    navigator: { setAppBadge: async (count) => badges.push(count) },
    registration: { showNotification: async (title, options) => shown.push({ title, options }) },
    location: { origin: 'https://rss.example' },
    clients: { matchAll: async () => [], openWindow: async (href) => opened.push(href) },
  }
  const script = fs.readFileSync(path.join(__dirname, '../public/push-worker.js'), 'utf8')
  vm.runInNewContext(script, { self, URL })
  return { handlers, badges, shown, opened, self }
}

test('an unread digest produces one visible notification with the total badge', async () => {
  const { handlers, badges, shown } = worker()
  let work
  handlers.get('push')({
    data: { json: () => ({ app_badge: 20, notification: { body: '新增 2 篇，共 20 篇未读' } }) },
    waitUntil: (promise) => { work = promise },
  })
  await work
  assert.deepEqual(badges, [20])
  assert.equal(shown.length, 1)
  assert.equal(shown[0].title, 'RSS Pal')
  assert.equal(shown[0].options.body, '新增 2 篇，共 20 篇未读')
})

test('clicking a digest opens the article list on the same site', async () => {
  const { handlers, opened } = worker()
  let work
  let closed = false
  handlers.get('notificationclick')({
    notification: { close: () => { closed = true } },
    waitUntil: (promise) => { work = promise },
  })
  await work
  assert.equal(closed, true)
  assert.deepEqual(opened, ['https://rss.example/articles'])
})

for (const url of ['/articles', '/articles/42', '/articles/1']) {
  test(`notification preserves and opens the allowed URL ${url}`, async () => {
    const { handlers, shown, opened } = worker()
    let work
    handlers.get('push')({ data: { json: () => ({ url }) }, waitUntil: p => { work = p } })
    await work
    assert.equal(shown[0].options.data.url, url)
    handlers.get('notificationclick')({ notification: { data: shown[0].options.data, close() {} }, waitUntil: p => { work = p } })
    await work
    assert.deepEqual(opened, [`https://rss.example${url}`])
  })
}

for (const url of ['https://evil.example/articles/42', '//evil.example/articles/42', '/settings', '/articles/0', '/articles/-1', '/articles/01', '/articles/1?next=evil', '/articles/1#fragment', '/articles/1/extra', '/articles/1\n', '/articles/%31', 42, null]) {
  test(`rejects unsafe notification target ${JSON.stringify(url)} at receipt and click`, async () => {
    const { handlers, shown, opened } = worker()
    let work
    handlers.get('push')({ data: { json: () => ({ url }) }, waitUntil: p => { work = p } })
    await work
    assert.equal(shown[0].options.data.url, '/articles')
    handlers.get('notificationclick')({ notification: { data: { url }, close() {} }, waitUntil: p => { work = p } })
    await work
    assert.deepEqual(opened, ['https://rss.example/articles'])
  })
}

test('navigates and focuses an existing same-origin client at the article', async () => {
  const { handlers, opened, self } = worker()
  const navigated = []
  let focused = false
  self.clients.matchAll = async () => [{ url: 'https://rss.example/settings', navigate: async target => {
    navigated.push(target)
    return { focus: async () => { focused = true } }
  } }]
  let work
  handlers.get('notificationclick')({ notification: { data: { url: '/articles/42' }, close() {} }, waitUntil: p => { work = p } })
  await work
  assert.deepEqual(navigated, ['https://rss.example/articles/42'])
  assert.equal(focused, true)
  assert.deepEqual(opened, [])
})

test('opens an article when the existing client closes during navigation', async () => {
  const { handlers, opened, self } = worker()
  self.clients.matchAll = async () => [{ url: 'https://rss.example/articles', navigate: async () => { throw new Error('closed') } }]
  let work
  handlers.get('notificationclick')({ notification: { data: { url: '/articles/42' }, close() {} }, waitUntil: p => { work = p } })
  await work
  assert.deepEqual(opened, ['https://rss.example/articles/42'])
})
