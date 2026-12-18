import test from 'node:test'
import assert from 'node:assert/strict'
import { fmtUptime, fmtTime, fmtSpeed, fmtBytes, fmtPercent } from '../src/format.js'
import { makeSeries, historyMetrics, axisTime } from '../src/history.js'
import { readPreference, savePreference, getTheme } from '../src/theme.js'

test('missing fields stay distinct from zero readings', () => {
  for (const format of [fmtUptime, fmtSpeed, fmtBytes, fmtPercent]) {
    for (const missing of [null, undefined, NaN, Infinity]) assert.equal(format(missing), '—')
  }
  assert.equal(fmtUptime(0), '0秒')
  assert.equal(fmtUptime(47), '47秒')
  assert.equal(fmtSpeed(0), '0 B/s')
  assert.equal(fmtPercent(0), '0.0%')
  assert.equal(fmtTime(0), '—')
})

test('legacy connection history is absent, not an artificial zero line', () => {
  const before = [{ts: 60, tcp_conn_count: null, udp_conn_count: null}, {ts: 120}]
  assert.deepEqual(makeSeries(before, 'connections', 1), [])
  const mixed = [...before, {ts: 180, tcp_conn_count: 1674, udp_conn_count: 0}]
  const [tcp, udp] = makeSeries(mixed, 'connections', 1)
  assert.equal(tcp.name, 'TCP')
  assert.equal(udp.name, 'UDP')
  assert.deepEqual(tcp.data, [[60000, null],[120000, null],[180000,1674]])
  assert.deepEqual(udp.data[2], [180000, 0])
  assert.ok(udp.showSymbol && udp.symbolSize(null, { dataIndex: 2 }) > 0)
  assert.equal(tcp.markArea, undefined)
  assert.equal(udp.markArea, undefined)
})

test('TCP and UDP use solid lines across missing minutes and hours without changing measurements', () => {
  for (const [hours, step] of [[1, 60], [168, 3600]]) {
    const points = [
      { ts: step, tcp_conn_count: 1500, udp_conn_count: 240 },
      { ts: 2 * step, tcp_conn_count: 1400, udp_conn_count: 200 },
      { ts: 6 * step, tcp_conn_count: 1200, udp_conn_count: 0 },
      { ts: 7 * step, tcp_conn_count: 1100, udp_conn_count: 100 },
    ]
    const [tcp, udp] = makeSeries(points, 'connections', hours)
    for (const line of [tcp, udp]) {
      assert.equal(line.lineStyle.type, 'solid')
      assert.equal(line.connectNulls, true)
      assert.equal(line.smooth, false)
      assert.deepEqual(line.data.slice(2, 5), [3, 4, 5].map(i => [i * step * 1000, null]))
      assert.deepEqual(line.markArea.data, [[{ xAxis: 2 * step * 1000 }, { xAxis: 6 * step * 1000 }]])
    }
    assert.equal(udp.data[5][1], 0)
    assert.equal(tcp.lineStyle.width, udp.lineStyle.width)
  }
  assert.equal(historyMetrics.connections.format(null), '未采样')
  assert.equal(historyMetrics.connections.format(0), '0')
})

test('equal counts retain both solid strokes and no false gaps', () => {
  const [tcp, udp] = makeSeries([0, 60, 120].map(ts => ({
    ts, tcp_conn_count: 0, udp_conn_count: 0,
  })), 'connections', 1)
  assert.deepEqual(tcp.data, udp.data)
  assert.ok(tcp.lineStyle.width > udp.lineStyle.width)
  assert.equal(tcp.markArea, undefined)
  assert.equal(udp.markArea, undefined)
})

test('only internal gaps of the affected protocol are marked', () => {
  const [tcp, udp] = makeSeries([
    { ts: 0, tcp_conn_count: 1 },
    { ts: 60, tcp_conn_count: 1, udp_conn_count: 2 },
    { ts: 120, tcp_conn_count: 1, udp_conn_count: null },
    { ts: 180, tcp_conn_count: 1, udp_conn_count: 0 },
    { ts: 240, tcp_conn_count: 1 },
  ], 'connections', 1)
  assert.equal(tcp.markArea, undefined)
  assert.deepEqual(udp.markArea.data, [[{ xAxis: 60000 }, { xAxis: 180000 }]])
})

test('other metrics still break across gaps without losing valid values', () => {
  const [cpu] = makeSeries([{ts: 60,cpu: 2.45}, {ts: 300,cpu: 0}], 'cpu', 24)
  assert.deepEqual(cpu.data, [[60000, 2.45], [120000, null], [300000, 0]])
  assert.equal(cpu.connectNulls, false)
  const [tcp] = makeSeries([{ts: 0,tcp_conn_count: 1}, {ts: 3600,tcp_conn_count: 2}], 'connections', 168)
  assert.equal(tcp.data.length, 2)
  assert.equal(tcp.showSymbol, false)
  const sample = new Date(2026, 11, 18, 8, 5)
  assert.equal(axisTime(sample.valueOf(), true), '12-18 08:05')
  assert.equal(axisTime(sample.valueOf()), '08:05')
})

test('disabled browser storage does not prevent rendering', (t) => {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, 'localStorage')
  Object.defineProperty(globalThis, 'localStorage', { configurable: true, get() { throw new Error('denied') } })
  t.after(() => {
    if (descriptor) Object.defineProperty(globalThis, 'localStorage', descriptor)
    else delete globalThis.localStorage
  })
  assert.equal(readPreference('probe_view_mode', 'card'), 'card')
  assert.equal(getTheme(), 'dark')
  assert.doesNotThrow(() => savePreference('probe_theme', 'light'))
})
