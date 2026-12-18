// 只有临时、单次领用码进入剪贴板。长期密钥由目标机通过管道直接交给安装脚本。
export function installCommand(settings, address, ticket) {
  const repo = settings.github_repo || 'gunzi-666/Gtanzhen'
  const name = settings.agent_name || ''
  if (!/^[a-z0-9][a-z0-9-]{0,38}\/[a-z0-9_-][a-z0-9_.-]{0,99}$/i.test(repo) ||
      !/^[a-z0-9_][a-z0-9_-]{0,62}$/i.test(name || 'default')) throw new Error('请检查安装仓库或实例名')
  const url = new URL(address)
  const local = ['127.0.0.1', 'localhost', '[::1]'].includes(url.hostname)
  if (url.protocol !== 'wss:' && !(local && url.protocol === 'ws:')) {
    throw new Error('请在安装设置中填写 wss:// 面板地址')
  }
  if (url.username || url.password || url.search || url.hash || url.href.includes("'") ||
      !url.pathname.endsWith('/api/agent')) throw new Error('请检查面板地址，应以 /api/agent 结尾')
  if (!/^\d+\.[A-Za-z0-9]+$/.test(ticket)) throw new Error('安装凭据无效')
  const ws = url.href
  url.protocol = url.protocol === 'wss:' ? 'https:' : 'http:'
  const script = `https://raw.githubusercontent.com/${repo}/main/scripts/install-agent.sh`
  return `curl -fsSL --proto '=https' --proto-redir '=https' '${script}' -o agent.sh && sudo -v && ` +
    `printf '%s' '{"ticket":"${ticket}"}' | curl -fsS --max-time 30 -H 'Content-Type: application/json' --data-binary @- '${url.href}/enroll' | ` +
    `sudo REPO='${repo}' bash agent.sh '${ws}' --secret-stdin${name ? " --name '" + name + "'" : ''}`
}
