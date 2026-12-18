<script setup>
import { onMounted, onBeforeUnmount, ref, watch } from 'vue'
import * as echarts from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { GridComponent, TooltipComponent, LegendComponent, MarkAreaComponent } from 'echarts/components'
import { CanvasRenderer } from 'echarts/renderers'
import { historyMetrics, axisTime } from '../history'

echarts.use([LineChart, GridComponent, TooltipComponent, LegendComponent, MarkAreaComponent, CanvasRenderer])

const props = defineProps({
  series: { type: Array, required: true },
  metric: { type: String, required: true },
  hours: { type: Number, required: true },
})

const el = ref(null)
let chart, observer

function render() {
  if (!chart) return
  const css = getComputedStyle(el.value)
  const dim = css.getPropertyValue('--text-dim').trim()
  const line = css.getPropertyValue('--border').trim()
  const isLight = document.documentElement.classList.contains('light')
  const format = historyMetrics[props.metric].format
  const data = props.series[0].data
  const first = data[0][0]
  const last = data.at(-1)[0]
  const needsDate = props.hours >= 24 || new Date(first).toDateString() !== new Date(last).toDateString()
  const fields = historyMetrics[props.metric].fields
  const colors = isLight ? ['#2864d9', '#078359'] : ['#629bff', '#41d6a0']
  const legend = fields.length > 1
  const narrow = chart.getWidth() < 500
  // 单个时间点也要给时间轴一个有效范围。
  const margin = first === last ? (props.hours > 24 ? 3600000 : 60000) : 0

  chart.setOption({
    animation: false,
    // 只有 UDP 有数据时也保留绿色。
    color: props.series.map(s => colors[fields.findIndex(([, name]) => name === s.name)]),
    tooltip: {
      trigger: 'axis',
      confine: true,
      backgroundColor: css.getPropertyValue('--bg-soft').trim(),
      borderColor: line,
      textStyle: { color: css.getPropertyValue('--text').trim(), fontSize: 12 },
      formatter(rows) {
        if (!rows.length) return ''
        return [axisTime(rows[0].value[0], true),
          ...rows.map(row => `${row.marker} ${row.seriesName}　${format(row.value[1])}`)].join('<br>')
      },
    },
    legend: { show: legend, top: 0, itemWidth: 16, itemHeight: 8, textStyle: { color: dim } },
    grid: { left: 4, right: narrow ? 12 : 22, top: legend ? 43 : 18, bottom: 6, containLabel: true },
    xAxis: {
      type: 'time', min: first - margin, max: last + margin,
      minInterval: props.hours > 24 ? 3600000 : 60000,
      splitNumber: Math.min(9, Math.max(2, Math.floor(chart.getWidth() / (needsDate ? 142 : 108)))),
      axisLine: { lineStyle: { color: line } },
      axisTick: { show: false },
      axisLabel: { color: dim, fontSize: 11, hideOverlap: true, formatter: ms => axisTime(ms, needsDate) },
    },
    yAxis: {
      type: 'value', min: 0, splitNumber: 4,
      minInterval: props.metric === 'cpu' ? 0.1 : 1,
      axisLabel: { color: dim, fontSize: 11, formatter: props.metric === 'cpu' ? '{value}%' : format, hideOverlap: true },
      splitLine: { lineStyle: { color: line } },
    },
    series: props.series,
  }, { notMerge: true })
}

function resize() {
  if (!el.value?.clientWidth || !el.value.clientHeight) return
  if (!chart) {
    chart = echarts.init(el.value)
  } else {
    if (chart.getWidth() === el.value.clientWidth && chart.getHeight() === el.value.clientHeight) return
    chart.resize()
  }
  render()
}

onMounted(() => {
  resize()
  observer = new ResizeObserver(resize)
  observer.observe(el.value)
  window.addEventListener('probe-theme', render)
})
onBeforeUnmount(() => {
  observer?.disconnect()
  window.removeEventListener('probe-theme', render)
  chart?.dispose()
  chart = null
})
watch(() => props.series, render, { flush: 'post' })
</script>

<template>
  <div ref="el" class="chart" role="img" :aria-label="historyMetrics[metric].label + ' 历史趋势'"></div>
</template>

<style scoped>
.chart { min-width: 0; width: 100%; height: 254px; }
@container (max-width: 500px) {
  .chart { height: 220px; }
}
</style>
