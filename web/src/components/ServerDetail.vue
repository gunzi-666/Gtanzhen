<script setup>
import { computed, ref, shallowRef, watch } from 'vue'
import { fetchHistory } from '../api'
import { fmtBytes, fmtSpeed, fmtUptime, fmtPercent, fmtTime, cpuSummary } from '../format'
import { historyMetrics, makeSeries } from '../history'
import HistoryChart from './HistoryChart.vue'

defineEmits(['collapse'])
const props = defineProps({
  server: { type: Object, required: true },
  active: { type: Boolean, default: true },
})

const m = computed(() => props.server.metrics || {})
const hostInfo = computed(() => {
  const host = props.server.host
  return host ? [host.platform, host.arch, cpuSummary(host.cpu).text].filter(Boolean).join(' · ') : ''
})
const points = shallowRef([])
const metric = ref('cpu')
const hours = ref(1)
const loading = ref(true)
const failed = ref(false)
const retry = ref(0)
const series = computed(() => makeSeries(points.value, metric.value, hours.value))

watch(() => props.server.id, () => {
  metric.value = 'cpu'
  hours.value = 1
})

// 仅为可见、展开的图表刷新。恢复时立即补拉，切换范围时忽略上一次的响应。
watch([() => props.server.id, hours, () => props.active, retry], ([id, range, active], prev, onCleanup) => {
  if (id !== prev[0] || range !== prev[1]) {
    points.value = []
    failed.value = false
  }
  if (!active) return
  const controller = new AbortController()
  const { signal } = controller
  let timer
  onCleanup(() => {
    controller.abort()
    clearTimeout(timer)
  })
  async function refresh() {
    loading.value = true
    try {
      const data = await fetchHistory(id, range, signal)
      if (!Array.isArray(data)) throw new Error('invalid history')
      if (!signal.aborted) {
        points.value = data
        failed.value = false
      }
    } catch {
      // 临时断网时保留已有图表，并提示上次刷新失败。
      if (!signal.aborted) failed.value = true
    } finally {
      if (!signal.aborted) {
        loading.value = false
        timer = setTimeout(refresh, 60000)
      }
    }
  }
  refresh()
}, { immediate: true })
</script>

<template>
  <section class="card detail-panel" :aria-label="server.name + ' 服务器详情'">
    <header class="detail-header">
      <strong>{{ server.name }}</strong>
      <span v-if="hostInfo" class="muted">{{ hostInfo }}</span>
      <span v-if="!server.online" class="badge offline">{{ server.metrics ? '离线 · 上次采样' : '离线' }}</span>
      <span v-else-if="!server.metrics" class="badge">等待采样</span>
      <button class="collapse" aria-label="收起详情" title="收起详情" @click.stop="$emit('collapse')">
        <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true"><path d="m3 10 5-5 5 5" /></svg>
      </button>
    </header>

    <dl class="detail-grid">
      <div><dt>CPU</dt><dd>{{ fmtPercent(m.cpu) }}</dd></div>
      <div><dt>内存</dt><dd>{{ fmtBytes(m.mem_used) }}</dd></div>
      <div><dt>磁盘</dt><dd>{{ fmtBytes(m.disk_used) }}</dd></div>
      <div><dt>负载（1 分钟）</dt><dd>{{ Number.isFinite(m.load1) ? m.load1.toFixed(2) : '—' }}</dd></div>
      <div><dt>TCP</dt><dd>{{ m.tcp_conn_count ?? '—' }}</dd></div>
      <div><dt>UDP</dt><dd>{{ m.udp_conn_count ?? '—' }}</dd></div>
      <div><dt>进程</dt><dd>{{ m.process_count ?? '—' }}</dd></div>
      <div><dt>运行时间</dt><dd>{{ fmtUptime(m.uptime) }}</dd></div>
      <div><dt>下行速率</dt><dd>{{ fmtSpeed(m.net_in_speed) }}</dd></div>
      <div><dt>上行速率</dt><dd>{{ fmtSpeed(m.net_out_speed) }}</dd></div>
      <div><dt>月入站流量</dt><dd>{{ fmtBytes(server.traffic_in) }}</dd></div>
      <div><dt>月出站流量</dt><dd>{{ fmtBytes(server.traffic_out) }}</dd></div>
    </dl>

    <div class="chart-controls">
      <div class="seg tabs" role="group" aria-label="历史指标">
        <button v-for="(item, key) in historyMetrics" :key="key" :class="{ active: metric === key }"
                :aria-pressed="metric === key" @click="metric = key">{{ item.label }}</button>
      </div>
      <select v-model.number="hours" class="hours-select" aria-label="历史时间范围">
        <option :value="1">近 1 小时</option>
        <option :value="6">近 6 小时</option>
        <option :value="24">近 24 小时</option>
        <option :value="168">近 7 天</option>
      </select>
    </div>
    <HistoryChart v-if="series.length" :series="series" :metric="metric" :hours="hours" />
    <div v-else class="chart-empty muted" role="status">
      <span v-if="loading">正在加载历史数据…</span>
      <span v-else-if="failed">历史数据加载失败</span>
      <span v-else-if="metric === 'connections'">该时段暂无连接数记录</span>
      <span v-else>该时段暂无历史数据</span>
    </div>
    <div v-if="failed && !loading" class="retry muted">
      <span v-if="series.length">刷新失败，保留上次数据</span>
      <button class="ghost small" @click="retry++">重试</button>
    </div>
    <footer class="detail-foot muted">
      <span v-if="metric === 'connections'">连接数 · {{ hours > 24 ? '每小时' : '每分钟' }}平均值</span>
      <span v-if="series.some(s => s.markArea)" class="gap-note">阴影处缺少采样，连线仅表示趋势</span>
      <span class="last-seen">最后在线 {{ fmtTime(server.last_seen) }}</span>
    </footer>
  </section>
</template>

<style scoped>
.detail-panel {
  min-width: 0;
  cursor: default;
  container-type: inline-size;
  font-variant-numeric: tabular-nums;
}
.detail-header {
  display: flex;
  position: relative;
  padding-right: 36px;
  align-items: baseline;
  gap: 6px 14px;
  flex-wrap: wrap;
  font-size: 13px;
  overflow-wrap: anywhere;
}
.collapse {
  position: absolute;
  right: 0;
  top: 0;
  padding: 4px;
  display: grid;
  color: var(--text-dim);
  background: transparent;
}
.collapse:hover { color: var(--text); background: var(--muted); }
.detail-header strong { font-size: 15px; }
.detail-header .badge { flex-shrink: 0; }
.detail-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 10px;
  margin: 14px 0 20px;
}
.detail-grid > div {
  background: var(--muted);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  padding: 10px 12px;
  overflow-wrap: anywhere;
}
.detail-grid dt { font-size: 13px; color: var(--text-dim); }
.detail-grid dd { margin: 4px 0 0; font-size: 16px; font-weight: 600; }
.chart-controls, .detail-foot, .retry {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}
.chart-controls { justify-content: space-between; margin-bottom: 12px; }
.tabs button { min-height: 28px; }
.tabs .active { box-shadow: 0 1px 4px rgb(0 0 0 / 15%); }
.hours-select { width: auto; max-width: 100%; font-size: 13px; }
.chart-empty, .retry { text-align: center; justify-content: center; font-size: 13px; }
.chart-empty { display: grid; place-items: center; min-height: 150px; }
.detail-foot { font-size: 12px; margin-top: 10px; }
.gap-note { display: inline-flex; align-items: center; gap: 6px; }
.gap-note::before { content: ''; width: 10px; height: 10px; background: rgba(145, 150, 170, 0.25); }
.last-seen { margin-left: auto; }
@container (max-width: 640px) {
  .detail-grid { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px; margin: 12px 0 16px; }
  .detail-grid > div { padding: 8px 10px; }
  .detail-grid dt { font-size: 12px; }
  .detail-grid dd { font-size: 14px; margin-top: 2px; }
}
@container (max-width: 430px) {
  .tabs { display: grid; flex: 1; min-width: min(100%, 200px); grid-template-columns: repeat(3, 1fr) 1.8fr; }
  .tabs button { padding: 4px 2px; font-size: 12px; }
  .hours-select { margin-left: auto; font-size: 12px; padding: 7px 6px; }
}
@media (max-width: 640px) {
  .detail-panel { padding: 12px; }
}
</style>
