<template>
  <section
    class="card flex min-h-[360px] flex-col overflow-hidden p-4 sm:p-5"
  >
    <div class="card-header mb-4 flex shrink-0 flex-wrap items-start justify-between gap-3 border-b border-rule pb-3">
      <div class="min-w-0">
        <h2 class="flex items-center gap-2 text-sm font-semibold text-ink">
          <span class="inline-flex h-4 w-4 text-ink-faint" aria-hidden="true">
            <Icon name="chart" size="sm" />
          </span>
          {{ t('channelMonitorV2.chart.title') }}
        </h2>
        <p class="mt-0.5 text-xs text-ink-soft">
          {{ t('channelMonitorV2.chart.description') }}
        </p>
      </div>
      <div class="flex w-full min-w-0 flex-wrap items-center justify-end gap-2 font-read text-[11px] text-ink-faint sm:w-auto">
        <span class="flex shrink-0 items-center gap-1">
          <span class="h-2 w-2 rounded-full" :style="{ backgroundColor: palette.series[3] }"></span>{{ t('channelMonitorV2.chart.errorLegend') }}
        </span>
        <span class="flex shrink-0 items-center gap-1">
          <span class="h-2 w-2 rounded-full" :style="{ backgroundColor: palette.series[2] }"></span>{{ t('channelMonitorV2.chart.cacheLegend') }}
        </span>
        <div class="inline-flex rounded-md border border-rule p-0.5 text-xs" role="group" :aria-label="t('channelMonitorV2.chart.rightAxis')">
          <button v-for="key in (['ttftP50', 'outputSpeed'] as const)" :key="key" type="button"
            class="rounded px-2 py-1.5 font-medium" :aria-pressed="right === key"
            :class="right === key ? 'bg-primary-50 text-primary-700 dark:bg-primary-900/40 dark:text-primary-300' : 'text-ink-soft hover:bg-paper-inset'"
            @click="right = key">{{ t('channelMonitorV2.metrics.' + key) }}</button>
        </div>
        <span class="badge badge-gray shrink-0">{{ bucketLabel }}</span>
        <button
          type="button"
          class="btn btn-secondary btn-sm shrink-0"
          :disabled="!zoomed"
          @click="resetChartZoom"
        >
          {{ t('channelMonitorV2.chart.resetZoom') }}
        </button>
      </div>
    </div>
    <div class="card-body min-h-0 flex-1 p-0">
      <div v-if="loading" class="flex h-[280px] items-center justify-center sm:h-[300px]">
        <div class="animate-pulse text-sm text-ink-faint">{{ t('common.loading') }}</div>
      </div>
      <div
        v-else-if="chartData"
        ref="chartRef"
        class="h-[280px] sm:h-[300px]"
        @wheel="onChartWheel"
      >
        <Line :aria-label="t('channelMonitorV2.chart.title')" :data="chartData" :options="chartOptions" />
      </div>
      <div v-else class="flex h-[280px] items-center justify-center sm:h-[300px]">
        <EmptyState
          :title="t('channelMonitorV2.chart.emptyTitle')"
          :description="t('channelMonitorV2.empty.description')"
        />
      </div>
    </div>
  </section>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { computed, ref, watch } from 'vue'
import {
  Chart as ChartJS,
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Title,
  Tooltip,
  Legend,
  Filler,
} from 'chart.js'
import { Line } from 'vue-chartjs'
import EmptyState from '@/components/common/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import type { MonitorCoverage, MonitorMetric, MonitorHealth } from '@/api/channelMonitorV2'
import { withAlpha } from '@/styles/chartPalette'
import { useChartTheme } from '@/features/chart-theme/useChartTheme'
import { monitorTimeline } from './monitorBuckets'
import { cacheHitPercent, formatMonitorMs, formatMonitorPercent, formatOutputSpeed } from '@/features/channel-monitor-v2/monitorFormat'
import {
  applyWheelZoom,
  clientXRatio,
  isZoomed,
  resetZoom,
  sliceByZoom,
  type ZoomState,
} from '@/features/channel-monitor-v2/monitorZoom'

ChartJS.register(CategoryScale, LinearScale, PointElement, LineElement, Title, Tooltip, Legend, Filler)
const { t, locale } = useI18n()

const props = defineProps<{
  trend: Array<{ bucket_start: string; metrics: MonitorMetric; health: MonitorHealth }>
  coverage: MonitorCoverage | null
  loading?: boolean
}>()

const chartRef = ref<HTMLElement | null>(null)
const zoom = ref<ZoomState>(resetZoom())
const zoomed = computed(() => isZoomed(zoom.value))

// 图表配色：序列与网格/轴色一律来自 chartPalette，主题切换时自动重取
const { palette } = useChartTheme()

const bucketLabel = computed(() => {
  const seconds = props.coverage?.bucket_seconds || 60
  const minutes = seconds / 60
  if (minutes < 60) return t('channelMonitorV2.bucket.minutes', { count: minutes })
  const hours = minutes / 60
  if (hours < 24) return t('channelMonitorV2.bucket.hours', { count: hours })
  return t('channelMonitorV2.bucket.days', { count: hours / 24 })
})

const right = ref<'ttftP50' | 'outputSpeed'>('ttftP50')
const speed = computed(() => right.value === 'outputSpeed')
const rightLabel = computed(() => t('channelMonitorV2.metrics.' + right.value))
const rightColor = computed(() => palette.value.series[speed.value ? 1 : 0])
const rightFormat = computed(() => speed.value ? formatOutputSpeed : formatMonitorMs)
const chartData = computed(() => {
  const points = visibleTrend.value
  if (!points.length) return null
  const labels = points.map((p) =>
    new Intl.DateTimeFormat(locale.value || undefined, {
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
    }).format(new Date(p.time))
  )
  const errorRates = points.map(({ bucket }) => bucket ? bucket.metrics.error_rate * 100 : null)
  const cacheRates = points.map(({ bucket }) => bucket ? cacheHitPercent(bucket.metrics) : null)
  const rightValues = points.map(({ bucket }) => bucket ? (speed.value ? bucket.metrics.output_tps : bucket.metrics.ttft.p50_ms) : null)
  const series = palette.value.series
  return {
    labels,
    datasets: [
      {
        label: t('channelMonitorV2.chart.errorDataset'),
        data: errorRates,
        borderColor: series[3],
        backgroundColor: withAlpha(series[3], 0.1),
        yAxisID: 'yPct',
        tension: 0.4,
        cubicInterpolationMode: 'monotone' as const,
        fill: 'origin' as const,
        pointRadius: pointRadii(errorRates),
        pointHoverRadius: 4,
        pointHitRadius: 10,
        borderWidth: 2,
      },
      {
        label: t('channelMonitorV2.chart.cacheDataset'),
        data: cacheRates,
        borderColor: series[2],
        backgroundColor: withAlpha(series[2], 0.08),
        yAxisID: 'yPct',
        tension: 0.4,
        cubicInterpolationMode: 'monotone' as const,
        fill: false,
        pointRadius: pointRadii(cacheRates),
        pointHoverRadius: 4,
        pointHitRadius: 10,
        borderWidth: 2,
      },
      {
        label: rightLabel.value,
        data: rightValues,
        borderColor: rightColor.value,
        backgroundColor: withAlpha(rightColor.value, 0.08),
        yAxisID: 'yRight',
        tension: 0.4,
        cubicInterpolationMode: 'monotone' as const,
        fill: false,
        pointRadius: pointRadii(rightValues),
        pointHoverRadius: 4,
        pointHitRadius: 10,
        borderWidth: 2,
      },
    ],
  }
})

/** Window the series by zoom state around the cursor — not always the last N points. */
const timeline = computed(() => props.coverage && props.trend.length ? monitorTimeline(props.coverage, props.trend) : [])
const visibleTrend = computed(() => sliceByZoom(timeline.value, zoom.value))

function onChartWheel(event: WheelEvent) {
  // Plain vertical wheel zooms X (narrower time range); shift/horizontal pans.
  event.preventDefault()
  const ratio = clientXRatio(event.clientX, chartRef.value)
  zoom.value = applyWheelZoom(zoom.value, event, ratio)
}

function resetChartZoom() {
  zoom.value = resetZoom()
}

watch(() => props.trend, () => {
  zoom.value = resetZoom()
})

function pointRadii(values: Array<number | null>) {
  return values.map((_, i) => values[i - 1] == null && values[i + 1] == null ? 3 : 0)
}

const chartOptions = computed(() => {
  const p = palette.value
  const text = p.axis
  const grid = p.grid
  const tooltipBg = p.surface
  const tooltipTitle = p.ink
  const tooltipBody = p.inkSoft
  return {
    responsive: true,
    maintainAspectRatio: false,
    interaction: { mode: 'index' as const, intersect: false },
    plugins: {
      legend: { display: false },
      tooltip: {
        backgroundColor: tooltipBg,
        titleColor: tooltipTitle,
        bodyColor: tooltipBody,
        borderColor: grid,
        borderWidth: 1,
        padding: 10,
        displayColors: true,
        callbacks: {
          label(ctx: { dataset: { label?: string; yAxisID?: string }; parsed: { y: number | null } }) {
            if (ctx.parsed.y == null) return
            const value = ctx.dataset.yAxisID === 'yRight' ? rightFormat.value(ctx.parsed.y) : formatMonitorPercent(ctx.parsed.y / 100)
            return ctx.dataset.label + ': ' + value
          },
          afterBody(items: { dataIndex: number }[]) {
            const m = visibleTrend.value[items[0].dataIndex].bucket!.metrics
            return speed.value ? t('channelMonitorV2.metrics.ttftP50') + ': ' + formatMonitorMs(m.ttft.p50_ms)
              : t('channelMonitorV2.metrics.outputSpeed') + ': ' + (m.output_tps == null ? '—' : formatOutputSpeed(m.output_tps))
          },
        },
      },
    },
    scales: {
      x: {
        ticks: { color: text, maxRotation: 0, autoSkip: true, maxTicksLimit: 8, autoSkipPadding: 24, font: { size: 10 } },
        grid: { display: false },
      },
      yPct: {
        type: 'linear' as const,
        position: 'left' as const,
        min: 0,
        max: 100,
        ticks: {
          color: text,
          maxTicksLimit: 6,
          font: { size: 10 },
          callback: (v: string | number) => `${v}%`,
        },
        grid: { color: grid, borderDash: [4, 4] },
        title: { display: true, text: t('channelMonitorV2.chart.percentAxis'), color: text, font: { size: 11 } },
      },
      yRight: {
        type: 'linear' as const,
        position: 'right' as const,
        min: 0,
        ticks: {
          color: rightColor.value,
          maxTicksLimit: 6,
          font: { size: 10 },
          callback: (v: string | number) => rightFormat.value(Number(v)),
        },
        grid: { display: false },
        title: { display: true, text: rightLabel.value, color: rightColor.value, font: { size: 11 } },
      },
    },
  }
})
</script>
