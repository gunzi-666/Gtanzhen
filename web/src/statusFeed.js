import { fetchPublicServers, fetchMonitors, openLiveSocket } from './api.js'

// 面板每 3 秒广播一次。连接即便仍是 OPEN，长时间没有有效帧也要恢复。
const pushPeriod = 3000
const fallbackPeriod = 2 * pushPeriod
const staleAfter = 4 * pushPeriod

// 同一个标签页同时只有一份订阅。切换标签、恢复缓存页、系统睡眠和网络恢复
// 可能触发不同的事件，多次唤醒不应重复发请求或重复注册定时器。
export function subscribeStatus({ onServers, onMonitors, onMonitorsStale, onLocked, onActive, onStale }) {
  const events = new AbortController()
  const options = { signal: events.signal }
  let session

  function pause() {
    if (!session) return
    session.close()
    session = null
    onActive(false)
    onMonitorsStale?.()
  }

  function stop() {
    events.abort()
    pause()
  }

  function wake() {
    if (document.hidden) return pause()
    if (session && !session.stale()) return
    pause()
    session = startFeed(onServers, onMonitors, onMonitorsStale, onStale, () => {
      stop()
      onLocked()
    })
    onActive(true)
  }

  document.addEventListener('visibilitychange', wake, options)
  document.addEventListener('freeze', pause, options)
  document.addEventListener('resume', wake, options)
  window.addEventListener('pagehide', pause, options)
  window.addEventListener('pageshow', wake, options)
  window.addEventListener('offline', () => {
    pause()
    onStale?.()
  }, options)
  window.addEventListener('online', wake, options)
  window.addEventListener('focus', wake, options)
  wake()
  return stop
}

function startFeed(onServers, onMonitors, onMonitorsStale, onStale, lock) {
  const controller = new AbortController()
  const { signal } = controller
  let ws, retryTimer, monitorTimer
  let retryDelay = 1000
  let socketActivity, nextSnapshot
  let frame = 0
  let loading = false
  let lastData = Date.now()

  function update(rows) {
    lastData = Date.now()
    onServers(rows)
  }

  async function snapshot() {
    if (loading) return
    loading = true
    nextSnapshot = Date.now() + fallbackPeriod
    const before = frame
    try {
      const rows = await fetchPublicServers(signal)
      // 先到的实时帧比发起请求时的快照更新。
      if (!signal.aborted && before === frame && Array.isArray(rows)) update(rows)
    } catch (e) {
      if (!signal.aborted && e.message === 'status_locked') lock()
    } finally {
      loading = false
    }
  }

  async function pollMonitors() {
    try {
      const rows = await fetchMonitors(signal)
      if (signal.aborted) return
      if (Array.isArray(rows)) onMonitors(rows)
      else onMonitorsStale?.()
    } catch (e) {
      if (signal.aborted) return
      if (e.message === 'status_locked') return lock()
      // 服务器实时推送与服务监控是独立通道，推送正常不能证明上次探测仍有效。
      onMonitorsStale?.()
    }
    if (!signal.aborted) monitorTimer = setTimeout(pollMonitors, 15000)
  }

  function closeSocket() {
    if (!ws) return
    ws.onclose = ws.onerror = ws.onmessage = null
    ws.close()
    ws = null
  }

  function retry() {
    closeSocket()
    retryTimer = setTimeout(connect, retryDelay)
    retryDelay = Math.min(retryDelay * 2, 30000)
  }

  function connect() {
    socketActivity = Date.now()
    try {
      const current = openLiveSocket((rows) => {
        if (current !== ws || signal.aborted) return
        socketActivity = Date.now()
        nextSnapshot = socketActivity + fallbackPeriod
        retryDelay = 1000
        frame++
        update(rows)
      })
      ws = current
      current.onclose = current.onerror = () => {
        if (current === ws) retry()
      }
    } catch {
      retry()
    }
  }

  // 快照和 WebSocket 互不阻塞。推送断流时用 HTTP 继续更新，直至收到新帧。
  snapshot()
  connect()
  pollMonitors()
  const stale = () => Date.now() - socketActivity >= staleAfter
  const check = setInterval(() => {
    if (Date.now() - lastData >= staleAfter) onStale?.()
    if (ws && stale()) retry()
    if (Date.now() >= nextSnapshot) snapshot()
  }, pushPeriod)

  return {
    stale,
    close() {
      controller.abort()
      clearInterval(check)
      clearTimeout(retryTimer)
      clearTimeout(monitorTimer)
      closeSocket()
    },
  }
}
