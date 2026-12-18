// 亮/暗主题切换：类名挂在 <html> 上，选择记忆到 localStorage。
const KEY = 'probe_theme'

// 存储被禁用或配额已满时，仍然允许用户在本页切换主题与视图。
export function readPreference(key, fallback) {
  try {
    return localStorage.getItem(key) ?? fallback
  } catch {
    return fallback
  }
}

export function savePreference(key, value) {
  try {
    localStorage.setItem(key, value)
  } catch {
    // 仅保留当前页面状态。
  }
}

export function getTheme() {
  return readPreference(KEY, 'dark') === 'light' ? 'light' : 'dark'
}

export function applyTheme(theme) {
  document.documentElement.classList.toggle('light', theme === 'light')
}

export function toggleTheme() {
  const next = document.documentElement.classList.contains('light') ? 'dark' : 'light'
  savePreference(KEY, next)
  applyTheme(next)
  // 通知需要重绘的组件（如 ECharts 图表）。
  window.dispatchEvent(new CustomEvent('probe-theme'))
  return next
}
