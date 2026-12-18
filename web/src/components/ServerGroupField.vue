<script setup>
import { computed, nextTick, ref, useId } from 'vue'
import { groupSuggestions } from '../groupSuggestions.js'

const props = defineProps({
  samples: { type: Array, default: () => [] },
  groups: { type: Array, required: true },
  label: { type: String, default: '分组' },
})
const group = defineModel()
const suggestions = computed(() => groupSuggestions(props.samples, props.groups))
const id = useId()
const creating = ref(false)
const field = ref(null)
let previous

function choose(name) {
  if (!creating.value) previous = group.value
  creating.value = !props.groups.some(g => g.name === name)
  group.value = name
}

async function toggle() {
  if (creating.value) {
    group.value = previous
  } else {
    previous = group.value
    group.value = ''
  }
  creating.value = !creating.value
  await nextTick()
  field.value?.focus()
}
</script>

<template>
  <div class="form-row">
    <label :for="id">{{ creating ? '新分组名称' : label }}</label>
    <div class="group-input">
      <input v-if="creating" :id="id" ref="field" v-model="group" required pattern=".*\S.*"
             placeholder="输入新分组名称" autocomplete="off" />
      <select v-else :id="id" ref="field" v-model="group">
        <option v-if="group == null" :value="null" disabled>选择目标分组</option>
        <option value="">未分组</option>
        <option v-for="g in props.groups" :key="g.name" :value="g.name">{{ g.name }}（{{ g.count }} 台）</option>
      </select>
      <button type="button" class="ghost" @click="toggle">{{ creating ? '选择已有' : '＋ 新建分组' }}</button>
    </div>
    <div class="suggestions" v-if="suggestions.length">
      <span class="muted">推荐</span>
      <button v-for="name in suggestions" :key="name" type="button" class="small ghost"
              :aria-pressed="name === group" @click="choose(name)">{{ name }}</button>
    </div>
    <small v-if="creating && props.groups.some(g => g.name === group.trim())" class="muted">此分组已存在，将加入现有分组。</small>
  </div>
</template>

<style scoped>
.group-input { display: flex; gap: 8px; }
.group-input select, .group-input input { min-width: 0; }
.suggestions { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; font-size: 12px; margin-top: 8px; }
.suggestions button { max-width: 100%; overflow: hidden; text-overflow: ellipsis; }
.suggestions button[aria-pressed="true"] { border-color: var(--accent); }
</style>
