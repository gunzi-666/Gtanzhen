<script setup>
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { api } from '../../api'
import { fmtBytes, fmtTime, tagColor } from '../../format'
import { copyWithToast, toast } from '../../clipboard'
import { confirmDialog } from '../../dialog'
import { installCommand } from '../../installCommand'
import ServerGroups from '../../components/ServerGroups.vue'
import ServerGroupField from '../../components/ServerGroupField.vue'

const servers = shallowRef([])
const saving = ref(false)
const selected = ref(new Set())
const groupTargets = shallowRef(null)
const loadError = ref('')
const showModal = ref(false)
const editing = ref(null)
const form = ref({ name: '', note: '', sort_order: 0, hidden: false, expire_date: '', tags_text: '', group: '', reset_day: 1 })

function tagStyle(t) {
  const c = tagColor(t)
  return { '--tag-color': c }
}

// 标签输入框（逗号分隔，兼容中文逗号）↔ 数组。
function parseTags(text) {
  return text.split(/[,，]/).map((t) => t.trim()).filter(Boolean)
}

const settings = ref({ github_repo: '', public_ws_url: '', agent_name: '' })
const settingsReady = ref(false)
// 最新 Agent 版本（来自 GitHub Release），已是最新的机器不显示升级按钮。
const latestVersion = ref('')

// 筛选条件：分组 / 在线状态 / 关键字（名称、IP、备注、标签）。
const filterGroup = ref(null)
const filterStatus = ref('all')
const keyword = ref('')

// 用 null 表示全部，空串表示未分组，避免与真实组名冲突。
const counts = computed(() => {
  const result = new Map()
  for (const s of servers.value) result.set(s.group, (result.get(s.group) || 0) + 1)
  return result
})
const groups = computed(() => [...counts.value].filter(([name]) => name).map(([name, count]) => ({ name, count })))
const filtered = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  return servers.value.filter((s) => {
    if (filterGroup.value !== null && s.group !== filterGroup.value) return false
    if (filterStatus.value === 'online' && !s.online) return false
    if (filterStatus.value === 'offline' && s.online) return false
    if (kw) {
      const hay = [s.name, s.ipv4, s.ipv6, s.note, s.group, ...(s.tags || [])].join(' ').toLowerCase()
      if (!hay.includes(kw)) return false
    }
    return true
  })
})

const selectedRows = computed(() => filtered.value.filter(s => selected.value.has(s.id)))
const allChecked = computed(() => filtered.value.length > 0 && selectedRows.value.length === filtered.value.length)
function checkVisible(checked) {
  selected.value = new Set(checked ? filtered.value.map(s => s.id) : [])
}
watch([filterGroup, filterStatus, keyword], () => checkVisible(false))

function viewGroup(group) {
  groupTargets.value = null
  filterGroup.value = group
  filterStatus.value = 'all'
  keyword.value = ''
  checkVisible(false)
}

function groupChanged({ source_group, group }) {
  groupTargets.value = null
  checkVisible(false)
  if (source_group && filterGroup.value === source_group) filterGroup.value = group
  load()
}

let pending
async function load() {
  if (disposed) return
  pending?.abort()
  const controller = new AbortController()
  pending = controller
  const timeout = setTimeout(() => controller.abort(), 10000)
  try {
    const rows = await api.get('/api/admin/servers', controller.signal)
    if (controller.signal.aborted) return
    if (!Array.isArray(rows)) throw new Error('invalid server list')
    servers.value = rows
    loadError.value = ''
    if (filterGroup.value !== null && !counts.value.has(filterGroup.value)) filterGroup.value = null
  } catch (e) {
    if (disposed || pending !== controller) return
    if (e.message === 'unauthorized') {
      servers.value = []
      checkVisible(false)
      loadError.value = '登录已过期，请重新登录'
    } else {
      loadError.value = '服务器列表加载失败'
    }
  } finally {
    clearTimeout(timeout)
    if (pending === controller) pending = null
  }
}

function refreshOnReturn() {
  if (!document.hidden && !showModal.value && !correcting.value && !groupTargets.value) load()
}

// 是否已是最新版（最新版本未知时视为“不确定”，按钮保留）。
function isLatest(s) {
  return latestVersion.value && s.agent_version === latestVersion.value
}

// 面板对外 WS 地址：优先用设置，否则用浏览器当前访问的地址自动推导。
function wsURL() {
  if (settings.value.public_ws_url) return settings.value.public_ws_url
  const proto = location.protocol === 'https:' ? 'wss' : 'ws'
  return `${proto}://${location.host}/api/agent`
}

async function copyCmd(s) {
  try {
    const { ticket } = await api.post(`/api/admin/servers/${s.id}/install-ticket`, {})
    await copyWithToast(installCommand(settings.value, wsURL(), ticket), '安装命令已复制，5 分钟内限用一次')
  } catch (e) {
    toast(e.message || '生成安装命令失败', 3500)
  }
}

// 到期时间：unix 秒 ↔ 日期输入框（当天 23:59:59 到期）。
function tsToDate(ts) {
  if (!ts) return ''
  const d = new Date(ts * 1000)
  const p = (n) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}
function dateToTs(str) {
  if (!str) return 0
  return Math.floor(new Date(`${str}T23:59:59`).getTime() / 1000)
}
// 剩余天数徽章：<0 已到期，<=3 天临期高亮。
function expiryInfo(s) {
  if (!s.expires_at) return null
  const remaining = s.expires_at * 1000 - Date.now()
  if (remaining <= 0) return { text: '已到期', cls: 'crit' }
  const days = Math.ceil(remaining / 86400000)
  if (days <= 3) return { text: `剩 ${days} 天`, cls: 'crit' }
  if (days <= 14) return { text: `剩 ${days} 天`, cls: 'warn' }
  return { text: `剩 ${days} 天`, cls: '' }
}

function openCreate() {
  editing.value = null
  form.value = { name: '', note: '', sort_order: 0, hidden: false, expire_date: '', tags_text: '', group: filterGroup.value || '', reset_day: 1 }
  showModal.value = true
}
function openEdit(s) {
  editing.value = s
  form.value = {
    name: s.name, note: s.note, sort_order: s.sort_order, hidden: s.hidden,
    expire_date: tsToDate(s.expires_at),
    tags_text: (s.tags || []).join(', '),
    group: s.group || '',
    reset_day: s.reset_day || 1,
  }
  showModal.value = true
}

async function save() {
  const f = form.value
  if (!f.name.trim() || saving.value) return
  saving.value = true
  const body = { name: f.name.trim(), note: f.note, group: f.group.trim() }
  try {
    if (editing.value) {
      await api.put(`/api/admin/servers/${editing.value.id}`, {
        ...body,
        sort_order: f.sort_order, hidden: f.hidden, expires_at: f.expire_date === tsToDate(editing.value.expires_at) ? editing.value.expires_at : dateToTs(f.expire_date),
        tags: parseTags(f.tags_text), reset_day: Math.min(28, Math.max(1, Number(f.reset_day) || 1)),
      })
    } else {
      await api.post('/api/admin/servers', body)
      if (filterGroup.value !== null) filterGroup.value = body.group
      keyword.value = ''
      filterStatus.value = 'all'
    }
    showModal.value = false
    await load()
  } catch (e) {
    toast(e.message || '保存失败')
  } finally {
    saving.value = false
  }
}

async function remove(s) {
  if (!(await confirmDialog(`确定删除「${s.name}」及其历史数据？此操作不可恢复。`, { title: '删除服务器', okText: '删除', danger: true }))) return
  try {
    await api.del(`/api/admin/servers/${s.id}`)
    selected.value.delete(s.id)
    await load()
  } catch (e) {
    toast(e.message || '删除失败')
  }
}

async function copySecret(s) {
  try {
    const { secret } = await api.post(`/api/admin/servers/${s.id}/secret`, {})
    if (!secret) throw new Error('密钥不可用')
    await copyWithToast(secret, '密钥已复制，请勿分享')
  } catch (e) {
    toast(e.message || '复制失败')
  }
}

async function rotateSecret(s) {
  if (!(await confirmDialog(`轮换「${s.name}」密钥将立即断开当前 Agent，旧密钥和安装命令失效。请用新的一键命令重新安装，已累计流量会保留。`, { title: '轮换密钥', okText: '确认轮换', danger: true }))) return
  try {
    await api.post(`/api/admin/servers/${s.id}/rotate-secret`, {})
    toast('密钥已轮换，请重新复制安装命令')
    await load()
  } catch (e) {
    toast(e.message || '轮换失败')
  }
}

async function copyIP(ip) {
  if (ip) await copyWithToast(ip, 'IP 已复制')
}

const correcting = ref(null)
const inbound = ref('')
const outbound = ref('')
const savingTraffic = ref(false)

function openCorrection(s) {
  correcting.value = s
  inbound.value = outbound.value = ''
}

function toBytes(value) {
  if (value === '' || !(Number(value) >= 0)) return null
  const bytes = Math.round(Number(value) * 1024 ** 3)
  return Number.isSafeInteger(bytes) ? bytes : null
}

async function correctTraffic() {
  const s = correcting.value
  const trafficIn = toBytes(inbound.value)
  const trafficOut = toBytes(outbound.value)
  if (trafficIn === null || trafficOut === null) return toast('请填写有效的入站和出站流量')
  if (savingTraffic.value) return
  savingTraffic.value = true
  try {
    if (!(await confirmDialog(`将「${s.name}」本期累计覆盖为入站 ${inbound.value} GiB、出站 ${outbound.value} GiB。此操作无法撤销。`, {
      title: '确认校正流量', okText: '确认覆盖', danger: true,
    }))) return
    await api.put(`/api/admin/servers/${s.id}/traffic`, {
      traffic_period: s.traffic_period, reset_day: s.reset_day,
      traffic_in: trafficIn, traffic_out: trafficOut,
    })
    correcting.value = null
    toast('本期流量已校正')
    await load().catch(() => toast('请刷新列表查看最新数据'))
  } catch (e) {
    toast(e.message || '流量校正失败')
  } finally {
    savingTraffic.value = false
  }
}

// Agent 升级：下发后 Agent 下载最新版替换自身并重启，期间会短暂离线。
const upgrading = ref(new Set())
let refreshTimer
let disposed = false
onBeforeUnmount(() => {
  disposed = true
  pending?.abort()
  document.removeEventListener('visibilitychange', refreshOnReturn)
  clearTimeout(refreshTimer)
})
async function upgradeAgent(s) {
  if (!(await confirmDialog(`向「${s.name}」下发 Agent 升级任务？\nAgent 需预先配置可信升级公钥，验签通过后才会更新并自动重启。`, { title: '升级 Agent', okText: '升级' }))) return
  if (upgrading.value.has(s.id)) return
  upgrading.value.add(s.id)
  try {
    const res = await api.post(`/api/admin/servers/${s.id}/upgrade`, {})
    toast(res.output || '升级任务已完成，Agent 正在重启')
    // 等 Agent 重启回连后刷新版本号。
    clearTimeout(refreshTimer)
    if (!disposed) refreshTimer = setTimeout(load, 8000)
  } catch (e) {
    toast('升级失败：' + (e.message || e), 3500)
  } finally {
    upgrading.value.delete(s.id)
  }
}

onMounted(() => {
  document.addEventListener('visibilitychange', refreshOnReturn)
  load()
  api.get('/api/admin/settings').then(data => {
    if (!data) throw new Error('invalid settings')
    settings.value = data
    settingsReady.value = true
  })
    .catch(() => toast('安装设置读取失败，请刷新页面'))
  api.get('/api/admin/agent-latest').then(data => { latestVersion.value = data.version || '' }).catch(() => {})
})
</script>

<template>
  <div>
    <div class="page-head">
      <h2>服务器</h2>
      <div class="head-btns">
        <RouterLink class="btn-like ghost" to="/admin/settings?tab=install">安装设置</RouterLink>
        <button class="ghost" @click="groupTargets = []">分组管理</button>
        <button @click="openCreate">+ 添加服务器</button>
      </div>
    </div>

    <div v-if="loadError" role="alert" class="load-error">
      {{ loadError }}
      <RouterLink v-if="loadError.includes('登录')" to="/login">重新登录</RouterLink>
      <button v-else class="ghost small" @click="load">重新加载</button>
    </div>
    <div class="filter-bar card">
      <select v-model="filterGroup" aria-label="筛选分组">
        <option :value="null">全部分组</option>
        <option value="">未分组（{{ counts.get('') || 0 }}）</option>
        <option v-for="g in groups" :key="g.name" :value="g.name">{{ g.name }}（{{ g.count }}）</option>
      </select>
      <select v-model="filterStatus" aria-label="筛选状态">
        <option value="all">全部状态</option>
        <option value="online">仅在线</option>
        <option value="offline">仅离线</option>
      </select>
      <input v-model="keyword" class="search" type="search" aria-label="搜索服务器" placeholder="搜索名称 / IP / 分组 / 备注 / 标签" />
      <span class="muted count">{{ filtered.length }} / {{ servers.length }} 台</span>
      <div v-if="selectedRows.length" class="selection">
        <span>已选 {{ selectedRows.length }} 台</span>
        <button class="small" @click="groupTargets = selectedRows">移动到分组</button>
        <button class="small ghost" @click="checkVisible(false)">取消选择</button>
      </div>
    </div>

    <ServerGroups v-if="groupTargets" :servers="servers" :groups="groups" :targets="groupTargets"
                  @close="groupTargets = null" @filter="viewGroup" @changed="groupChanged" />

    <div class="card table-card">
      <table>
        <thead>
          <tr>
            <th class="select-cell">
              <input id="select-current" type="checkbox" aria-label="全选筛选结果" :checked="allChecked" :disabled="!filtered.length"
                     :indeterminate="selectedRows.length > 0 && !allChecked" @change="checkVisible($event.target.checked)" />
              <label for="select-current" class="mobile-only">全选筛选结果</label>
            </th>
            <th>ID</th><th>名称</th><th>分组</th><th>IP</th><th>状态</th><th>版本</th><th>到期</th><th>备注</th><th>Secret</th><th class="action-heading">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="s in filtered" :key="s.id" :class="{ checked: selected.has(s.id) }">
            <td class="select-cell"><input type="checkbox" v-model="selected" :value="s.id" :aria-label="'选择 ' + s.name + ' #' + s.id" /></td>
            <td class="muted" :title="'创建于 ' + fmtTime(s.created_at)">{{ s.id }}</td>
            <td class="name-cell">
              {{ s.name }}
              <span v-for="t in (s.tags || [])" :key="t" class="tag" :style="tagStyle(t)">{{ t }}</span>
              <span v-if="s.hidden" class="chip">隐藏</span>
            </td>
            <td>
              <button class="group-switch" :title="'调整「' + s.name + '」的分组'" @click="groupTargets = [s]">
                <span>{{ s.group || '未分组' }}</span>
                <svg width="12" height="12" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="m4 6 4 4 4-4"/></svg>
              </button>
            </td>
            <td>
              <div v-if="s.ipv4 || s.ipv6" class="ip-cell">
                <code v-if="s.ipv4" class="ip" title="点击复制" @click="copyIP(s.ipv4)">{{ s.ipv4 }}</code>
                <code v-if="s.ipv6" class="ip v6" title="点击复制" @click="copyIP(s.ipv6)">{{ s.ipv6 }}</code>
              </div>
              <span v-else class="muted" title="Agent 尚未连接过，暂无 IP">-</span>
            </td>
            <td>
              <span class="badge" :class="s.online ? 'online' : 'offline'">{{ s.online ? '在线' : '离线' }}</span>
            </td>
            <td class="muted version-cell">
              <span class="mobile-only">版本 </span>{{ s.agent_version || '-' }}<span v-if="isLatest(s)" class="latest-mark" title="已是最新版本">✓</span>
            </td>
            <td class="expiry-cell">
              <span class="mobile-only muted">到期 </span>
              <template v-if="expiryInfo(s)">
                <span class="expiry" :class="expiryInfo(s).cls">{{ tsToDate(s.expires_at) }}（{{ expiryInfo(s).text }}）</span>
              </template>
              <span v-else class="muted">-</span>
            </td>
            <td class="muted note-cell" :class="{ blank: !s.note }"><span class="mobile-only">备注 </span>{{ s.note || '-' }}</td>
            <td class="secret-cell">
              <span class="mobile-only muted">Secret </span><code class="secret">{{ s.secret_hint || "••••" }}</code>
              <button class="ghost small" @click="copySecret(s)">复制</button>
              <button class="ghost small" @click="rotateSecret(s)">轮换</button>
            </td>
            <td><div class="row-actions">
              <button class="ghost small" :disabled="!settingsReady" @click="copyCmd(s)">一键命令</button>
              <button v-if="!isLatest(s)" class="ghost small" :disabled="!s.online || upgrading.has(s.id)" @click="upgradeAgent(s)">
                {{ upgrading.has(s.id) ? '升级中…' : '升级' }}
              </button>
              <button class="ghost small" @click="openEdit(s)">编辑</button>
              <button class="ghost small" @click="openCorrection(s)">校正流量</button>
              <button class="danger small" @click="remove(s)">删除</button>
            </div></td>
          </tr>
          <tr v-if="servers.length === 0"><td colspan="11" class="muted" style="text-align:center">暂无服务器</td></tr>
          <tr v-else-if="filtered.length === 0"><td colspan="11" class="muted" style="text-align:center">没有符合筛选条件的服务器</td></tr>
        </tbody>
      </table>
    </div>

    <div v-if="settingsReady" class="install-hint card">
      <b>Agent 安装方式：</b>
      <div class="muted" style="margin:6px 0">推荐：点击每台服务器的「一键命令」，复制后在目标机器（Linux）以 root 运行，自动下载 Agent 并注册为 systemd 服务上线。面板地址默认取当前浏览器访问的地址（{{ wsURL() }}），也可在「设置」页固定指定。</div>
      <div class="muted">安装命令 5 分钟内仅可使用一次，重新复制或退出登录后旧命令失效。换机时建议先轮换密钥。公网连接请使用 WSS，手动运行可用 <code>probe-agent -server {{ wsURL() }} -secret-file /opt/probe-agent/agent.secret</code></div>
      <div class="muted" style="margin-top:6px">多实例：目标机器需要连接多个面板时，在「设置」页填写 Agent 实例名，一键命令会自动追加 <code style="display:inline;padding:2px 6px">--name 实例名</code>，多个 Agent 可共存互不影响。当前实例名：<b>{{ settings.agent_name || '（默认 probe-agent）' }}</b></div>
      <div v-if="!settings.github_repo" class="warn-tip">
        提示：尚未在「设置」页填写 GitHub 仓库，一键命令暂用默认仓库。
      </div>
    </div>

    <div v-if="correcting" class="modal-mask" @click.self="!savingTraffic && (correcting = null)">
      <form class="modal" @submit.prevent="correctTraffic" role="dialog" aria-modal="true" aria-labelledby="traffic-title">
        <h3 id="traffic-title">校正本期流量 · {{ correcting.name }}</h3>
        <p class="muted">账期从 {{ correcting.traffic_period }}-{{ String(correcting.reset_day).padStart(2, '0') }} 开始</p>
        <p>当前入站 {{ fmtBytes(correcting.traffic_in) }}，出站 {{ fmtBytes(correcting.traffic_out) }}</p>
        <div class="form-row">
          <label for="traffic-in">校正后入站（GiB）</label>
          <input id="traffic-in" v-model="inbound" type="number" min="0" step="any" required />
        </div>
        <div class="form-row">
          <label for="traffic-out">校正后出站（GiB）</label>
          <input id="traffic-out" v-model="outbound" type="number" min="0" step="any" required />
        </div>
        <p class="muted">请按账单填写。两项都填 0 可清零本期流量。下一次采样建立起点，其他账期不受影响。</p>
        <div class="actions">
          <button type="button" class="ghost" :disabled="savingTraffic" @click="correcting = null">取消</button>
          <button :disabled="savingTraffic" type="submit">校正本期流量</button>
        </div>
      </form>
    </div>

    <div v-if="showModal" class="modal-mask" @click.self="!saving && (showModal = false)">
      <form class="modal" @submit.prevent="save" @keydown.esc="!saving && (showModal = false)">
        <h3>{{ editing ? '编辑服务器' : '添加服务器' }}</h3>
        <div class="form-row">
          <label for="server-name">名称</label>
          <input id="server-name" v-model="form.name" required placeholder="例如 香港节点" />
        </div>
        <div class="form-row">
          <label>备注</label>
          <input v-model="form.note" />
        </div>
        <ServerGroupField v-model="form.group" :groups="groups" :samples="[{ name: form.name, tags: parseTags(form.tags_text), group: editing?.group }]" />
        <template v-if="editing">
          <div class="form-row">
            <label>个性标签（逗号分隔，显示在状态页）</label>
            <input v-model="form.tags_text" placeholder="例如 香港, 大带宽, 生产" />
            <div class="tag-preview" v-if="parseTags(form.tags_text).length">
              <span v-for="t in parseTags(form.tags_text)" :key="t" class="tag" :style="tagStyle(t)">{{ t }}</span>
            </div>
          </div>
          <div class="form-row">
            <label>到期时间（留空 = 不设置，用于到期提醒）</label>
            <input v-model="form.expire_date" type="date" />
          </div>
          <div class="form-row">
            <label>流量重置日（1-28，每月这一天起重新累计月流量，对应商家账单日）</label>
            <input v-model.number="form.reset_day" type="number" min="1" max="28" />
          </div>
          <div class="form-row">
            <label>排序值（越小越靠前）</label>
            <input v-model.number="form.sort_order" type="number" />
          </div>
          <div class="form-row checkbox-row">
            <label><input type="checkbox" v-model="form.hidden" class="cb" /> 在公开状态页隐藏</label>
          </div>
        </template>
        <div class="actions">
          <button class="ghost" type="button" :disabled="saving" @click="showModal = false">取消</button>
          <button type="submit" :disabled="saving || !form.name.trim()">{{ saving ? '保存中…' : '保存' }}</button>
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.secret {
  font-family: monospace;
  margin-right: 8px;
}
.ip-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.ip {
  font-family: monospace;
  font-size: 12.5px;
  cursor: pointer;
}
.ip.v6 {
  font-size: 11.5px;
  opacity: 0.75;
}
.ip:hover {
  text-decoration: underline;
}
.load-error {
  margin-bottom: 12px;
  color: var(--red);
}
.filter-bar {
  position: sticky;
  top: 0;
  z-index: 2;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 10px;
  padding: 10px 14px;
  margin-bottom: 12px;
}
.filter-bar select {
  width: auto;
  min-width: 115px;
  max-width: 200px;
}
.filter-bar .search {
  flex: 1;
  min-width: 170px;
  max-width: 320px;
}
.filter-bar .count {
  margin-left: auto;
  font-size: 13px;
  white-space: nowrap;
}
.selection {
  display: flex;
  gap: 8px;
  align-items: center;
  font-size: 13px;
  white-space: nowrap;
}
.row-actions {
  display: flex;
  gap: 6px;
  justify-content: flex-end;
}
.table-card {
  padding: 6px 10px;
  overflow-x: auto;
}
th, td {
  padding: 10px 8px;
  white-space: nowrap;
}
.name-cell, td:nth-child(9) {
  min-width: 6em;
  max-width: 15em;
  white-space: normal;
  overflow-wrap: anywhere;
}
.action-heading { text-align: right; }
.select-cell { width: 32px; }
.mobile-only { display: none; }
.select-cell input {
  width: 15px;
  height: 15px;
  margin: 0;
  vertical-align: middle;
  cursor: pointer;
  color-scheme: dark;
  accent-color: var(--accent);
}
html.light .select-cell input { color-scheme: light; }
tr.checked { background: rgba(59, 130, 246, .08); }
.group-switch {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 150px;
  padding: 4px 7px;
  background: var(--muted);
  color: var(--text);
  font-size: 12.5px;
}
.group-switch span {
  overflow: hidden;
  text-overflow: ellipsis;
}
.group-switch svg { color: var(--text-dim); flex-shrink: 0; }
.group-switch:hover { border-color: var(--input-border); }
.install-hint { overflow-wrap: anywhere; }

.install-hint {
  margin-top: 16px;
}
.install-hint code {
  display: block;
  background: var(--muted);
  border: 1px solid var(--border);
  padding: 8px 12px;
  border-radius: 8px;
  margin: 8px 0;
  font-family: monospace;
  font-size: 12.5px;
}
.checkbox-row .cb {
  width: auto;
  margin-right: 6px;
}
.head-btns {
  display: flex;
  gap: 10px;
}
.warn-tip {
  margin-top: 8px;
  color: var(--yellow);
  font-size: 13px;
}
.expiry {
  font-size: 13px;
}
.latest-mark {
  color: var(--green);
  margin-left: 4px;
  font-weight: 600;
}
.expiry.warn {
  color: var(--yellow);
}
.expiry.crit {
  color: var(--red);
}
.tag-preview {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  margin-top: 8px;
}
@media (max-width: 760px) {
  .page-head, .head-btns { flex-wrap: wrap; gap: 8px; }
  .head-btns button, .head-btns .btn-like { padding: 7px 10px; }
  .filter-bar { padding: 8px; gap: 8px; }
  .filter-bar select { flex: 1; min-width: 100px; max-width: none; }
  .filter-bar .search { max-width: none; }
  .filter-bar .count { font-size: 12px; }
  .selection { width: 100%; justify-content: flex-end; }
  .selection span { margin-right: auto; }
}
@media (max-width: 760px) {
  .mobile-only { display: inline; margin-right: 4px; }
  .table-card { padding: 0 12px; }
  table, thead, tbody, thead tr { display: block; }
  thead th:not(.select-cell), .note-cell.blank { display: none; }
  thead .select-cell { display: flex; gap: 10px; align-items: center; width: 100%; }
  tbody tr {
    display: grid;
    grid-template-columns: 16px auto minmax(0, 1fr) auto;
    gap: 8px;
    align-items: center;
    border-bottom: 1px solid var(--border);
    padding: 12px 6px;
  }
  tbody tr:last-child { border: 0; }
  tbody td { padding: 0; border: none; font-size: 12.5px; }
  .name-cell, td:nth-child(9) { min-width: 0; max-width: none; }
  .name-cell { font-size: 14px; font-weight: 600; }
  td:nth-child(6) { grid-area: 1 / 4; text-align: right; }
  td:nth-child(4) { grid-area: 2 / 4; text-align: right; }
  td:nth-child(5) { grid-area: 2 / 2 / 3 / 4; }
  .group-switch { max-width: 114px; }
  .ip { white-space: normal; overflow-wrap: anywhere; }
  .version-cell { grid-column: 2 / 4; white-space: normal; overflow-wrap: anywhere; }
  .expiry-cell { grid-column: 2 / -1; white-space: normal; }
  .secret-cell { grid-column: 2 / -1; }
  .note-cell { grid-column: 2 / -1; }
  td:last-child { grid-column: 1 / -1; }
  .row-actions { flex-wrap: wrap; justify-content: flex-start; }
  .row-actions button.small { padding: 5px 8px; }
}
@media (max-height: 520px) {
  .filter-bar { position: static; }
}
</style>
