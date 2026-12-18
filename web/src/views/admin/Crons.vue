<script setup>
import { computed, onMounted, ref } from 'vue'
import { api } from '../../api'
import { fmtTime } from '../../format'
import { confirmDialog } from '../../dialog'
import { toast } from '../../clipboard'

const crons = ref([])
const servers = ref([])
const logs = ref([])
const showModal = ref(false)
const editing = ref(null)
const form = ref(defaultForm())
const saving = ref(false)

// 立即执行控制台。
const execServer = ref(0)
const execCmd = ref('')
const execOutput = ref('')
const execRunning = ref(false)
const targetExists = computed(() => servers.value.some(s => s.id === execServer.value))

function defaultForm() {
  return { name: '', command: '', schedule: '0 * * * *', server_ids: '', enabled: true }
}

async function load() {
  ;[crons.value, servers.value, logs.value] = await Promise.all([
    api.get('/api/admin/crons'),
    api.get('/api/admin/servers'),
    api.get('/api/admin/task-logs?limit=30'),
  ])
  if (execServer.value === 0 && servers.value.length > 0) execServer.value = servers.value[0].id
}

function openCreate() {
  editing.value = null
  form.value = defaultForm()
  showModal.value = true
}
function openEdit(c) {
  editing.value = c
  form.value = { ...c }
  showModal.value = true
}

async function save() {
  if (saving.value) return
  if (!form.value.name.trim() || !form.value.command.trim()) return toast('请填写任务名称和命令')
  saving.value = true
  try {
    if (editing.value) {
      await api.put(`/api/admin/crons/${editing.value.id}`, form.value)
    } else {
      await api.post('/api/admin/crons', form.value)
    }
    showModal.value = false
    await load().catch(() => toast('已保存，请刷新列表查看最新数据'))
  } catch (e) {
    toast(e.message || '计划任务保存失败', 3000)
  } finally {
    saving.value = false
  }
}

async function remove(c) {
  if (!(await confirmDialog(`删除计划任务「${c.name}」？`, { title: '删除计划任务', okText: '删除', danger: true }))) return
  await api.del(`/api/admin/crons/${c.id}`)
  await load()
}

async function runExec() {
  if (execRunning.value || !execCmd.value.trim() || !targetExists.value) return
  execRunning.value = true
  execOutput.value = '执行中...'
  try {
    const r = await api.post('/api/admin/exec', { server_id: execServer.value, command: execCmd.value, timeout: 60 })
    execOutput.value = (r.output || '') + (r.error ? `\n[错误] ${r.error}` : '')
  } catch (e) {
    execOutput.value = '请求失败：' + e.message
  } finally {
    execRunning.value = false
    load().catch(() => toast('执行日志刷新失败'))
  }
}

function serverName(id) {
  const s = servers.value.find((x) => x.id === id)
  return s ? s.name : `#${id}`
}
onMounted(load)
</script>

<template>
  <div>
    <div class="page-head">
      <h2>计划任务</h2>
      <button @click="openCreate">+ 添加任务</button>
    </div>

    <div class="card">
      <table>
        <thead><tr><th>名称</th><th>命令</th><th>调度(cron)</th><th>目标</th><th>状态</th><th class="row-actions">操作</th></tr></thead>
        <tbody>
          <tr v-for="c in crons" :key="c.id">
            <td>{{ c.name }}</td>
            <td class="command-cell"><code class="cmd">{{ c.command }}</code></td>
            <td class="muted">{{ c.schedule }}</td>
            <td class="muted">{{ c.server_ids || '-' }}</td>
            <td><span class="badge" :class="c.enabled ? 'online' : 'offline'">{{ c.enabled ? '启用' : '停用' }}</span></td>
            <td class="row-actions">
              <button class="ghost small" @click="openEdit(c)">编辑</button>
              <button class="danger small" @click="remove(c)">删除</button>
            </td>
          </tr>
          <tr v-if="crons.length === 0"><td colspan="6" class="muted" style="text-align:center">暂无计划任务</td></tr>
        </tbody>
      </table>
    </div>

    <h3 style="margin-top:28px">立即执行</h3>
    <div class="card exec-console">
      <div class="exec-controls">
        <select v-model.number="execServer" class="exec-server" aria-label="执行服务器" :disabled="execRunning">
          <option v-if="!targetExists" :value="execServer" disabled>{{ servers.length ? '请重新选择服务器' : '暂无服务器' }}</option>
          <option v-for="s in servers" :key="s.id" :value="s.id">{{ s.name }}</option>
        </select>
        <input v-model="execCmd" :disabled="execRunning" placeholder="输入要在目标服务器执行的命令" @keyup.enter="runExec" />
        <button :disabled="execRunning || !targetExists || !execCmd.trim()" @click="runExec">执行</button>
      </div>
      <pre v-if="execOutput" class="exec-output">{{ execOutput }}</pre>
      <div class="muted warn-note">注意：远程执行为高危操作，命令经面板签名后下发；Agent 可用 -disable-command 单方面禁用。</div>
    </div>

    <h3 style="margin-top:28px">执行日志</h3>
    <div class="card">
      <table>
        <thead><tr><th>时间</th><th>服务器</th><th>类型</th><th>结果</th><th>输出</th></tr></thead>
        <tbody>
          <tr v-for="l in logs" :key="l.id">
            <td class="muted">{{ fmtTime(l.created_at) }}</td>
            <td>{{ serverName(l.server_id) }}</td>
            <td>{{ l.cron_id ? '计划' : '手动' }}</td>
            <td><span class="badge" :class="l.success ? 'online' : 'offline'">{{ l.success ? '成功' : '失败' }}</span></td>
            <td class="command-cell">
              <details v-if="l.output && l.output.length > 200">
                <summary>查看日志（{{ l.output.length }} 字符）</summary>
                <code class="log-out">{{ l.output }}</code>
              </details>
              <code v-else class="log-out">{{ l.output || '—' }}</code>
            </td>
          </tr>
          <tr v-if="logs.length === 0"><td colspan="5" class="muted" style="text-align:center">暂无日志</td></tr>
        </tbody>
      </table>
    </div>

    <div v-if="showModal" class="modal-mask" @click.self="!saving && (showModal = false)">
      <div class="modal">
        <h3>{{ editing ? '编辑' : '添加' }}计划任务</h3>
        <div class="form-row"><label>名称</label><input v-model="form.name" /></div>
        <div class="form-row"><label>命令</label><textarea v-model="form.command" rows="2"></textarea></div>
        <div class="form-row">
          <label>cron 表达式（分 时 日 月 周）</label>
          <input v-model="form.schedule" placeholder="0 * * * * 表示每小时" />
        </div>
        <div class="form-row"><label>目标服务器 ID（逗号分隔）</label><input v-model="form.server_ids" placeholder="例如 1,2" /></div>
        <div class="form-row checkbox-row"><label><input type="checkbox" v-model="form.enabled" class="cb" /> 启用</label></div>
        <div class="actions">
          <button class="ghost" :disabled="saving" @click="showModal = false">取消</button>
          <button :disabled="saving" @click="save">保存</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.checkbox-row .cb { width: auto; margin-right: 6px; }
.command-cell { min-width: 12em; }
.cmd, .log-out { font-family: monospace; font-size: 12px; white-space: pre-wrap; }
summary { cursor: pointer; color: var(--text-dim); }
details .log-out { display: block; max-height: 16em; overflow: auto; margin-top: 6px; }
.exec-controls { display: grid; grid-template-columns: 180px minmax(0, 1fr) auto; gap: 10px; }
.exec-controls > * { min-width: 0; }
@media (max-width: 540px) {
  .exec-controls { grid-template-columns: minmax(0, 1fr) auto; }
  .exec-server { grid-column: 1 / -1; }
}
.exec-output {
  background: var(--bg-soft);
  padding: 12px;
  border-radius: 8px;
  margin-top: 12px;
  max-height: 300px;
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-all;
  font-size: 12px;
}
.warn-note { margin-top: 10px; font-size: 12px; }
</style>
