<template>
  <AppLayout portal>
    <div class="gateway-dashboard space-y-4">
      <header>
        <h1>{{ t('portal.platformOverview') }}</h1>
        <p class="mt-1 text-sm text-ink-soft">{{ t('portal.platformSummary') }}</p>
      </header>

      <div v-if="loading" role="status" :aria-label="t('common.loading')" class="flex items-center justify-center py-12">
        <LoadingSpinner />
      </div>

      <template v-else-if="stats">
        <div v-if="hasPartialUsage" role="status" data-testid="usage-partial-notice"
          class="border-l-2 border-l-warning-500 border-y border-r border-rule bg-warning-50 px-4 py-3 text-sm text-warning-900 dark:bg-warning-900/20 dark:text-warning-200">
          <p v-if="!acceptedDate">{{ t('admin.dashboard.partialUsage') }}</p>
          <p v-if="verifiedTotals">
            {{ acceptedDate ? t('admin.dashboard.intervalCoverage') : t('admin.dashboard.verifiedCoverage') }}
            {{ verifiedTotals.start_date }} → {{ verifiedTotals.end_date }} ({{ verifiedTotals.timezone }})
          </p>
          <p v-if="acceptedDate">{{ t('admin.dashboard.acceptedDay', { date: acceptedDate }) }}</p>
        </div>

        <!-- 读数册：核心计数 -->
        <section class="panel">
          <div class="panel-header flex-wrap gap-2">
            <h2 class="text-sm font-semibold text-ink">{{ t('admin.dashboard.apiKeys') }} · {{ t('admin.dashboard.accounts') }}</h2>
            <span class="font-read text-[0.6875rem] text-ink-faint">{{ t('common.total') }}</span>
          </div>
          <div class="grid grid-cols-2 divide-rule border-t-0 sm:grid-cols-4 sm:divide-x">
            <div class="border-b border-rule p-4 sm:border-b-0">
              <p class="stat-label">{{ t('admin.dashboard.apiKeys') }}</p>
              <p class="stat-value mt-1">{{ stats.total_api_keys }}</p>
              <p class="stat-trend stat-trend-up">{{ stats.active_api_keys }} {{ t('common.active') }}</p>
            </div>
            <div class="border-b border-rule p-4 sm:border-b-0">
              <p class="stat-label">{{ t('admin.dashboard.accounts') }}</p>
              <p class="stat-value mt-1">{{ stats.total_accounts }}</p>
              <p class="stat-trend">
                <span class="text-success-600 dark:text-success-400">{{ stats.normal_accounts }} {{ t('common.active') }}</span>
                <span v-if="stats.error_accounts > 0" class="ml-1 text-danger-600 dark:text-danger-400">
                  {{ stats.error_accounts }} {{ t('common.error') }}
                </span>
              </p>
            </div>
            <div class="border-b border-rule p-4 sm:border-b-0">
              <p class="stat-label">{{ t('admin.dashboard.todayRequests') }}</p>
              <p class="stat-value mt-1">{{ formatNumber(usageAvailable('today') ? stats.today_requests : null) }}</p>
              <p class="stat-trend">{{ t(acceptedDate ? 'admin.dashboard.intervalTotal' : verifiedTotals ? 'admin.dashboard.verifiedTotal' : 'common.total') }} {{ formatNumber(totals?.total_requests) }}</p>
            </div>
            <div class="p-4">
              <p class="stat-label">{{ t('admin.dashboard.users') }}</p>
              <p class="stat-value mt-1">+{{ stats.today_new_users }}</p>
              <p class="stat-trend">{{ t('common.total') }} {{ formatNumber(stats.total_users) }}</p>
            </div>
          </div>
        </section>

        <!-- 读数册：用量与性能 -->
        <section class="panel">
          <div class="panel-header flex-wrap gap-2">
            <h2 class="text-sm font-semibold text-ink">{{ t('admin.dashboard.todayTokens') }} · {{ t('admin.dashboard.performance') }}</h2>
          </div>
          <div class="grid grid-cols-1 divide-rule sm:grid-cols-2 sm:divide-x lg:grid-cols-4">
            <div class="border-b border-rule p-4 lg:border-b-0">
              <p class="stat-label">{{ t('admin.dashboard.todayTokens') }}</p>
              <p class="stat-value mt-1">{{ formatTokens(usageAvailable('today') ? stats.today_tokens : null) }}</p>
              <p v-if="usageAvailable('today')" class="stat-trend">
                <span class="text-success-600 dark:text-success-400" :title="t('admin.dashboard.actual')">
                  {{ formatUsageCost(stats.today_actual_cost) }}
                </span>
                <span class="text-ink-faint">/</span>
                <span class="text-warning-600 dark:text-warning-400" :title="t('admin.dashboard.accountCost')">
                  {{ formatUsageCost(stats.today_account_cost, true) }}
                </span>
                <span class="text-ink-faint">/</span>
                <span class="text-ink-faint" :title="t('admin.dashboard.standard')">
                  {{ formatUsageCost(stats.today_cost) }}
                </span>
              </p>
              <p v-else class="stat-trend text-warning-700 dark:text-warning-300">{{ t('admin.dashboard.unavailable') }}</p>
            </div>
            <div class="border-b border-rule p-4 lg:border-b-0">
              <p class="stat-label">{{ t(acceptedDate ? 'admin.dashboard.intervalTokens' : verifiedTotals ? 'admin.dashboard.verifiedTokens' : 'admin.dashboard.totalTokens') }}</p>
              <p data-testid="total-tokens" class="stat-value mt-1">{{ formatTokens(totals?.total_tokens) }}</p>
              <p v-if="totals" class="stat-trend">
                <span class="text-success-600 dark:text-success-400" :title="t('admin.dashboard.actual')">
                  {{ formatUsageCost(totals.total_actual_cost) }}
                </span>
                <span class="text-ink-faint">/</span>
                <span class="text-warning-600 dark:text-warning-400" :title="t('admin.dashboard.accountCost')">
                  {{ formatUsageCost(totals.total_account_cost, true) }}
                </span>
                <span class="text-ink-faint">/</span>
                <span class="text-ink-faint" :title="t('admin.dashboard.standard')">
                  {{ formatUsageCost(totals.total_cost) }}
                </span>
              </p>
              <p v-else class="stat-trend text-warning-700 dark:text-warning-300">{{ t('admin.dashboard.unavailable') }}</p>
            </div>
            <div class="border-b border-rule p-4 lg:border-b-0">
              <p class="stat-label">
                {{ t('admin.dashboard.performance') }}
                <span class="font-normal">· {{ t('admin.dashboard.performanceWindow') }}</span>
              </p>
              <p class="stat-value mt-1">{{ formatTokens(usageAvailable('performance') ? stats.rpm : null) }}<span class="ml-1 font-read text-[11px] text-ink-faint">RPM</span></p>
              <p class="stat-trend">{{ formatTokens(usageAvailable('performance') ? stats.tpm : null) }} TPM</p>
            </div>
            <div class="p-4">
              <p class="stat-label">{{ t(acceptedDate ? 'admin.dashboard.intervalAvgResponse' : verifiedTotals ? 'admin.dashboard.verifiedAvgResponse' : 'admin.dashboard.avgResponse') }}</p>
              <p class="stat-value mt-1">{{ formatDuration(totals?.average_duration_ms) }}</p>
              <p class="stat-trend">
                {{ (usageAvailable('today') ? stats.active_users : null) ?? t('admin.dashboard.unavailable') }} {{ t('admin.dashboard.activeUsers') }}
              </p>
            </div>
          </div>
        </section>

        <!-- 图表 -->
        <section class="panel">
          <div class="panel-header flex-wrap gap-2">
            <h2 class="text-sm font-semibold text-ink">{{ t('admin.dashboard.timeRange') }}</h2>
            <div class="flex min-w-0 flex-wrap items-center gap-2">
              <span v-if="chartRange.start_time && chartRange.end_time" data-testid="rolling-window"
                class="font-read text-xs text-ink-soft">
                {{ formatInstant(chartRange.start_time) }} → {{ formatInstant(chartRange.end_time) }}
              </span>
              <DateRangePicker
                v-model:start-date="startDate"
                v-model:end-date="endDate"
                :applied-preset="appliedPreset"
                @change="onDateRangeChange"
              />
              <div class="flex gap-2">
                <Select
                  v-model="granularity"
                  class="w-28"
                  :aria-label="t('admin.dashboard.granularity')"
                  :options="granularityOptions"
                  @change="loadChartData"
                />
                <button @click="loadDashboardStats" :disabled="chartsLoading" class="btn btn-secondary">
                  {{ t('common.refresh') }}
                </button>
              </div>
            </div>
          </div>

          <p v-if="snapshotFailed && !chartsLoading" role="alert" class="px-4 py-3 text-sm text-ink-soft">
            {{ t('admin.dashboard.failedToLoad') }}
          </p>
          <div v-else class="grid grid-cols-1 gap-4 border-t border-rule p-4 sm:p-5 xl:grid-cols-2">
            <UsageStatsIncompleteNotice v-if="modelsUnavailable && !chartsLoading" />
            <ModelDistributionChart
              v-else
              :key="`${rankingAvailable}-${chartRange.start_time ?? startDate}-${chartRange.end_time ?? endDate}`"
              :model-stats="modelStats"
              :enable-ranking-view="rankingAvailable"
              :ranking-items="rankingItems"
              :ranking-total-actual-cost="rankingTotalActualCost"
              :ranking-total-requests="rankingTotalRequests"
              :ranking-total-tokens="rankingTotalTokens"
              :loading="chartsLoading"
              :ranking-loading="rankingLoading"
              :ranking-error="rankingError"
              :filters="chartRange"
              @ranking-click="goToUserUsage"
            />
            <UsageStatsIncompleteNotice v-if="trendUnavailable && !chartsLoading" data-testid="charts-unavailable" />
            <TokenUsageTrend v-else :trend-data="trendData" :loading="chartsLoading" />
          </div>
        </section>

        <!-- 用户用量趋势 -->
        <section class="panel">
          <div class="panel-header flex-wrap gap-2">
            <h2 class="text-sm font-semibold text-ink">
              {{ t('admin.dashboard.recentUsage') }}<span class="ml-1 font-read text-[11px] text-ink-faint">Top 12</span>
            </h2>
            <div class="flex gap-1" role="group" :aria-label="t('admin.dashboard.recentUsage')">
              <button v-for="metric in (['tokens', 'actual_cost'] as const)" :key="metric" type="button"
                class="btn btn-sm"
                :class="userTrendMetric === metric ? 'btn-secondary text-ink' : 'btn-ghost'"
                :aria-pressed="userTrendMetric === metric" @click="setUserTrendMetric(metric)">
                {{ t(metric === 'tokens' ? 'admin.dashboard.tokens' : 'admin.dashboard.actualSpending') }}
              </button>
            </div>
          </div>
          <div class="h-64 border-t border-rule p-4">
            <div v-if="chartsLoading || userTrendLoading" class="flex h-full items-center justify-center">
              <LoadingSpinner size="md" />
            </div>
            <div v-else-if="userTrendIncomplete || (trendUnavailable && modelsUnavailable)" class="flex h-full items-center justify-center text-sm text-warning-700 dark:text-warning-300">
              {{ t('admin.dashboard.chartsUnavailable') }}
            </div>
            <div v-else-if="userTrendFailed" role="alert" class="flex h-full items-center justify-center text-sm text-ink-soft">
              {{ t('admin.dashboard.failedToLoad') }}
            </div>
            <Line v-else-if="userTrendChartData" :data="userTrendChartData" :options="lineOptions" />
            <div v-else class="flex h-full items-center justify-center text-sm text-ink-soft">
              {{ t('admin.dashboard.noDataAvailable') }}
            </div>
          </div>
        </section>
      </template>
      <div v-else role="alert" class="panel flex flex-wrap items-center justify-between gap-3 p-5">
        {{ t('admin.dashboard.failedToLoad') }}
        <button type="button" class="btn btn-secondary" @click="loadDashboardStats">{{ t('common.refresh') }}</button>
      </div>
    </div>
  </AppLayout>
</template>


<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { formatCustomerCredit } from '@/utils/billingCredits'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { useAppStore } from '@/stores/app'

const { t } = useI18n()
import { adminAPI } from '@/api/admin'
import type { DashboardRange } from '@/api/admin/dashboard'
import type {
  DashboardStats,
  TrendDataPoint,
  ModelStat,
  UserUsageTrendPoint,
  UserSpendingRankingItem
} from '@/types'
import AppLayout from '@/components/layout/AppLayout.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import DateRangePicker from '@/components/common/DateRangePicker.vue'
import Select from '@/components/common/Select.vue'
import ModelDistributionChart from '@/components/charts/ModelDistributionChart.vue'
import TokenUsageTrend from '@/components/charts/TokenUsageTrend.vue'
import UsageStatsIncompleteNotice from '@/components/common/UsageStatsIncompleteNotice.vue'
import { isUsageStatsIncomplete } from '@/utils/usageStatsAvailability'
import { withAlpha } from '@/styles/chartPalette'
import { useChartTheme } from '@/features/chart-theme/useChartTheme'

import {
  Chart as ChartJS,
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Tooltip,
  Legend,
  Filler
} from 'chart.js'
import { Line } from 'vue-chartjs'

// Register Chart.js components
ChartJS.register(
  CategoryScale,
  LinearScale,
  PointElement,
  LineElement,
  Tooltip,
  Legend,
  Filler
)

const appStore = useAppStore()
const router = useRouter()
const stats = ref<DashboardStats | null>(null)
const loading = ref(true)
const chartsLoading = ref(false)
const snapshotFailed = ref(false)
const trendUnavailable = ref(false)
const modelsUnavailable = ref(false)
const userTrendIncomplete = ref(false)
const userTrendFailed = ref(false)
const hasPartialUsage = computed(() => trendUnavailable.value || modelsUnavailable.value || userTrendIncomplete.value
  || Object.values(stats.value?.usage_availability ?? {}).some(available => !available))
const usageAvailable = (section: 'total' | 'today' | 'performance') => stats.value?.usage_availability?.[section] !== false
const verifiedTotals = computed(() => usageAvailable('total') ? undefined : stats.value?.verified_totals)
const acceptedDate = computed(() => verifiedTotals.value?.accepted_date)
const totals = computed(() => usageAvailable('total') ? stats.value : verifiedTotals.value)
// Calendar rankings rely on snapshot coverage.
const rankingAvailable = computed(() => !snapshotFailed.value && !trendUnavailable.value && !modelsUnavailable.value)
const userTrendLoading = ref(false)
const rankingLoading = ref(false)
const rankingError = ref(false)

// Chart data
const trendData = ref<TrendDataPoint[]>([])
const modelStats = ref<ModelStat[]>([])
const userTrend = ref<UserUsageTrendPoint[]>([])
const userTrendMetric = ref<'tokens' | 'actual_cost'>('tokens')
const rankingItems = ref<UserSpendingRankingItem[]>([])
const rankingTotalActualCost = ref(0)
const rankingTotalRequests = ref(0)
const rankingTotalTokens = ref(0)
let chartLoadSeq = 0
let usersTrendLoadSeq = 0
let rankingLoadSeq = 0
const rankingLimit = 12

// Helper function to format date in local timezone
const formatLocalDate = (date: Date): string => {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`
}

const formatInstant = (instant: string) => {
  const date = new Date(instant)
  return `${formatLocalDate(date)} ${date.toTimeString().split(' (')[0]}`
}

const granularity = ref<'day' | 'hour'>('hour')
const appliedPreset = ref<string | null>('last24Hours')
const startDate = ref('')
const endDate = ref('')
const chartRange = ref<DashboardRange>({})

// Granularity options for Select component
const granularityOptions = computed(() => [
  { value: 'day', label: t('admin.dashboard.day') },
  { value: 'hour', label: t('admin.dashboard.hour') }
])

// 图表配色：序列与网格/轴色一律来自 chartPalette，主题切换时自动重取
const { palette } = useChartTheme()

// Line chart options (for user trend chart)
const lineOptions = computed(() => ({
  responsive: true,
  maintainAspectRatio: false,
  interaction: {
    intersect: false,
    mode: 'index' as const
  },
  plugins: {
    legend: {
      position: 'top' as const,
      labels: {
        color: palette.value.axis,
        usePointStyle: true,
        pointStyle: 'circle',
        padding: 15,
        font: {
          size: 11
        }
      }
    },
    tooltip: {
      itemSort: (a: any, b: any) => {
        const aValue = typeof a?.raw === 'number' ? a.raw : Number(a?.parsed?.y ?? 0)
        const bValue = typeof b?.raw === 'number' ? b.raw : Number(b?.parsed?.y ?? 0)
        return bValue - aValue
      },
      callbacks: {
        label: (context: any) => {
          return `${context.dataset.label}: ${formatUserTrendValue(Number(context.raw))}`
        }
      }
    }
  },
  scales: {
    x: {
      grid: {
        color: palette.value.grid
      },
      ticks: {
        color: palette.value.axis,
        font: {
          size: 10
        }
      }
    },
    y: {
      grid: {
        color: palette.value.grid
      },
      ticks: {
        color: palette.value.axis,
        font: {
          size: 10
        },
        callback: (value: string | number) => formatUserTrendValue(Number(value))
      }
    }
  }
}))

// User trend chart data
const userTrendChartData = computed(() => {
  if (!userTrend.value?.length) return null

  const getDisplayName = (point: UserUsageTrendPoint): string => {
    const username = point.username?.trim()
    if (username) {
      return username
    }

    const email = point.email?.trim()
    if (email) {
      return email
    }

    return t('admin.redeem.userPrefix', { id: point.user_id })
  }

  // Group by user_id to avoid merging different users with the same display name
  const userGroups = new Map<number, { name: string; data: Map<string, number> }>()
  const allDates = new Set<string>()

  userTrend.value.forEach((point) => {
    allDates.add(point.date)
    const key = point.user_id
    if (!userGroups.has(key)) {
      userGroups.set(key, { name: getDisplayName(point), data: new Map() })
    }
    userGroups.get(key)!.data.set(point.date, userTrendMetric.value === 'tokens' ? point.tokens : point.actual_cost)
  })

  // The server orders buckets by instant. Repeated local hours do not sort lexically.
  const sortedDates = Array.from(allDates)
  // 序列色只有 palette 一个来源；超过 6 条时按顺序循环，保证第 1 条永远是信号色
  const colors = palette.value.series

  const datasets = Array.from(userGroups.values()).map((group, idx) => {
    const color = colors[idx % colors.length]
    return {
      label: group.name,
      data: sortedDates.map((date) => group.data.get(date) || 0),
      borderColor: color,
      backgroundColor: withAlpha(color, 0.12),
      borderWidth: 1.5,
      fill: false,
      tension: 0.3
    }
  })

  return {
    labels: sortedDates,
    datasets
  }
})

// Format helpers
const formatUserTrendValue = (value: number): string =>
  userTrendMetric.value === 'tokens' ? formatTokens(value) : `$${formatCost(value, true)}`

const formatTokens = (value: number | null | undefined): string => {
  if (value == null) return t('admin.dashboard.unavailable')
  if (value >= 1_000_000_000) {
    return `${(value / 1_000_000_000).toFixed(2)}B`
  } else if (value >= 1_000_000) {
    return `${(value / 1_000_000).toFixed(2)}M`
  } else if (value >= 1_000) {
    return `${(value / 1_000).toFixed(2)}K`
  }
  return value.toLocaleString()
}

const toFiniteNumber = (value: unknown): number => {
  const numberValue = Number(value)
  return Number.isFinite(numberValue) ? numberValue : 0
}

const formatNumber = (value: number | null | undefined): string => {
  if (value == null) return t('admin.dashboard.unavailable')
  return value.toLocaleString()
}

// Credit helpers parse numeric strings; abbreviated amounts are for USD labels only.
const formatCost = (value: number, compactUSD = false): string => {
  const safeValue = toFiniteNumber(value)
  if (compactUSD && safeValue >= 1000) {
    return (safeValue / 1000).toFixed(2) + 'K'
  } else if (safeValue >= 1) {
    return safeValue.toFixed(2)
  } else if (safeValue >= 0.01) {
    return safeValue.toFixed(3)
  }
  return safeValue.toFixed(4)
}

const formatUsageCost = (value: number | null | undefined, usd = false): string => {
  if (value == null) return t('admin.dashboard.unavailable')
  return usd ? `$${formatCost(value, true)}` : formatCustomerCredit(formatCost(value))
}

const formatDuration = (ms: number | null | undefined): string => {
  if (ms == null) return t('admin.dashboard.unavailable')
  if (ms >= 1000) {
    return `${(ms / 1000).toFixed(2)}s`
  }
  return `${Math.round(ms)}ms`
}

const goToUserUsage = (item: UserSpendingRankingItem) => {
  void router.push({
    path: '/admin/usage',
    query: {
      user_id: String(item.user_id),
      start_date: startDate.value,
      end_date: endDate.value
    }
  })
}

// Date range change handler
const onDateRangeChange = (range: {
  startDate: string
  endDate: string
  preset: string | null
}) => {
  appliedPreset.value = range.preset
  // Auto-select granularity based on date range
  const start = new Date(range.startDate)
  const end = new Date(range.endDate)
  const daysDiff = Math.ceil((end.getTime() - start.getTime()) / (1000 * 60 * 60 * 24))

  // If range is 1 day, use hourly granularity
  if (range.preset === 'last24Hours' || daysDiff <= 1) {
    granularity.value = 'hour'
  } else {
    granularity.value = 'day'
  }

  loadChartData()
}

// Load data
const loadDashboardSnapshot = async (includeStats: boolean) => {
  // Freeze one interval for the snapshot, subsequent metric switches and drill-downs.
  if (appliedPreset.value === 'last24Hours' || appliedPreset.value === '7days') {
    const hours = appliedPreset.value === '7days' ? 168 : 24
    const end = new Date()
    const start = new Date(end.getTime() - hours * 60 * 60 * 1000)
    startDate.value = formatLocalDate(start)
    endDate.value = formatLocalDate(new Date(end.getTime() - 1))
    chartRange.value = { start_time: start.toISOString(), end_time: end.toISOString() }
  } else {
    chartRange.value = { start_date: startDate.value, end_date: endDate.value }
  }
  const currentSeq = ++chartLoadSeq
  usersTrendLoadSeq++
  rankingLoadSeq++
  userTrend.value = []
  userTrendLoading.value = false
  userTrendIncomplete.value = false
  userTrendFailed.value = false
  rankingItems.value = []
  rankingLoading.value = true
  if (includeStats && !stats.value) {
    loading.value = true
  }
  chartsLoading.value = true
  try {
    const response = await adminAPI.dashboard.getSnapshotV2({
      ...chartRange.value,
      granularity: granularity.value,
      include_stats: includeStats,
      include_trend: true,
      include_model_stats: true,
      include_group_stats: false,
      include_users_trend: false
    })
    if (currentSeq !== chartLoadSeq) return false
    if (includeStats && response.stats) {
      stats.value = response.stats
    }
    snapshotFailed.value = false
    trendUnavailable.value = response.unavailable_sections?.includes('trend') ?? false
    modelsUnavailable.value = response.unavailable_sections?.includes('models') ?? false
    trendData.value = response.trend || []
    modelStats.value = response.models || []
  } catch (error) {
    if (currentSeq !== chartLoadSeq) return false
    snapshotFailed.value = true
    trendUnavailable.value = false
    modelsUnavailable.value = false
    if (stats.value) appStore.showError(t('admin.dashboard.failedToLoad'))
    console.error('Error loading dashboard snapshot:', error)
  } finally {
    if (currentSeq === chartLoadSeq) {
      loading.value = false
      chartsLoading.value = false
      rankingLoading.value = false
    }
  }
  return true
}

const setUserTrendMetric = (metric: 'tokens' | 'actual_cost') => {
  if (userTrendMetric.value === metric) return
  userTrendMetric.value = metric
  userTrend.value = []
  if (!chartsLoading.value) loadUsersTrend()
}

const loadUsersTrend = async () => {
  if (trendUnavailable.value && modelsUnavailable.value) return
  const currentSeq = ++usersTrendLoadSeq
  userTrendLoading.value = true
  userTrendIncomplete.value = false
  userTrendFailed.value = false
  try {
    const response = await adminAPI.dashboard.getUserUsageTrend({
      ...chartRange.value,
      granularity: granularity.value,
      limit: 12,
      metric: userTrendMetric.value
    })
    if (currentSeq !== usersTrendLoadSeq) return
    userTrend.value = response.trend || []
  } catch (error) {
    if (currentSeq !== usersTrendLoadSeq) return
    userTrend.value = []
    userTrendIncomplete.value = isUsageStatsIncomplete(error)
    userTrendFailed.value = !userTrendIncomplete.value
    if (userTrendFailed.value) console.error('Error loading users trend:', error)
  } finally {
    if (currentSeq === usersTrendLoadSeq) {
      userTrendLoading.value = false
    }
  }
}

const loadUserSpendingRanking = async () => {
  if (!rankingAvailable.value) return
  const currentSeq = ++rankingLoadSeq
  rankingLoading.value = true
  rankingError.value = false
  try {
    const response = await adminAPI.dashboard.getUserSpendingRanking({
      ...chartRange.value,
      limit: rankingLimit
    })
    if (currentSeq !== rankingLoadSeq) return
    rankingItems.value = response.ranking || []
    rankingTotalActualCost.value = response.total_actual_cost || 0
    rankingTotalRequests.value = response.total_requests || 0
    rankingTotalTokens.value = response.total_tokens || 0
  } catch (error) {
    if (currentSeq !== rankingLoadSeq) return
    console.error('Error loading user spending ranking:', error)
    rankingItems.value = []
    rankingTotalActualCost.value = 0
    rankingTotalRequests.value = 0
    rankingTotalTokens.value = 0
    rankingError.value = true
  } finally {
    if (currentSeq === rankingLoadSeq) {
      rankingLoading.value = false
    }
  }
}

const loadDashboardStats = async () => {
  if (!await loadDashboardSnapshot(true) || !stats.value) return
  await Promise.all([loadUsersTrend(), loadUserSpendingRanking()])
}

const loadChartData = async () => {
  if (!await loadDashboardSnapshot(false)) return
  await Promise.all([loadUsersTrend(), loadUserSpendingRanking()])
}

onMounted(loadDashboardStats)
</script>
