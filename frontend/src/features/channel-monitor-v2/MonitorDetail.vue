<template>
  <section class="card grid min-w-0 overflow-hidden lg:grid-cols-[31%_minmax(0,1fr)]">
    <aside class="hidden min-w-0 border-r border-rule py-6 lg:block">
      <h2 class="mb-3 px-5 font-semibold text-ink">{{ groupBy === 'platform_group' ? t('channelMonitorV2.detail.groups') : t('channelMonitorV2.matrix.dimension') }}</h2>
      <div class="max-h-[34rem] overflow-y-auto pr-2">
        <button v-for="row in rows" :key="keyOf(row)" type="button" :aria-pressed="current === row"
          class="flex w-full items-center gap-2 rounded-r-md border-l-[3px] py-3 pl-4 pr-3 text-left text-sm"
          :class="current === row ? 'border-primary-600 bg-primary-50 dark:bg-primary-900/30' : 'border-transparent hover:bg-paper-inset'"
          @click="selection = keyOf(row)">
          <Icon :name="state[row.health.overall].icon" :class="state[row.health.overall].color" class="shrink-0" size="md" />
          <span class="min-w-0 flex-1 break-words font-medium text-ink">{{ label(row) }}<small v-if="row.group_id || row.model" class="block text-xs font-normal text-ink-faint">{{ row.platform }}</small></span>
          <span class="max-w-[44%] text-right text-xs font-medium" :class="state[row.health.overall].color">{{ status(row.health.overall) }}</span>
        </button>
      </div>
    </aside>
    <div class="min-w-0 p-4 sm:p-6">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <select v-if="current" v-model="selection" :aria-label="t('channelMonitorV2.matrix.dimension')" class="min-w-0 max-w-[55%] rounded-md border border-rule bg-surface px-2 py-1.5 text-sm text-ink lg:hidden">
          <option v-for="row in rows" :key="keyOf(row)" :value="keyOf(row)">{{ label(row) }}{{ row.group_id || row.model ? ` · ${row.platform}` : '' }}</option>
        </select>
        <div v-if="current" class="order-last flex w-full min-w-0 flex-wrap items-center gap-3 lg:order-none lg:w-auto">
          <h2 class="break-all text-2xl font-semibold text-ink">{{ label(current) }}</h2>
          <span class="inline-flex items-center gap-1 rounded-full px-2.5 py-1 text-sm font-medium" :class="state[current.health.overall].color" style="background-color: color-mix(in srgb, currentColor 9%, transparent)">
            <Icon :name="state[current.health.overall].icon" size="sm" />{{ status(current.health.overall) }}
          </span>
        </div>
        <slot />
      </div>
      <template v-if="current">
        <dl class="my-5 grid grid-cols-2 gap-2 text-sm text-ink-soft xl:grid-cols-4">
          <div v-for="item in metrics" :key="item.key" class="relative rounded-lg border px-3 py-2"
            :class="item.key === selected ? 'border-primary-500 bg-primary-50 dark:bg-primary-900/30' : 'border-rule hover:bg-paper-inset'">
            <dt><button type="button" class="text-left font-medium after:absolute after:inset-0" :aria-pressed="item.key === selected"
              @click="selected = item.key">{{ item.label }}</button></dt>
            <dd class="mt-1 text-xl font-semibold tabular-nums text-ink">{{ current.buckets.length ? display(item, current.metrics) : '—' }}</dd>
          </div>
        </dl>
        <h3 class="mb-3 font-semibold text-ink">{{ trendTitle }}</h3>
        <div class="relative h-48">
          <Line v-if="values.some(v => v != null)" :aria-label="trendTitle" :data="chart" :options="options" />
          <p v-else class="grid h-full place-items-center text-sm text-ink-soft">{{ t('channelMonitorV2.chart.emptyTitle') }}</p>
        </div>
        <h3 class="mb-3 mt-6 font-semibold text-ink">{{ t('channelMonitorV2.detail.changes') }}</h3>
        <ol v-if="changes.length" class="max-h-40 overflow-auto text-sm">
          <li v-for="entry in changes" :key="entry.time" class="flex flex-wrap items-center gap-x-3 py-1.5 text-ink-soft">
            <span class="h-2 w-2 rounded-full bg-current" :class="state[entry.to].color"></span>
            <time :datetime="entry.time" class="tabular-nums">{{ stamp.format(new Date(entry.time)) }}</time>
            <span>{{ status(entry.from) }} → <strong :class="state[entry.to].color">{{ status(entry.to) }}</strong></span>
          </li>
        </ol>
        <p v-else class="text-sm text-ink-soft">{{ t(current.buckets.length ? 'channelMonitorV2.detail.noChange' : 'channelMonitorV2.empty.title') }}</p>
      </template>
      <EmptyState v-else :title="t('channelMonitorV2.empty.title')" :description="t('channelMonitorV2.empty.description')" />
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { CategoryScale, Chart, LinearScale, LineElement, PointElement, Tooltip } from 'chart.js'
import { Line } from 'vue-chartjs'
import type { HealthState, MonitorCoverage, MonitorMatrixGroupBy, MonitorMatrixRow, MonitorMetric } from '@/api/channelMonitorV2'
import Icon from '@/components/icons/Icon.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import { useChartTheme } from '@/features/chart-theme/useChartTheme'
import { monitorTimeline } from './monitorBuckets'
import { cacheHitPercent, formatMonitorMs, formatOutputSpeed } from './monitorFormat'

Chart.register(CategoryScale, LinearScale, LineElement, PointElement, Tooltip)
const props = defineProps<{ rows: MonitorMatrixRow[]; coverage: MonitorCoverage; groupBy: MonitorMatrixGroupBy }>()
const { t, locale } = useI18n()
const { palette } = useChartTheme()
const state = {
  healthy: { icon: 'checkCircle', color: 'text-success-700 dark:text-success-400' },
  warning: { icon: 'exclamationTriangle', color: 'text-warning-700 dark:text-warning-400' },
  critical: { icon: 'xCircle', color: 'text-danger-700 dark:text-danger-400' },
  unknown: { icon: 'questionCircle', color: 'text-ink-soft' },
} as const
const status = (s: HealthState) => t('channelMonitorV2.detail.' + s)
const keyOf = (row: MonitorMatrixRow) => JSON.stringify([row.platform, row.group_id, row.model])
const label = (row: MonitorMatrixRow) => [row.group_name || (row.group_id && '#' + row.group_id), row.model].filter(Boolean).join(' / ') || row.platform
const selection = ref('')
const current = computed(() => props.rows.find(row => keyOf(row) === selection.value) ?? props.rows[0])
watch(current, row => { selection.value = row ? keyOf(row) : '' }, { immediate: true })
const selected = ref('successRate')
const metrics = computed(() => [
  { key: 'successRate', value: (m: MonitorMetric) => m.has_samples ? Number((m.success_rate * 100).toFixed(2)) : null, color: 0 },
  { key: 'ttftP50', value: (m: MonitorMetric) => m.ttft.p50_ms, color: 0 },
  { key: 'cacheRate', value: cacheHitPercent, color: 2 },
  { key: 'outputSpeed', value: (m: MonitorMetric) => m.output_tps, color: 1 },
].map(item => ({ ...item, label: t('channelMonitorV2.metrics.' + item.key) })))
const active = computed(() => metrics.value.find(item => item.key === selected.value)!)
const trendTitle = computed(() => t('channelMonitorV2.detail.trend', { metric: active.value.label }))
function display(item: typeof active.value, m: MonitorMetric) {
  const n = item.value(m)
  if (n == null) return '—'
  if (item.key === 'ttftP50') return n >= 1000 ? (n / 1000).toFixed(2) + ' s' : formatMonitorMs(n)
  if (item.key === 'outputSpeed') return formatOutputSpeed(n)
  return n.toFixed(2) + '%'
}
const stamp = computed(() => new Intl.DateTimeFormat(locale.value, {
  month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false,
}))
const timeline = computed(() => monitorTimeline(props.coverage, current.value.buckets))
const slots = computed(() => timeline.value.map(s => s.bucket))
const values = computed(() => slots.value.map(b => b ? active.value.value(b.metrics) : null))
const changes = computed(() => {
  const result = []
  for (let i = 1; i < slots.value.length; i++) {
    const from = slots.value[i - 1]?.health.overall
    const to = slots.value[i]?.health.overall
    if (from && to && from !== to) result.push({ time: timeline.value[i].time, from, to })
  }
  return result.reverse()
})
const lineColor = computed(() => palette.value.series[active.value.color])
const chart = computed(() => ({
  labels: timeline.value.map(s => stamp.value.format(new Date(s.time))),
  datasets: [{
    label: active.value.label, data: values.value,
    borderColor: lineColor.value, borderWidth: 2.5, pointHoverRadius: 4,
    pointRadius: values.value.map((_, i, a) => slots.value[i]?.health.overall === 'critical' || (a[i - 1] == null && a[i + 1] == null) ? 3 : 0),
    pointBackgroundColor: slots.value.map(b => b?.health.overall === 'critical' ? palette.value.series[3] : lineColor.value),
  }],
}))
const options = computed(() => ({
  responsive: true, maintainAspectRatio: false, animation: false as const,
  interaction: { intersect: false, mode: 'index' as const },
  plugins: { legend: { display: false }, tooltip: { displayColors: false, callbacks: {
    label: ({ dataIndex }: { dataIndex: number }) => metrics.value.map(item => item.label + ': ' + display(item, slots.value[dataIndex]!.metrics)),
  } } },
  scales: {
    x: { ticks: { color: palette.value.axis, maxRotation: 0, maxTicksLimit: 5 }, grid: { display: false } },
    y: {
      max: selected.value === 'successRate' || selected.value === 'cacheRate' ? 100 : undefined,
      suggestedMin: selected.value === 'successRate' ? 90 : 0,
      ticks: { color: palette.value.axis, maxTicksLimit: 5, callback: (n: number | string) => {
        if (selected.value === 'outputSpeed') return formatOutputSpeed(Number(n))
        if (selected.value === 'ttftP50') return formatMonitorMs(Number(n))
        return n + '%'
      } }, grid: { color: palette.value.grid },
    },
  },
}))
</script>
