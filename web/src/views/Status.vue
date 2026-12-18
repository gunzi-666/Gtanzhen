<script setup>
import { nextTick, onMounted, ref, shallowRef, computed, watch } from 'vue'
import { unlockStatus, fetchSite } from '../api'
import { subscribeStatus } from '../statusFeed'
import { fmtBytes, fmtSpeed, fmtUptime, fmtTime, fmtPercent, barLevel, tagColor, cpuSummary } from '../format'
import { getTheme, toggleTheme, readPreference, savePreference } from '../theme'
import ServerCard from '../components/ServerCard.vue'
import ServerDetail from '../components/ServerDetail.vue'

// 推送和轮询都整批替换数据，不为每条指标建立深层响应式代理。
const servers = shallowRef([])
const hasSnapshot = ref(false)
const stale = ref(false)
let lastUpdate
const monitors = shallowRef([])
const monitorsStale = ref(false)
const expandedId = ref(null)
// 视图模式：card（卡片）/ list（长条列表），记忆到 localStorage。
const savedView = readPreference('probe_view_mode', 'card')
const viewMode = ref(['card', 'list', 'ancient'].includes(savedView) ? savedView : 'card')

// 站点外观。
const siteName = ref('探针监控')
const background = ref('')
const theme = ref(getTheme())

function switchTheme() {
  theme.value = toggleTheme()
}

// 状态页密码锁。
const locked = ref(false)
const lockPassword = ref('')
const unlocking = ref(false)
const lockError = ref('')

const onlineCount = computed(() => servers.value.filter((s) => s.online).length)

// 顶部汇总卡片：台数、在线率、实时总网速、当月总流量。
const summary = computed(() => {
  let inSpeed = 0
  let outSpeed = 0
  let trafficIn = 0
  let trafficOut = 0
  for (const s of servers.value) {
    trafficIn += s.traffic_in || 0
    trafficOut += s.traffic_out || 0
    if (s.online && s.metrics) {
      inSpeed += s.metrics.net_in_speed || 0
      outSpeed += s.metrics.net_out_speed || 0
    }
  }
  const total = servers.value.length
  const online = onlineCount.value
  return {
    total,
    online,
    offline: total - online,
    rate: total ? Math.round((online / total) * 100) : 0,
    inSpeed,
    outSpeed,
    trafficIn,
    trafficOut,
  }
})

// 分组：有分组时展示筛选 chips；「全部」视图按分组分节显示。
const byGroup = computed(() => {
  const out = new Map()
  for (const s of servers.value) {
    const g = s.group || ''
    if (!out.has(g)) out.set(g, [])
    out.get(g).push(s)
  }
  return out
})
const groups = computed(() => [...byGroup.value.keys()].filter(Boolean))
const selectedGroup = ref(null)
watch(selectedGroup, () => { expandedId.value = null })
const sections = computed(() => {
  if (!groups.value.length) return [{ name: null, list: servers.value }]
  const selected = byGroup.value.get(selectedGroup.value)
  if (selected) return [{ name: null, list: selected }]
  const secs = groups.value.map((g) => ({ name: g, list: byGroup.value.get(g) }))
  const rest = byGroup.value.get('')
  if (rest) secs.push({ name: '', list: rest })
  return secs
})

function setView(mode) {
  viewMode.value = mode
  savePreference('probe_view_mode', mode)
}

// 点击卡片/行：展开或收起详情。
async function toggle(s) {
  expandedId.value = expandedId.value === s.id ? null : s.id
  if (expandedId.value == null) return
  await nextTick()
  const panel = document.getElementById(`server-details-${s.id}`)
  if (!panel) return
  // 仅在详情起点靠近或超出视口底部时补滚动，保留点击的服务器在屏幕内。
  const visible = window.innerHeight - panel.getBoundingClientRect().top
  if (visible < Math.min(180, window.innerHeight / 3)) {
    window.scrollBy(0, Math.min(320, window.innerHeight / 2) - visible)
  }
}

function hasLongCount(s) {
  return s.metrics.tcp_conn_count >= 100000000 || s.metrics.udp_conn_count >= 100000000
}
function memPct(s) {
  const t = s.host?.mem_total
  return t && s.metrics?.mem_used != null ? (s.metrics.mem_used / t) * 100 : null
}
function diskPct(s) {
  const t = s.host?.disk_total
  return t && s.metrics?.disk_used != null ? (s.metrics.disk_used / t) * 100 : null
}
function osLine(s) {
  return [s.host?.platform, s.host?.arch].filter(Boolean).join(' · ') || '—'
}
function cpuCores(s) {
  return s.host ? cpuSummary(s.host.cpu).cores : 0
}
// 列表列里空间紧凑，速度去掉数字和单位间的空格
function spd(v) {
  return fmtSpeed(v).replace(' ', '')
}

function tagStyle(t) {
  return { '--tag-color': tagColor(t) }
}

const feedActive = ref(false)
watch(locked, (isLocked, _, onCleanup) => {
  if (isLocked) return
  onCleanup(subscribeStatus({
    onServers: (rows) => {
      servers.value = rows
      stale.value = false
      lastUpdate = new Date()
      hasSnapshot.value = true
      if (selectedGroup.value != null && !byGroup.value.has(selectedGroup.value)) selectedGroup.value = null
      if (expandedId.value != null) {
        const visible = byGroup.value.get(selectedGroup.value) || rows
        if (!visible.some(s => s.id === expandedId.value)) expandedId.value = null
      }
    },
    onMonitors: (rows) => {
      monitors.value = rows
      monitorsStale.value = false
    },
    onMonitorsStale: () => { monitorsStale.value = true },
    onActive: (active) => { feedActive.value = active },
    onStale: () => { stale.value = true },
    onLocked() {
      locked.value = true
      hasSnapshot.value = false
      stale.value = false
      servers.value = []
      monitors.value = []
      monitorsStale.value = false
      expandedId.value = null
    },
  }))
}, { immediate: true })

async function doUnlock() {
  if (!lockPassword.value || unlocking.value) return
  unlocking.value = true
  lockError.value = ''
  try {
    await unlockStatus(lockPassword.value)
    lockPassword.value = ''
    locked.value = false
  } catch (e) {
    lockError.value = e.message || '解锁失败'
  } finally {
    unlocking.value = false
  }
}

async function loadSite() {
  try {
    const s = await fetchSite()
    if (s.site_name) {
      siteName.value = s.site_name
      document.title = s.site_name
    }
    background.value = s.status_background || ''
  } catch {
    // 用默认值
  }
}

onMounted(loadSite)

const typeLabel = { ping: 'Ping', tcping: 'TCP', http_get: 'HTTP' }
function monitorFailure(message) {
  if (message === 'server offline') return '探测节点离线'
  if (message === 'task timeout') return '探测超时'
  return '探测失败'
}
</script>

<template>
  <div>
    <!-- 自定义背景图 -->
    <div v-if="background" class="bg-layer" :style="{ backgroundImage: `url(${background})` }"></div>

    <header class="topbar">
      <h1><span class="brand-dot"></span><span>{{ siteName }}</span></h1>
      <div class="head-right">
        <div class="seg">
          <button :class="{ active: viewMode === 'card' }" @click="setView('card')">卡片</button>
          <button :class="{ active: viewMode === 'list' }" @click="setView('list')">列表</button>
          <button :class="{ active: viewMode === 'ancient' }" @click="setView('ancient')">远古</button>
        </div>
        <button class="ghost theme-btn" :title="theme === 'light' ? '切换暗色' : '切换亮色'" @click="switchTheme">
          {{ theme === 'light' ? '☾' : '☀' }}
        </button>
        <span class="chip">{{ onlineCount }} / {{ servers.length }} 在线</span>
        <RouterLink to="/admin" class="admin-link">管理后台</RouterLink>
      </div>
    </header>

    <!-- 状态页密码锁 -->
    <div v-if="locked" class="lock-wrap">
      <div class="card lock-card">
        <h3>此状态页需要密码访问</h3>
        <p class="muted">请输入访问密码继续。</p>
        <input v-model="lockPassword" type="password" placeholder="访问密码" @keyup.enter="doUnlock" />
        <div v-if="lockError" class="lock-error">{{ lockError }}</div>
        <button :disabled="unlocking" @click="doUnlock">{{ unlocking ? '验证中...' : '进入' }}</button>
      </div>
    </div>

    <div v-else class="container">
      <div v-if="stale && hasSnapshot" class="stale-banner" role="status">数据更新中断，正在重连。当前显示 {{ lastUpdate.toLocaleString() }} 的数据。</div>
      <div v-if="!hasSnapshot" class="empty muted" role="status">{{ stale ? '暂时无法获取数据，正在重试…' : '正在获取服务器状态…' }}</div>
      <div v-else-if="servers.length === 0" class="empty muted">
        暂无服务器。请到管理后台添加。
      </div>

      <template v-else>
        <!-- 顶部汇总 -->
        <div class="stat-grid">
          <div class="card stat-card">
            <div class="stat-label muted">服务器</div>
            <div class="stat-value">{{ summary.total }}<span class="stat-unit">台</span></div>
            <div class="stat-sub muted">
              <span class="state-count"><span class="stat-dot" style="background: var(--green)"></span>在线 {{ summary.online }}</span>
              <span class="state-count"><span class="stat-dot" style="background: var(--red)"></span>离线 {{ summary.offline }}</span>
            </div>
          </div>
          <div class="card stat-card">
            <div class="stat-label muted">在线率</div>
            <div class="stat-value">{{ summary.rate }}<span class="stat-unit">%</span></div>
            <div class="stat-bar">
              <i :style="{ width: summary.rate + '%' }"></i>
            </div>
          </div>
          <div class="card stat-card">
            <div class="stat-label muted">实时网速</div>
            <div class="stat-value">↓ {{ fmtSpeed(summary.inSpeed) }}</div>
            <div class="stat-sub muted">↑ {{ fmtSpeed(summary.outSpeed) }}</div>
          </div>
          <div class="card stat-card">
            <div class="stat-label muted">当月流量</div>
            <div class="stat-value">↓ {{ fmtBytes(summary.trafficIn) }}</div>
            <div class="stat-sub muted">↑ {{ fmtBytes(summary.trafficOut) }}</div>
          </div>
        </div>

        <!-- 分组筛选 -->
        <div v-if="groups.length" class="group-chips">
          <button class="group-chip" :class="{ active: !byGroup.has(selectedGroup) }" @click="selectedGroup = null">全部</button>
          <button v-for="g in groups" :key="g" class="group-chip" :class="{ active: selectedGroup === g }" @click="selectedGroup = g">{{ g }}</button>
          <button v-if="byGroup.has('')" class="group-chip" :class="{ active: selectedGroup === '' }" @click="selectedGroup = ''">未分组</button>
        </div>

        <section v-for="sec in sections" :key="sec.name" class="group-section">
          <h2 v-if="sec.name !== null" class="group-title"><span>{{ sec.name || '未分组' }}</span> <span class="muted group-count">{{ sec.list.length }}</span></h2>

          <!-- 卡片视图：点击卡片在下方整行展开详情 -->
          <div v-if="viewMode === 'card'" class="grid">
            <template v-for="s in sec.list" :key="s.id">
              <ServerCard :server="s" :aria-expanded="expandedId === s.id" :class="{ expanded: expandedId === s.id }" @open="toggle" />
              <ServerDetail v-if="expandedId === s.id" :id="`server-details-${s.id}`" :server="s"
                            :active="feedActive" class="detail-span" @collapse="expandedId = null" />
            </template>
          </div>

          <!-- 列表视图：横条卡片，指标分列展示，点击展开详情 -->
          <div v-else-if="viewMode === 'list'" class="strip-list">
            <template v-for="s in sec.list" :key="s.id">
              <div class="card srv-strip" :class="{ expanded: expandedId === s.id }"
                   role="button" tabindex="0" :aria-expanded="expandedId === s.id"
                   @click="toggle(s)" @keydown.enter.prevent="toggle(s)" @keydown.space.prevent="toggle(s)">
                <div class="strip-head">
                  <span class="srv-name-text"><span class="brand-dot" :class="{ down: !s.online }"></span>{{ s.name }}</span>
                  <span v-for="(t, i) in s.tags" :key="i" class="tag" :style="tagStyle(t)">{{ t }}</span>
                  <span v-if="s.online && s.metrics" class="strip-right muted">{{ osLine(s) }} · 负载 {{ s.metrics.load1?.toFixed(2) ?? '—' }} · 运行 {{ fmtUptime(s.metrics.uptime) }}</span>
                  <span v-else class="strip-right muted">{{ s.online ? '等待采样' : '离线' }}</span>
                </div>
                <div v-if="s.online && s.metrics" class="strip-cols" :class="{ 'long-count': hasLongCount(s) }">
                  <div class="scol" :title="cpuCores(s) ? cpuCores(s) + ' 核' : ''">
                    <span class="lbl muted">CPU</span>
                    <span class="val">{{ fmtPercent(s.metrics.cpu) }}</span>
                    <div v-if="s.metrics.cpu != null" class="bar mini" :class="barLevel(s.metrics.cpu)"><span :style="{ width: Math.min(s.metrics.cpu, 100) + '%' }"></span></div>
                  </div>
                  <div class="scol" :title="fmtBytes(s.metrics.mem_used) + ' / ' + fmtBytes(s.host && s.host.mem_total)">
                    <span class="lbl muted">内存</span>
                    <span class="val">{{ fmtPercent(memPct(s)) }}</span>
                    <div v-if="memPct(s) != null" class="bar mini" :class="barLevel(memPct(s))"><span :style="{ width: Math.min(memPct(s), 100) + '%' }"></span></div>
                  </div>
                  <div class="scol" :title="fmtBytes(s.metrics.disk_used) + ' / ' + fmtBytes(s.host && s.host.disk_total)">
                    <span class="lbl muted">存储</span>
                    <span class="val">{{ fmtPercent(diskPct(s)) }}</span>
                    <div v-if="diskPct(s) != null" class="bar mini" :class="barLevel(diskPct(s))"><span :style="{ width: Math.min(diskPct(s), 100) + '%' }"></span></div>
                  </div>
                  <div class="scol">
                    <span class="lbl muted">上传</span>
                    <span class="val">{{ spd(s.metrics.net_out_speed) }}</span>
                  </div>
                  <div class="scol">
                    <span class="lbl muted">下载</span>
                    <span class="val">{{ spd(s.metrics.net_in_speed) }}</span>
                  </div>
                  <div class="scol" :title="'↓' + fmtBytes(s.traffic_in) + ' ↑' + fmtBytes(s.traffic_out)">
                    <span class="lbl muted">月流量</span>
                    <span class="val">{{ fmtBytes((s.traffic_in || 0) + (s.traffic_out || 0)) }}</span>
                  </div>
                  <div class="scol">
                    <span class="lbl muted">TCP</span>
                    <span class="val">{{ s.metrics.tcp_conn_count ?? '—' }}</span>
                  </div>
                  <div class="scol">
                    <span class="lbl muted">UDP</span>
                    <span class="val">{{ s.metrics.udp_conn_count ?? '—' }}</span>
                  </div>
                </div>
              </div>
              <ServerDetail v-if="expandedId === s.id" :id="`server-details-${s.id}`" :server="s"
                            :active="feedActive" class="row-detail" @collapse="expandedId = null" />
            </template>
          </div>

          <!-- 远古视图：最初的表格行列表，悬浮显示补充信息 -->
          <div v-else class="card list-wrap">
            <div class="srv-row srv-head muted">
              <div>名称</div>
              <div>系统</div>
              <div>CPU</div>
              <div>内存</div>
              <div>磁盘</div>
              <div>网络</div>
              <div>TCP</div>
              <div>UDP</div>
              <div>运行</div>
            </div>
            <template v-for="s in sec.list" :key="s.id">
              <div class="srv-row" :class="{ expanded: expandedId === s.id }"
                   role="button" tabindex="0" :aria-expanded="expandedId === s.id"
                   @click="toggle(s)" @keydown.enter.prevent="toggle(s)" @keydown.space.prevent="toggle(s)">
                <div class="srv-name">
                  <span class="row-name-text"><span class="brand-dot" :class="{ down: !s.online }"></span>{{ s.name }}</span>
                  <span v-for="(t, i) in s.tags" :key="i" class="tag" :style="tagStyle(t)">{{ t }}</span>
                </div>
                <div class="muted srv-os">
                  {{ osLine(s) }}
                  <div v-if="cpuCores(s)">{{ cpuCores(s) }} 核</div>
                </div>
                <template v-if="s.online && s.metrics">
                  <div class="cell-bar">
                    <span class="compact-label muted">CPU</span>
                    <span class="pct">{{ fmtPercent(s.metrics.cpu) }}</span>
                    <div v-if="s.metrics.cpu != null" class="bar" :class="barLevel(s.metrics.cpu)"><span :style="{ width: Math.min(s.metrics.cpu, 100) + '%' }"></span></div>
                  </div>
                  <div class="cell-bar">
                    <span class="compact-label muted">内存</span>
                    <span class="pct">{{ fmtPercent(memPct(s)) }}</span>
                    <div v-if="memPct(s) != null" class="bar" :class="barLevel(memPct(s))"><span :style="{ width: Math.min(memPct(s), 100) + '%' }"></span></div>
                  </div>
                  <div class="cell-bar">
                    <span class="compact-label muted">磁盘</span>
                    <span class="pct">{{ fmtPercent(diskPct(s)) }}</span>
                    <div v-if="diskPct(s) != null" class="bar" :class="barLevel(diskPct(s))"><span :style="{ width: Math.min(diskPct(s), 100) + '%' }"></span></div>
                  </div>
                  <div class="srv-net">
                    <span>↓ {{ spd(s.metrics.net_in_speed) }}</span>
                    <span>↑ {{ spd(s.metrics.net_out_speed) }}</span>
                  </div>
                  <div class="conn-count" :class="{ 'long-count': hasLongCount(s) }"><span class="compact-label muted">TCP</span>{{ s.metrics.tcp_conn_count ?? '—' }}</div>
                  <div class="conn-count" :class="{ 'long-count': hasLongCount(s) }"><span class="compact-label muted">UDP</span>{{ s.metrics.udp_conn_count ?? '—' }}</div>
                  <div class="srv-uptime"><span class="compact-label muted">运行</span>{{ fmtUptime(s.metrics.uptime) }}</div>
                </template>
                <div v-else class="muted offline-cell">{{ s.online ? '等待采样' : '离线' }}</div>

                <!-- 悬浮详情：展示列表里放不下的卡片信息 -->
                <div v-if="s.online && s.metrics && expandedId !== s.id" class="row-tip">
                  <div class="tip-line"><span class="muted">内存</span><span>{{ fmtBytes(s.metrics.mem_used) }} / {{ fmtBytes(s.host && s.host.mem_total) }}</span></div>
                  <div class="tip-line"><span class="muted">磁盘</span><span>{{ fmtBytes(s.metrics.disk_used) }} / {{ fmtBytes(s.host && s.host.disk_total) }}</span></div>
                  <div class="tip-line"><span class="muted">负载</span><span>{{ s.metrics.load1?.toFixed(2) ?? '—' }}</span></div>
                  <div class="tip-line" v-if="s.traffic_in || s.traffic_out"><span class="muted">月流量</span><span>↓{{ fmtBytes(s.traffic_in) }} ↑{{ fmtBytes(s.traffic_out) }}</span></div>
                  <div class="tip-line muted tip-hint">点击行展开完整详情</div>
                </div>
              </div>
              <ServerDetail v-if="expandedId === s.id" :id="`server-details-${s.id}`" :server="s"
                            :active="feedActive" class="row-detail ancient-detail" @collapse="expandedId = null" />
            </template>
          </div>
        </section>
      </template>

      <template v-if="monitors.length > 0">
        <h2 class="section-title">服务可用性</h2>
        <div class="monitor-grid">
          <div v-for="mo in monitors" :key="mo.id" class="card monitor-item">
            <div class="mo-head">
              <span class="brand-dot" :class="monitorsStale || mo.stale || !mo.has_result ? 'pending' : { down: !mo.last_success }"></span>
              <b>{{ mo.name }}</b>
              <span class="chip">{{ typeLabel[mo.type] || mo.type }}</span>
            </div>
            <div class="mo-time muted">上次探测 {{ fmtTime(mo.last_ts) }}</div>
            <div class="mo-status">
              <span v-if="monitorsStale || mo.stale" class="muted">状态未知 · {{ monitorsStale ? '等待更新' : '结果已过期' }}</span>
              <span v-else-if="!mo.has_result" class="muted">等待首次探测</span>
              <span v-else-if="mo.last_success" class="ok">正常 · {{ mo.last_delay.toFixed(0) }}ms</span>
              <span v-else class="fail">异常 · {{ monitorFailure(mo.last_message) }}</span>
            </div>
          </div>
        </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.topbar { gap: 16px; }
.topbar h1 {
  min-width: 0;
  overflow-wrap: anywhere;
}
.head-right {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: 14px;
}

/* 状态点与长标签在卡片和两类列表中保持一致。 */
:deep(.brand-dot) { flex-shrink: 0; }
:deep(.brand-dot.down) {
  background: var(--red);
  box-shadow: 0 0 10px var(--red);
}
.brand-dot.pending {
  background: var(--text-dim);
  box-shadow: none;
}
:deep(.tag) {
  min-width: 0;
  max-width: 100%;
  white-space: normal;
  overflow-wrap: anywhere;
}
.container {
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}

/* 自定义背景图（原样显示，不加遮罩） */
.bg-layer {
  position: fixed;
  inset: 0;
  z-index: -1;
  background-size: cover;
  background-position: center;
}

.theme-btn {
  padding: 4px 10px;
  font-size: 14px;
  line-height: 1.2;
}

/* 顶部汇总卡片 */
.stat-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 14px;
  margin-bottom: 18px;
}
@media (max-width: 900px) {
  .stat-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
.stat-card {
  padding: 14px 18px;
}
.stat-label {
  font-size: 12.5px;
  margin-bottom: 6px;
}
.stat-value {
  font-size: 19px;
  font-weight: 700;
  letter-spacing: -0.02em;
}
.stat-unit {
  font-size: 12.5px;
  font-weight: 400;
  color: var(--text-dim);
  margin-left: 4px;
}
.stat-sub {
  font-size: 12.5px;
  margin-top: 5px;
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 2px 10px;
}
.state-count {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}
.stat-dot {
  display: inline-block;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  flex-shrink: 0;
}
.stat-bar {
  height: 6px;
  border-radius: 999px;
  background: var(--muted);
  margin-top: 10px;
  overflow: hidden;
}
.stat-bar i {
  display: block;
  height: 100%;
  border-radius: 999px;
  background: var(--green);
  transition: width 0.4s;
}

/* 分组筛选与分节 */
.group-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 18px;
}
.group-chip {
  max-width: 100%;
  white-space: normal;
  background: var(--muted);
  border: 1px solid var(--border);
  color: var(--text-dim);
  padding: 3px 14px;
  font-size: 12.5px;
  border-radius: 999px;
}
.group-chip:hover {
  color: var(--text);
  opacity: 1;
}
.group-chip.active {
  background: var(--primary);
  border-color: var(--primary);
  color: var(--primary-fg);
}
.group-section + .group-section {
  margin-top: 26px;
}
.group-title {
  max-width: 100%;
  font-size: 13.5px;
  font-weight: 600;
  margin: 0 0 12px;
  /* 做成不透明胶囊：自定义背景图（尤其浅色图配深色主题）下文字不会隐形 */
  display: inline-flex;
  align-items: center;
  gap: 8px;
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: 999px;
  padding: 4px 14px;
}
.group-count {
  flex-shrink: 0;
  font-size: 12px;
  font-weight: 400;
}
.admin-link {
  color: var(--text-dim);
}
.empty {
  text-align: center;
  padding: 80px 0;
}
.stale-banner {
  color: var(--yellow);
  background: var(--card);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  padding: 10px 14px;
  margin-bottom: 12px;
}
.section-title {
  margin: 32px 0 16px;
  font-size: 18px;
}
.monitor-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(260px, 100%), 1fr));
  gap: 12px;
}
.mo-head {
  display: flex;
  align-items: center;
  gap: 8px;
}
.mo-head .chip { flex-shrink: 0; }
.mo-time {
  font-size: 12px;
  margin: 6px 0 8px;
  word-break: break-all;
}
.mo-status .ok {
  color: var(--green);
}
.mo-status .fail {
  color: var(--red);
}

/* 卡片视图：展开详情占满整行 */
.grid {
  grid-template-columns: repeat(auto-fill, minmax(min(300px, 100%), 1fr));
  /* 详情跨行时，同一行剩余卡片仍留在原位。 */
  grid-auto-flow: dense;
}
.detail-span {
  grid-column: 1 / -1;
  min-width: 0;
}
[role="button"]:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}
.grid :deep(.server-card.expanded),
.srv-strip.expanded {
  border-color: var(--accent);
}

/* 列表视图：横条卡片 */
.strip-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.srv-strip {
  padding: 12px 16px;
  cursor: pointer;
  transition: border-color 0.15s;
}
.srv-strip:not(.expanded):hover {
  border-color: var(--card-border-hover);
}
.strip-head,
.srv-name {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.srv-name-text {
  font-weight: 600;
  font-size: 14px;
}
.srv-name-text .brand-dot,
.row-name-text .brand-dot {
  display: inline-block;
  margin-right: 8px;
  vertical-align: 1px;
}
.strip-right {
  margin-left: auto;
  font-size: 12px;
}
.strip-cols {
  display: grid;
  grid-template-columns: repeat(8, minmax(0, 1fr));
  gap: 10px;
  margin-top: 10px;
}
.scol {
  display: flex;
  flex-direction: column;
  gap: 3px;
}
.scol .lbl {
  font-size: 11.5px;
}
.scol .val {
  font-size: 12.5px;
  font-weight: 600;
}
.scol .bar.mini {
  height: 4px;
  margin-top: 2px;
}

/* 远古视图：最初的表格行列表 */
.list-wrap {
  padding: 4px 8px;
}
.srv-row {
  display: grid;
  grid-template-columns: minmax(0, 1.65fr) repeat(4, minmax(0, 1fr)) minmax(0, 1.1fr)
                         repeat(2, minmax(10ch, 0.7fr)) minmax(0, 1fr);
  gap: 12px;
  align-items: center;
  padding: 10px 12px;
  border-bottom: 1px solid var(--border);
  cursor: pointer;
  border-radius: 6px;
  font-size: 13.5px;
  transition: background 0.1s;
  position: relative;
}
.srv-row:hover {
  background: var(--hover);
}
.srv-row.srv-head {
  cursor: default;
  font-size: 12.5px;
  border-bottom: 1px solid var(--border);
}
.srv-row.srv-head:hover {
  background: transparent;
}
.srv-row.expanded {
  background: var(--hover);
  box-shadow: inset 3px 0 var(--accent);
}
.srv-name { font-weight: 500; }
.srv-os,
.srv-net,
.srv-uptime { font-size: 12.5px; }
.srv-net span { display: block; }
.cell-bar .pct {
  font-size: 12px;
}
.cell-bar .bar {
  margin-top: 4px;
  height: 4px;
}
.compact-label { display: none; }
.offline-cell {
  grid-column: 3 / -1;
  font-size: 12.5px;
}

/* 远古视图行悬浮详情 */
.row-tip {
  display: none;
  position: absolute;
  top: calc(100% - 2px);
  left: 32px;
  z-index: 60;
  width: min(270px, 85%);
  padding: 12px 14px;
  background: var(--bg-soft);
  border: 1px solid var(--border);
  border-radius: 10px;
  box-shadow: var(--shadow);
  pointer-events: none;
}
.srv-row:hover .row-tip {
  display: block;
}
.tip-line {
  display: flex;
  gap: 8px;
  justify-content: space-between;
  font-size: 12.5px;
  margin: 3px 0;
}
.tip-line span:first-child { flex-shrink: 0; }
.tip-line span:last-child { text-align: right; }
.tip-hint {
  justify-content: center;
  margin-top: 8px;
  font-size: 11.5px;
}
@media (hover: none) {
  .srv-row:hover .row-tip {
    display: none; /* 触屏设备没有悬浮，避免点击时闪现 */
  }
}

/* 密码锁 */
.lock-wrap {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: calc(100vh - 120px);
}
.lock-card {
  width: 360px;
  max-width: 90vw;
  text-align: center;
  padding: 32px 28px;
}
.lock-card h3 {
  margin: 0 0 6px;
}
.lock-card .muted {
  font-size: 13px;
  margin: 0 0 18px;
}
.lock-card input {
  margin-bottom: 12px;
  text-align: center;
}
.lock-card button {
  width: 100%;
}
.lock-error {
  color: var(--red);
  font-size: 13px;
  margin-bottom: 10px;
}
.row-detail {
  margin: -2px 0 4px;
  border-radius: var(--radius);
}

.ancient-detail {
  margin: 8px 4px 12px;
}
@media (max-width: 980px) {
  /* 表格列放不下时，标题随各自的值换行，避免丢失指标。 */
  .srv-row.srv-head, .srv-row:hover .row-tip { display: none; }
  .srv-row {
    grid-template-columns: repeat(4, minmax(0, 1fr));
    align-items: start;
    padding: 12px 8px;
    gap: 10px;
    font-size: 13px;
  }
  .srv-name { grid-column: 1 / 4; }
  .srv-os { text-align: right; }
  .srv-uptime { grid-area: 2 / 4; }
  .srv-net {
    grid-column: span 2;
    display: flex;
    flex-wrap: wrap;
    gap: 0 12px;
  }
  .compact-label {
    display: block;
    font-size: 11.5px;
  }
  .offline-cell { grid-column: 1 / -1; }
}
@media (max-width: 850px) {
  .strip-cols {
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 10px 8px;
  }
}
@media (max-width: 680px) {
  .topbar {
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto auto;
    padding: 12px 14px;
    gap: 10px;
  }
  .head-right { display: contents; }
  .head-right .seg { grid-area: 2 / 1; justify-self: start; }
  .head-right .chip { grid-area: 2 / 2 / 3 / 4; justify-self: end; }
  .theme-btn { grid-area: 1 / 2; }
  .admin-link { grid-area: 1 / 3; }
  .container { padding: 14px 12px; }
  .stat-grid, .grid { gap: 10px; }
  .stat-card { padding: 12px; }
  .stat-value { font-size: clamp(14px, 4vw, 18px); }
  .stat-sub { font-size: 12px; }
  .srv-strip { padding: 11px 12px; }
  .strip-right { flex-basis: 100%; }
  .scol .val { font-size: 12px; }
  .srv-row { gap: 8px; padding: 10px 4px; }
  .ancient-detail { margin-inline: 0; }
}
@media (max-width: 360px) {
  .head-right .seg button { padding-inline: 8px; }
  .stat-card { padding: 10px; }
  .stat-sub { gap: 2px 6px; }
  .state-count { gap: 3px; }
}
@media (max-width: 400px) {
  .strip-cols.long-count .scol:nth-child(n+5), .conn-count.long-count { grid-column: span 2; }
}
</style>
