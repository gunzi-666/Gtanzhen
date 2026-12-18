import test from 'node:test'
import assert from 'node:assert/strict'
import { setImmediate as flush } from 'node:timers/promises'
import { subscribeStatus } from '../src/statusFeed.js'

// node --test web/tests/statusFeed.test.js （Node 20.11+）
// 用真实的订阅和请求代码驱动可控的浏览器事件、时间和网络。
function fixture(t, hidden = false) {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout', 'setInterval'], now: 100000 })
  const sockets = []
  const requests = []
  const rows = []
  const active = []
  let locked = false
  let stale = false
  let monitorsStale = false

  class Socket {
    constructor() { sockets.push(this) }
    close() { this.closed = true }
    push(id) { this.onmessage?.({ data: JSON.stringify({ type: 'servers', data: [{ id }] }) }) }
  }
  const globals = {
    window: new EventTarget(),
    document: Object.assign(new EventTarget(), { hidden }),
    location: { protocol: 'http:', host: 'localhost' },
    WebSocket: Socket,
    fetch(url, { signal }) {
      return new Promise((resolve, reject) => {
        signal.addEventListener('abort', () => reject(signal.reason), { once: true })
        requests.push({
          url, signal,
          reply: (data, ok = true) => resolve({ ok, text: async () => JSON.stringify(data) }),
        })
      })
    },
  }
  const original = {}
  for (const [name, value] of Object.entries(globals)) {
    original[name] = Object.getOwnPropertyDescriptor(globalThis, name)
    Object.defineProperty(globalThis, name, { configurable: true, value })
  }
  const stop = subscribeStatus({
    onServers: (list) => { stale = false; rows.push(list[0]?.id) },
    onStale: () => { stale = true },
    onMonitors: () => { monitorsStale = false },
    onMonitorsStale: () => { monitorsStale = true },
    onActive: (value) => active.push(value),
    onLocked: () => { locked = true },
  })
  t.after(() => {
    stop()
    for (const [name, desc] of Object.entries(original)) {
      if (desc) Object.defineProperty(globalThis, name, desc)
      else delete globalThis[name]
    }
  })
  return {
    sockets, rows, active, stop,
    get locked() { return locked },
    get stale() { return stale },
    get monitorsStale() { return monitorsStale },
    get servers() { return requests.filter((r) => r.url.endsWith('/servers')) },
    get monitors() { return requests.filter((r) => r.url.endsWith('/monitors')) },
  }
}

test('visibility, freeze, bfcache and network events preserve one subscription', async (t) => {
  const f = fixture(t, true)
  assert.equal(f.sockets.length, 0)
  document.hidden = false
  document.dispatchEvent(new Event('visibilitychange'))
  assert.equal(f.sockets.length, 1)
  for (const [target, hide, show] of [
    [document, 'visibilitychange', 'visibilitychange'],
    [document, 'freeze', 'resume'],
    [window, 'pagehide', 'pageshow'],
    [window, 'offline', 'online'],
  ]) {
    const old = f.sockets.at(-1)
    const stale = old.onmessage
    if (hide === 'visibilitychange') document.hidden = true
    target.dispatchEvent(new Event(hide))
    assert.ok(old.closed && f.servers.at(-1).signal.aborted && f.monitors.at(-1).signal.aborted)
    assert.equal(f.active.at(-1), false)
    document.hidden = false
    target.dispatchEvent(new Event(show))
    window.dispatchEvent(new Event('focus'))
    window.dispatchEvent(new Event('pageshow'))
    assert.equal(f.sockets.filter((s) => !s.closed).length, 1)
    assert.equal(f.active.at(-1), true)
    stale({ data: '{"type":"servers","data":[{"id":100}]}' })
  }
  f.stop()
  window.dispatchEvent(new Event('focus'))
  t.mock.timers.tick(60000)
  await flush()
  assert.equal(f.sockets.length, 5)
  assert.equal(f.servers.length, 5)
  assert.deepEqual(f.rows, [])
})

test('live frames bypass hung HTTP and take precedence over a late snapshot', async (t) => {
  const f = fixture(t)
  f.sockets[0].push(2)
  f.servers[0].reply([{ id: 1 }])
  await flush()
  assert.deepEqual(f.rows, [2])
  for (let i = 0; i < 8; i++) {
    t.mock.timers.tick(3000)
    f.sockets[0].push(i + 3)
    await flush()
  }
  assert.equal(f.sockets.length, 1)
  assert.equal(f.servers.length, 1)
  assert.ok(f.monitors[0].signal.aborted)
  assert.equal(f.monitors.length, 2)
})

test('silent open socket uses HTTP fallback and reconnects without a close event', async (t) => {
  const f = fixture(t)
  f.sockets[0].push(1)
  t.mock.timers.tick(6000)
  assert.equal(f.servers.length, 1) // initial fetch still in flight
  t.mock.timers.tick(2000)
  await flush()
  assert.ok(f.servers[0].signal.aborted)
  t.mock.timers.tick(1000)
  f.servers[1].reply([{ id: 2 }])
  await flush()
  assert.deepEqual(f.rows, [1, 2])
  t.mock.timers.tick(3000)
  assert.ok(f.sockets[0].closed)
  t.mock.timers.tick(1000)
  f.sockets[1].push(3)
  assert.deepEqual(f.rows, [1, 2, 3])
})

test('focus after sleep checks wall time even before suspended timers run', (t) => {
  const f = fixture(t)
  f.sockets[0].push(1)
  t.mock.timers.setTime(Date.now() + 60000)
  window.dispatchEvent(new Event('focus'))
  assert.ok(f.sockets[0].closed)
  assert.equal(f.servers.length, 2)
  assert.equal(f.sockets.length, 2)
})

test('socket errors back off, recover and stop retrying when the page locks', async (t) => {
  const f = fixture(t)
  f.sockets[0].onerror()
  t.mock.timers.tick(1000)
  f.sockets[1].onclose()
  t.mock.timers.tick(1000)
  assert.equal(f.sockets.length, 2)
  t.mock.timers.tick(1000)
  f.sockets[2].push(1)
  f.sockets[2].onclose()
  t.mock.timers.tick(1000)
  assert.equal(f.sockets.length, 4)
  f.monitors[0].reply({ error: 'status_locked' }, false)
  await flush()
  assert.ok(f.locked && f.sockets[3].closed)
  window.dispatchEvent(new Event('pageshow'))
  t.mock.timers.tick(60000)
  assert.equal(f.sockets.length, 4)
})

test('stale indicator follows valid data, not just an open socket', async (t) => {
  const f = fixture(t)
  f.sockets[0].push(1)
  t.mock.timers.tick(12000)
  await flush()
  assert.ok(f.stale)
  t.mock.timers.tick(3000)
  f.servers.at(-1).reply([{ id: 2 }])
  await flush()
  assert.equal(f.stale, false)
  window.dispatchEvent(new Event('offline'))
  assert.ok(f.stale)
  window.dispatchEvent(new Event('online'))
  f.sockets.at(-1).push(3)
  assert.equal(f.stale, false)
})

test('monitor failures expire independently of a healthy server feed', async (t) => {
  const f = fixture(t)
  f.monitors[0].reply([{ id: 1, last_success: true }])
  await flush()
  assert.equal(f.monitorsStale, false)
  for (const failure of ['http', 'timeout', 'invalid', 'recovered']) {
    for (let i = 0; i < 5; i++) {
      f.sockets[0].push(1)
      t.mock.timers.tick(3000)
      await flush()
    }
    const poll = f.monitors.at(-1)
    if (failure === 'http') poll.reply({}, false)
    if (failure === 'invalid') poll.reply(null)
    if (failure === 'timeout') {
      f.sockets[0].push(1)
      t.mock.timers.tick(8000)
      assert.ok(poll.signal.aborted)
    }
    if (failure === 'recovered') poll.reply([{ id: 1, last_success: true }])
    await flush()
    f.sockets[0].push(1)
    assert.equal(f.monitorsStale, failure !== 'recovered')
    assert.equal(f.stale, false)
  }
  window.dispatchEvent(new Event('offline'))
  assert.ok(f.monitorsStale)
})
