import assert from 'node:assert/strict'
import test from 'node:test'
import { groupSuggestions } from '../src/groupSuggestions.js'

test('matches shared names and tags, preferring existing groups', () => {
  const rows = [{ name: '东京节点 01', tags: ['专线', '低延迟'] }, { name: '东京节点 02', tags: ['专线'] }]
  assert.deepEqual(groupSuggestions(rows, []), ['专线', '东京'])
  assert.deepEqual(groupSuggestions(rows, [{ name: '东京' }]), ['东京', '专线'])
  assert.deepEqual(groupSuggestions([{ name: 'hk-01' }, { name: 'HK-02' }], [{ name: 'HK' }]), ['HK'])
})

test('avoids unrelated suggestions and moves that would change nothing', () => {
  assert.deepEqual(groupSuggestions([], []), [])
  assert.deepEqual(groupSuggestions([{ name: '香港 01' }, { name: '大阪 02' }], []), [])
  assert.deepEqual(groupSuggestions([{ name: '香港-01', group: '香港', tags: ['香港'] }], [{ name: '香港' }]), [])
  assert.deepEqual(groupSuggestions([{ name: '123' }], []), [])
})
