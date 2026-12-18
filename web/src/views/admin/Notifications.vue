<script setup>
import { onMounted, ref, computed } from 'vue'
import { api } from '../../api'
import { toast } from '../../clipboard'
import { confirmDialog } from '../../dialog'

const list = ref([])
const showModal = ref(false)
const editing = ref(null)
const form = ref(defaultForm())
const busy = ref(false)
const clearBody = ref(false)
const savedSecret = computed(() => editing.value?.type === form.value.type && editing.value.has_secret)
const savedTemplate = computed(() => editing.value?.type === form.value.type && editing.value.has_body)

function closeModal() {
  showModal.value = false
  form.value = defaultForm()
  editing.value = null
  clearBody.value = false
}

function defaultForm() {
  return {
    name: '',
    type: 'telegram',
    enabled: true,
    tg: { bot_token: '', chat_id: '' },
    email: { host: '', port: 465, username: '', password: '', from: '', to: '' },
    webhook: { url: '', method: 'POST', content_type: 'application/json', body: '' },
  }
}

async function load() {
  list.value = await api.get('/api/admin/notifications')
}

function openCreate() {
  editing.value = null
  form.value = defaultForm()
  showModal.value = true
}

async function openEdit(n) {
  if (busy.value) return
  busy.value = true
  try {
    const detail = await api.post(`/api/admin/notifications/${n.id}/edit`, {})
    const f = defaultForm()
    f.name = detail.name
    f.type = detail.type
    f.enabled = detail.enabled
    const key = detail.type === 'telegram' ? 'tg' : detail.type
    Object.assign(f[key], detail.config)
    editing.value = detail
    form.value = f
    showModal.value = true
  } catch (e) {
    toast(e.message || '读取通知配置失败', 3000)
  } finally {
    busy.value = false
  }
}

const configForType = computed(() => {
  const f = form.value
  if (f.type === 'telegram') return f.tg
  if (f.type === 'email') return f.email
  return f.webhook
})

async function save() {
  if (busy.value) return
  if (!form.value.name.trim()) return toast('请填写通知渠道名称')
  const clear = form.value.type === 'webhook' && savedTemplate.value && clearBody.value
  const payload = {
    name: form.value.name.trim(),
    type: form.value.type,
    enabled: form.value.enabled,
    config: JSON.stringify(clear ? { ...configForType.value, body: '' } : configForType.value),
    clear_body: !!clear,
  }
  busy.value = true
  try {
    if (editing.value) {
      await api.put(`/api/admin/notifications/${editing.value.id}`, payload)
    } else {
      await api.post('/api/admin/notifications', payload)
    }
    closeModal()
    await load().catch(() => toast('已保存，请刷新列表'))
  } catch (e) {
    toast(e.message || '保存失败', 4000)
  } finally {
    busy.value = false
  }
}

async function remove(n) {
  if (busy.value || !(await confirmDialog(`删除通知渠道「${n.name}」？`, { title: '删除通知渠道', okText: '删除', danger: true }))) return
  busy.value = true
  try {
    await api.del(`/api/admin/notifications/${n.id}`)
    await load().catch(() => toast('已删除，请刷新列表'))
  } catch (e) {
    toast(e.message || '删除失败', 3000)
  } finally {
    busy.value = false
  }
}

async function test(n) {
  if (busy.value) return
  busy.value = true
  try {
    await api.post(`/api/admin/notifications/${n.id}/test`, {})
    toast('测试消息已发送')
  } catch (e) {
    toast(e.message || '发送失败，请检查渠道配置和网络', 3000)
  } finally {
    busy.value = false
  }
}

const typeLabel = { telegram: 'Telegram', email: '邮件', webhook: 'Webhook' }
onMounted(() => load().catch(() => toast('读取通知渠道失败，请刷新重试')))
</script>

<template>
  <div>
    <div class="page-head">
      <h2>通知渠道</h2>
      <button :disabled="busy" @click="openCreate">+ 添加渠道</button>
    </div>

    <div class="card">
      <table>
        <thead><tr><th>名称</th><th>类型</th><th>状态</th><th class="row-actions">操作</th></tr></thead>
        <tbody>
          <tr v-for="n in list" :key="n.id">
            <td>{{ n.name }}</td>
            <td><span class="chip">{{ typeLabel[n.type] || n.type }}</span></td>
            <td><span class="badge" :class="n.enabled ? 'online' : 'offline'">{{ n.enabled ? '启用' : '停用' }}</span></td>
            <td class="row-actions">
              <button class="ghost small" :disabled="busy" @click="test(n)">测试</button>
              <button class="ghost small" :disabled="busy" @click="openEdit(n)">编辑</button>
              <button class="danger small" :disabled="busy" @click="remove(n)">删除</button>
            </td>
          </tr>
          <tr v-if="list.length === 0"><td colspan="4" class="muted" style="text-align:center">暂无通知渠道</td></tr>
        </tbody>
      </table>
    </div>

    <div v-if="showModal" class="modal-mask" @click.self="!busy && closeModal()">
      <div class="modal">
        <h3>{{ editing ? '编辑' : '添加' }}通知渠道</h3>
        <div class="form-row">
          <label>名称</label>
          <input v-model="form.name" />
        </div>
        <div class="form-row">
          <label>类型</label>
          <select v-model="form.type">
            <option value="telegram">Telegram</option>
            <option value="email">邮件 SMTP</option>
            <option value="webhook">通用 Webhook</option>
          </select>
        </div>

        <template v-if="form.type === 'telegram'">
          <p v-if="savedSecret" class="muted">Token 留空保留原值，更改 Chat ID 时请重新输入。</p>
          <div class="form-row"><label for="notify-token">Bot Token</label><input id="notify-token" v-model="form.tg.bot_token" type="password" autocomplete="new-password" :placeholder="savedSecret ? '已设置，留空保留' : '请输入 Bot Token'" /></div>
          <div class="form-row"><label>Chat ID</label><input v-model="form.tg.chat_id" /></div>
        </template>

        <template v-else-if="form.type === 'email'">
          <div class="form-row"><label>SMTP 主机</label><input v-model="form.email.host" /></div>
          <div class="form-row"><label>端口</label><input v-model.number="form.email.port" type="number" /></div>
          <div class="form-row"><label>用户名</label><input v-model="form.email.username" /></div>
          <div class="form-row">
            <label for="notify-password">密码 / 授权码</label>
            <input id="notify-password" v-model="form.email.password" type="password" autocomplete="new-password" :placeholder="savedSecret ? '已设置，留空保留' : '请输入密码或授权码'" />
            <small v-if="savedSecret" class="muted">更改主机、端口、用户名或收发地址后需重新输入密码。</small>
          </div>
          <div class="form-row"><label>发件人（留空用用户名）</label><input v-model="form.email.from" /></div>
          <div class="form-row"><label>收件人（逗号分隔）</label><input v-model="form.email.to" /></div>
        </template>

        <template v-else>
          <div class="form-row">
            <label for="notify-url">URL</label>
            <input id="notify-url" v-model="form.webhook.url" type="password" autocomplete="new-password" :placeholder="savedSecret ? '已设置，留空保留原地址' : '请输入 Webhook URL'" />
            <small v-if="savedTemplate" class="muted">更改地址时请重新填写请求体模板，或选择清空模板。</small>
          </div>
          <div class="form-row"><label>方法</label>
            <select v-model="form.webhook.method"><option>POST</option><option>GET</option><option>PUT</option></select>
          </div>
          <div class="form-row"><label>Content-Type</label><input v-model="form.webhook.content_type" /></div>
          <div class="form-row">
            <label for="notify-template">请求体模板（可用 <span v-pre>{{title}} 与 {{body}}</span> 占位符）</label>
            <textarea id="notify-template" v-model="form.webhook.body" rows="3" spellcheck="false" autocomplete="off"
                      :disabled="clearBody" :placeholder="savedTemplate ? '已设置，留空保留原模板' : '留空发送默认 JSON'"></textarea>
            <label v-if="savedTemplate"><input type="checkbox" v-model="clearBody" class="cb" /> 清空原模板，改用默认 JSON</label>
          </div>
        </template>

        <div class="form-row checkbox-row">
          <label><input type="checkbox" v-model="form.enabled" class="cb" /> 启用</label>
        </div>
        <div class="actions">
          <button class="ghost" :disabled="busy" @click="closeModal">取消</button>
          <button :disabled="busy" @click="save">{{ busy ? '保存中…' : '保存' }}</button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cb { width: auto; margin-right: 6px; }
</style>
