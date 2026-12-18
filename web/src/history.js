import { fmtBytes, fmtPercent, fmtSpeed } from './format.js'

export const historyMetrics = {
  cpu: { label: 'CPU', fields: [['cpu', 'CPU']], format: fmtPercent },
  mem: { label: '内存', fields: [['mem_used', '内存']], format: fmtBytes },
  net: { label: '网络', fields: [['net_in', '下行'], ['net_out', '上行']], format: fmtSpeed },
  connections: {
    label: 'TCP / UDP',
    fields: [['tcp_conn_count', 'TCP'], ['udp_conn_count', 'UDP']],
    format: (n) => Number.isFinite(n) ? String(n) : '未采样',
  },
}

// 只标记两次有效读数之间的空档。旧版未记录的历史不向前或向后延长。
function connectionGaps(data) {
  const gaps = []
  let last = -1
  data.forEach(([time, value], i) => {
    if (value == null) return
    if (last >= 0 && i > last + 1) {
      gaps.push([{ xAxis: data[last][0] }, { xAxis: time }])
    }
    last = i
  })
  return gaps
}

// 保留真实时间和空值。连接数只在绘图时跨过缺测点，不补造读数。
export function makeSeries(points, metric, hours) {
  const interval = hours > 24 ? 3600 : 60
  const connections = metric === 'connections'
  const overlap = connections && points.every(p => p.tcp_conn_count === p.udp_conn_count)
  return historyMetrics[metric].fields.map(([key, name]) => {
    const data = []
    let previous
    for (const p of points) {
      if (!Number.isFinite(p.ts)) continue
      if (p.ts - previous > interval) {
        // 时间轴提示会吸附到最近的点。缺测时保留各个采样时间，值仍为 null。
        const limit = connections ? hours * 3600 / interval : 1
        for (let i = 1; i <= limit && previous + i * interval < p.ts; i++) {
          data.push([(previous + i * interval) * 1000, null])
        }
      }
      data.push([p.ts * 1000, Number.isFinite(p[key]) ? p[key] : null])
      previous = p.ts
    }
    // 单个样本无法连成线，单独显示标记。
    const isolated = (i) => data[i]?.[1] != null && data[i - 1]?.[1] == null && data[i + 1]?.[1] == null
    const hasSingle = data.some((_, i) => isolated(i))
    const gaps = connections ? connectionGaps(data) : []
    return {
      name, data, type: 'line', showSymbol: hasSingle, symbol: 'circle',
      symbolSize: hasSingle ? (_, { dataIndex }) => isolated(dataIndex) ? 7 : 0 : 6,
      connectNulls: connections,
      smooth: connections ? false : 0.18,
      // 两条曲线重合时，较宽的 TCP 仍能露出边缘。
      lineStyle: { width: overlap && key === 'tcp_conn_count' ? 4 : 2, type: 'solid' },
      markArea: gaps.length ? {
        silent: true,
        itemStyle: { color: 'rgba(145, 150, 170, 0.07)' },
        data: gaps,
      } : undefined,
      areaStyle: metric === 'cpu' || metric === 'mem' ? { opacity: 0.2 } : undefined,
    }
  }).filter(s => s.data.some(([, n]) => n !== null))
}

export function axisTime(ms, withDate = false) {
  const date = new Date(ms)
  const pad = n => String(n).padStart(2, '0')
  const day = withDate ? `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ` : ''
  return `${day}${pad(date.getHours())}:${pad(date.getMinutes())}`
}
