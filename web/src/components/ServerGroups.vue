<script setup>
import { computed, nextTick, onMounted, ref } from 'vue'
import { api } from '../api'
import { toast } from '../clipboard'
import ServerGroupField from './ServerGroupField.vue'

const props = defineProps({
  servers: { type: Array, required: true },
  groups: { type: Array, required: true },
  targets: { type: Array, required: true },
})
const emit = defineEmits(['close', 'filter', 'changed'])
const dialog = ref(null)
const mode = ref(props.targets.length ? 'move' : 'list')
const source = ref(null)
const destination = ref(null)
const search = ref('')
const members = ref(new Set())
const busy = ref(false)
const error = ref('')
const title = computed(() => ({
  list: '分组管理', create: '新建分组', move: '移动到分组',
  rename: '重命名分组', merge: '合并分组', dissolve: '解散分组',
})[mode.value])
const submitText = computed(() => ({
  create: '创建并移入', move: '确认移动', rename: '保存名称', merge: '确认合并', dissolve: '确认解散',
})[mode.value])
const groupQuery = ref('')
const visibleGroups = computed(() => props.groups.filter(g => g.name.toLowerCase().includes(groupQuery.value.trim().toLowerCase())))
const matches = computed(() => {
  const q = search.value.trim().toLowerCase()
  if (!q) return props.servers
  return props.servers.filter(s => [s.name, s.ipv4, s.ipv6, s.group || '未分组'].join(' ').toLowerCase().includes(q))
})
const duplicate = computed(() => ['rename', 'create'].includes(mode.value) &&
  props.groups.some(g => g.name === destination.value?.trim()))
const canSubmit = computed(() => {
  const group = destination.value?.trim()
  if (group == null || duplicate.value || busy.value) return false
  if (mode.value === 'move') return props.targets.some(s => s.group !== group)
  if (mode.value === 'dissolve') return true
  return !!group && (mode.value !== 'create' || members.value.size > 0)
})

onMounted(() => dialog.value.showModal())

async function show(action, group = null) {
  mode.value = action
  source.value = group
  destination.value = action === 'rename' ? group.name : action === 'merge' ? null : ''
  search.value = error.value = ''
  members.value = new Set()
  await nextTick()
  const input = dialog.value?.querySelector('input[name="group"]')
  input?.focus()
  input?.select()
}

function back() {
  if (busy.value) return
  if (mode.value === 'list' || mode.value === 'move') emit('close')
  else show('list')
}

async function save() {
  if (!canSubmit.value) return
  busy.value = true
  error.value = ''
  const group = destination.value.trim()
  const payload = { group }
  if (mode.value === 'move') payload.server_ids = props.targets.map(s => s.id)
  else if (mode.value === 'create') payload.server_ids = [...members.value]
  else payload.source_group = source.value.name
  try {
    const { updated } = await api.put('/api/admin/servers/group', payload)
    toast(`已更新 ${updated} 台服务器的分组`)
    emit('changed', payload)
  } catch (e) {
    error.value = e.message || '更新失败，请重试'
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <dialog class="modal group-dialog" ref="dialog" aria-labelledby="group-title" @cancel.prevent="back">
    <div class="group-head">
      <h3 id="group-title">{{ title }}</h3>
      <button v-if="mode === 'list'" type="button" class="small" @click="show('create')"
              :disabled="!servers.length">＋ 新建分组</button>
    </div>
    <template v-if="mode === 'list'">
      <div v-if="!groups.length" class="empty muted">{{ servers.length ? '暂无分组。新建分组时可以直接选择服务器。' : '请先添加服务器，添加时可以直接新建分组。' }}</div>
      <input v-if="groups.length > 6" type="search" v-model="groupQuery" placeholder="搜索分组" aria-label="搜索分组" />
      <div v-if="groups.length && !visibleGroups.length" class="empty muted">没有匹配的分组</div>
      <div v-for="g in visibleGroups" :key="g.name" class="group-row">
        <button type="button" class="group-name" :title="'查看「' + g.name + '」的服务器'" @click="emit('filter', g.name)">
          <span>{{ g.name }}</span><small>{{ g.count }} 台</small>
        </button>
        <button type="button" class="ghost small" @click="show('rename', g)">重命名</button>
        <button type="button" class="ghost small" :disabled="groups.length < 2" @click="show('merge', g)">合并</button>
        <button type="button" class="danger small" @click="show('dissolve', g)">解散</button>
      </div>
      <div class="actions"><button class="ghost" @click="back">关闭</button></div>
    </template>

    <form v-else @submit.prevent="save">
      <template v-if="mode === 'move'">
        <p class="muted">{{ targets.length === 1 ? '服务器「' + targets[0].name + '」' : '已选择 ' + targets.length + ' 台服务器' }}</p>
        <ServerGroupField v-model="destination" :groups="groups" :samples="targets" label="目标分组" />
      </template>
      <template v-else-if="mode === 'create' || mode === 'rename'">
        <p v-if="source" class="muted">此变更将应用到「{{ source.name }}」的全部 {{ source.count }} 台服务器。</p>
        <div class="form-row">
          <label for="new-group">新分组名称</label>
          <input id="new-group" name="group" v-model="destination" required autocomplete="off" placeholder="例如 香港 / 生产环境" />
          <small v-if="duplicate && destination.trim() !== source?.name" class="warning">分组已存在，请使用移动或合并。</small>
        </div>
        <template v-if="mode === 'create'">
          <div class="form-row">
            <label for="find-member">选择服务器（已选 {{ members.size }} 台）</label>
            <input id="find-member" type="search" v-model="search" placeholder="搜索名称 / IP / 当前分组" />
          </div>
          <div class="members">
            <label v-for="s in matches" :key="s.id">
              <input v-model="members" type="checkbox" :value="s.id" />
              <span>{{ s.name }} <small class="muted">#{{ s.id }}</small></span>
              <small class="muted">{{ s.group || '未分组' }}</small>
            </label>
            <div v-if="!matches.length" class="empty muted">没有匹配的服务器</div>
          </div>
        </template>
      </template>
      <template v-else-if="mode === 'merge'">
        <p class="muted">将「{{ source.name }}」的 {{ source.count }} 台服务器全部移入目标分组，原分组将消失。</p>
        <div class="form-row">
          <label for="merge-target">合并到</label>
          <select id="merge-target" v-model="destination">
            <option :value="null" disabled>选择目标分组</option>
            <option v-for="g in groups.filter(g => g.name !== source.name)" :key="g.name" :value="g.name">{{ g.name }}（{{ g.count }} 台）</option>
          </select>
        </div>
      </template>
      <p v-else>解散「{{ source.name }}」后，组内的 {{ source.count }} 台服务器将移至「未分组」。服务器和历史数据都会保留。</p>
      <p v-if="error" role="alert" class="warning">{{ error }}</p>
      <div class="actions">
        <button class="ghost" type="button" :disabled="busy" @click="back">取消</button>
        <button :class="{ danger: mode === 'dissolve' }" type="submit" :disabled="!canSubmit">{{ busy ? '保存中…' : submitText }}</button>
      </div>
    </form>
  </dialog>
</template>

<style scoped>
.group-dialog {
  color: var(--text);
  width: 500px;
  overflow-wrap: anywhere;
}
.group-dialog::backdrop { background: rgb(0 0 0 / 70%); }
.group-head, .group-row, .group-name, .members label {
  display: flex;
  align-items: center;
  gap: 8px;
}
.group-head { justify-content: space-between; margin-bottom: 16px; }
.group-head h3 { margin: 0; }
.group-row { padding: 11px 0; border-bottom: 1px solid var(--border); }
.group-name {
  min-width: 0;
  flex: 1;
  text-align: left;
  color: var(--text);
  background: transparent;
  padding: 4px 0;
}
.group-name span { white-space: normal; }
.group-name:hover span { text-decoration: underline; }
.group-name small { color: var(--text-dim); font-weight: 400; }
.empty { padding: 16px 0; text-align: center; }
.warning { color: var(--red); }
.members { overflow: auto; max-height: 32vh; }
.members label { padding: 8px; cursor: pointer; border-radius: var(--radius-sm); }
.members label:hover { background: var(--muted); }
.members label > small { margin-left: auto; }
.members input { flex-shrink: 0; width: 16px; height: 16px; }
@media (max-width: 540px) {
  .group-dialog { padding: 18px; }
  .group-row { gap: 6px; flex-wrap: wrap; }
  .group-name { flex-basis: 100%; }
}
</style>
