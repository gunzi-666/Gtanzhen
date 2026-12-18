<script setup>
import { computed } from 'vue'
import { fmtBytes, fmtSpeed, fmtUptime, fmtPercent, barLevel, tagColor, cpuSummary } from '../format'

// 标签配色：文字用主色，底/框用半透明。
function tagStyle(t) {
  return { '--tag-color': tagColor(t) }
}

const props = defineProps({
  server: { type: Object, required: true },
})
defineEmits(['open'])

const m = computed(() => props.server.metrics || {})
const host = computed(() => props.server.host || {})

const cores = computed(() => cpuSummary(host.value.cpu).cores)

const memPct = computed(() => host.value.mem_total && m.value.mem_used != null
  ? m.value.mem_used / host.value.mem_total * 100 : null)
const diskPct = computed(() => host.value.disk_total && m.value.disk_used != null
  ? m.value.disk_used / host.value.disk_total * 100 : null)
</script>

<template>
  <div class="card server-card" role="button" tabindex="0" @click="$emit('open', server)"
       @keydown.enter.prevent="$emit('open', server)" @keydown.space.prevent="$emit('open', server)">
    <div class="card-head">
      <div class="name">
        <span class="brand-dot" :class="{ down: !server.online }"></span>
        <span>{{ server.name }}</span>
      </div>
      <span class="badge" :class="server.online ? 'online' : 'offline'">
        {{ server.online ? '在线' : '离线' }}
      </span>
    </div>

    <div class="tag-row" v-if="server.tags && server.tags.length">
      <span v-for="(t, i) in server.tags" :key="i" class="tag" :style="tagStyle(t)">{{ t }}</span>
    </div>

    <div class="os-line muted" v-if="host.platform || host.arch">
      {{ [host.platform, host.arch].filter(Boolean).join(' · ') }}
    </div>

    <template v-if="server.online && server.metrics">
      <div class="stat-row"><span>CPU</span><span>{{ fmtPercent(m.cpu) }}<template v-if="cores"> · {{ cores }} 核</template></span></div>
      <div v-if="m.cpu != null" class="bar" :class="barLevel(m.cpu)"><span :style="{ width: Math.min(m.cpu, 100) + '%' }"></span></div>

      <div class="stat-row"><span>内存</span><span>{{ fmtBytes(m.mem_used) }} / {{ fmtBytes(host.mem_total) }}</span></div>
      <div v-if="memPct != null" class="bar" :class="barLevel(memPct)"><span :style="{ width: Math.min(memPct, 100) + '%' }"></span></div>

      <div class="stat-row"><span>磁盘</span><span>{{ fmtBytes(m.disk_used) }} / {{ fmtBytes(host.disk_total) }}</span></div>
      <div v-if="diskPct != null" class="bar" :class="barLevel(diskPct)"><span :style="{ width: Math.min(diskPct, 100) + '%' }"></span></div>

      <div class="net-row">
        <div><span class="muted">↓</span> {{ fmtSpeed(m.net_in_speed) }}</div>
        <div><span class="muted">↑</span> {{ fmtSpeed(m.net_out_speed) }}</div>
      </div>
      <div class="net-row small">
        <div><span class="muted">TCP</span> {{ m.tcp_conn_count ?? '—' }}</div>
        <div><span class="muted">UDP</span> {{ m.udp_conn_count ?? '—' }}</div>
      </div>
      <div class="net-row muted small">
        <div>负载 {{ m.load1?.toFixed(2) ?? '—' }}</div>
        <div>运行 {{ fmtUptime(m.uptime) }}</div>
      </div>
    </template>
    <div v-else class="offline-hint muted">{{ server.online ? '等待采样' : '暂无实时数据' }}</div>
    <div class="net-row muted small" v-if="server.traffic_in != null || server.traffic_out != null">
      <div>月流量 ↓{{ fmtBytes(server.traffic_in) }}</div>
      <div>↑{{ fmtBytes(server.traffic_out) }}</div>
    </div>
  </div>
</template>

<style scoped>
.server-card {
  cursor: pointer;
  min-width: 0;
  overflow-wrap: anywhere;
  font-variant-numeric: tabular-nums;
}
.card-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
}
.badge {
  flex-shrink: 0;
}
.name {
  font-weight: 600;
  font-size: 15px;
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.tag-row {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
  margin-top: 8px;
}
.os-line {
  font-size: 12px;
  margin: 4px 0 12px;
}
.net-row {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 8px;
  justify-content: space-between;
  margin-top: 12px;
}
.stat-row {
  gap: 8px;
}
.stat-row > :first-child { flex-shrink: 0; }
.stat-row > :last-child { text-align: right; }
.net-row.small {
  font-size: 12px;
  margin-top: 6px;
}
.offline-hint {
  padding: 24px 0;
  text-align: center;
}
</style>
