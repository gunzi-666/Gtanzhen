// 只展示所有已选服务器都匹配的名称或标签，由管理员确认目标分组。
export function groupSuggestions(servers, groups) {
  if (!servers.length) return []
  const names = servers.map(s => s.name.trim().toLowerCase())
  const first = servers[0]
  const commonTags = (first.tags || []).filter(tag => servers.every(s => s.tags?.includes(tag)))
  const matching = groups.map(g => g.name).filter(g => names.every(n => n.startsWith(g.toLowerCase())))
    .sort((a, b) => b.length - a.length)
  // 例如「东京节点 01」「东京节点 02」或「HK-01」「HK-02」。
  const name = first.name.trim().split(/[\s_|/·#-]/u)[0].replace(/\d+$/, '').replace(/(节点|服务器)$/, '')
  const candidates = [...matching, ...commonTags]
  if (name.length >= 2 && names.every(n => n.startsWith(name.toLowerCase()))) {
    const existing = groups.find(g => g.name.toLowerCase() === name.toLowerCase())
    if (existing || servers.length > 1 || name !== first.name.trim()) candidates.push(existing?.name || name)
  }
  return [...new Set(candidates)].filter(v => v && !servers.every(s => s.group === v)).slice(0, 3)
}
