// 统一的 API 封装，所有请求携带 cookie（credentials: include）。

import { requestPassword } from './dialog.js'

let verification
async function reauthenticate() {
  const password = await requestPassword()
  if (!password) throw new Error('已取消验证')
  return request('/api/admin/reauth', { method: 'POST', body: JSON.stringify({ password }) }, false)
}

async function request(url, options = {}, canRetry = true) {
  const res = await fetch(url, {
    credentials: 'include',
    headers: { 'Content-Type': 'application/json' },
    ...options,
  })
  const text = await res.text()
  let data = null
  try {
    data = text ? JSON.parse(text) : null
  } catch {
    // 非 JSON 响应
  }
  if (canRetry && res.status === 403 && data?.error === 'reauth_required' && url.startsWith('/api/admin/')) {
    // 只重试服务端确认尚未执行的操作，不对超时或网络错误重发。
    verification ??= reauthenticate().finally(() => { verification = null })
    await verification
    return request(url, options, false)
  }
  if (!res.ok) {
    // 后端 401 会带具体原因（unauthorized / status_locked）。
    throw new Error((data && data.error) || res.statusText || 'request failed')
  }
  return data
}

export const api = {
  get: (url, signal) => request(url, { signal }),
  post: (url, body) => request(url, { method: 'POST', body: JSON.stringify(body) }),
  put: (url, body) => request(url, { method: 'PUT', body: JSON.stringify(body) }),
  del: (url) => request(url, { method: 'DELETE' }),
}

// 公开状态请求需要同时响应页面退出和超时，防止挂起的请求永久占用轮询。
async function publicGet(url, signal) {
  const controller = new AbortController()
  const abort = () => controller.abort()
  if (signal?.aborted) abort()
  else signal?.addEventListener('abort', abort, { once: true })
  const timeout = setTimeout(abort, 8000)
  try {
    return await request(url, { signal: controller.signal, cache: 'no-store' })
  } finally {
    clearTimeout(timeout)
    signal?.removeEventListener('abort', abort)
  }
}

export const fetchPublicServers = (signal) => publicGet('/api/public/servers', signal)
export const fetchHistory = (serverId, hours, signal) =>
  publicGet(`/api/public/history?server_id=${serverId}&hours=${hours}`, signal)
export const fetchMonitors = (signal) => publicGet('/api/public/monitors', signal)
// 状态页密码解锁。
export const unlockStatus = (password) => api.post('/api/public/unlock', { password })
// 站点外观（站点名/背景图）。
export const fetchSite = () => api.get('/api/public/site')

// 认证。
export const login = (username, password) => api.post('/api/login', { username, password })
export const logout = () => api.post('/api/logout', {})
export async function isLoggedIn() {
  try {
    const r = await api.get('/api/me')
    return !!r.logged_in
  } catch {
    return false
  }
}

// 打开浏览器实时推送 WebSocket。
export function openLiveSocket(onServers) {
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  const ws = new WebSocket(`${proto}://${location.host}/api/ws`)
  ws.onmessage = (ev) => {
    try {
      const msg = JSON.parse(ev.data)
      if (msg.type === 'servers' && Array.isArray(msg.data)) onServers(msg.data)
    } catch {
      // 忽略解析错误
    }
  }
  return ws
}
