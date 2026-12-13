<template>
  <AppLayout portal>
    <div class="gateway-dashboard space-y-4">
      <header>
        <h1>{{ t('portal.usageOverview') }}</h1>
        <p class="mt-1 text-sm text-ink-soft">{{ t('portal.usageSummary') }}</p>
      </header>
      <div v-if="loading" role="status" :aria-label="t('common.loading')" class="flex items-center justify-center py-12">
        <LoadingSpinner />
      </div>
      <template v-else-if="stats">
        <div v-if="quotaFailed" role="status" class="panel flex flex-wrap items-center justify-between gap-3 p-4 text-sm">
          {{ t('portal.quotaFailed') }}
          <button type="button" class="btn btn-secondary" @click="loadPlatformQuotas">{{ t('common.refresh') }}</button>
        </div>
        <UserDashboardStats
          :stats="stats"
          :balance="user?.balance || 0"
          :is-simple="authStore.isSimpleMode"
          :platform-quotas="platformQuotas"
        />
        <div v-if="chartsFailed" role="alert" class="panel flex flex-wrap items-center justify-between gap-3 p-4 text-sm">
          {{ t('portal.chartsFailed') }}
          <button type="button" class="btn btn-secondary" @click="loadCharts">{{ t('common.refresh') }}</button>
        </div>
        <UserDashboardCharts
          class="portal-usage-charts"
          v-model:start-date="startDate"
          v-model:end-date="endDate"
          v-model:granularity="granularity"
          :loading="loadingCharts"
          :trend="trendData"
          :models="modelStats"
          @date-range-change="loadRange"
          @granularity-change="loadCharts"
          @refresh="refreshAll"
        />
        <div v-if="recentFailed" role="alert" class="panel flex flex-wrap items-center justify-between gap-3 p-4 text-sm">
          {{ t('portal.recentFailed') }}
          <button type="button" class="btn btn-secondary" @click="loadRecent">{{ t('common.refresh') }}</button>
        </div>
        <UserDashboardRecentUsage v-else :show-all="!authStore.isSimpleMode" :data="recentUsage" :loading="loadingUsage" />
      </template>
      <div v-else role="alert" class="panel flex flex-wrap items-center justify-between gap-3 p-5">
        {{ t('portal.loadFailed') }}
        <button type="button" class="btn btn-secondary" @click="refreshAll">{{ t('common.refresh') }}</button>
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore } from '@/stores/auth'
import { usageAPI, type UserDashboardStats as UserStatsType } from '@/api/usage'
import AppLayout from '@/components/layout/AppLayout.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import UserDashboardStats from '@/components/user/dashboard/UserDashboardStats.vue'
import UserDashboardCharts from '@/components/user/dashboard/UserDashboardCharts.vue'
import UserDashboardRecentUsage from '@/components/user/dashboard/UserDashboardRecentUsage.vue'
import type { UsageLog, TrendDataPoint, ModelStat, PlatformQuotaItem } from '@/types'
import { getMyPlatformQuotas } from '@/api/user'
import { formatDateLocalInput } from '@/utils/format'

const { t } = useI18n()
const authStore = useAuthStore()
const user = computed(() => authStore.user)
const stats = ref<UserStatsType | null>(null)
const loading = ref(true)
const loadingUsage = ref(false)
const loadingCharts = ref(false)
const chartsFailed = ref(false)
const recentFailed = ref(false)
const quotaFailed = ref(false)
const trendData = ref<TrendDataPoint[]>([])
const modelStats = ref<ModelStat[]>([])
const recentUsage = ref<UsageLog[]>([])
const platformQuotas = ref<PlatformQuotaItem[] | null>(null)

const startDate = ref(formatDateLocalInput(new Date(Date.now() - 6 * 86400000)))
const endDate = ref(formatDateLocalInput(new Date()))
const granularity = ref<'day' | 'hour'>('day')
let chartRequest = 0
let recentRequest = 0

const loadStats = async () => {
  loading.value = true
  try {
    await authStore.refreshUser()
    stats.value = await usageAPI.getDashboardStats()
  } catch (error) {
    stats.value = null
    console.error('Failed to load dashboard stats:', error)
  } finally {
    loading.value = false
  }
}

async function loadCharts() {
  const request = ++chartRequest
  loadingCharts.value = true
  chartsFailed.value = false
  const range = { start_date: startDate.value, end_date: endDate.value }
  try {
    const [trend, models] = await Promise.all([
      usageAPI.getDashboardTrend({ ...range, granularity: granularity.value }),
      usageAPI.getDashboardModels(range)
    ])
    if (request !== chartRequest) return
    trendData.value = trend.trend ?? []
    modelStats.value = models.models ?? []
  } catch {
    if (request !== chartRequest) return
    chartsFailed.value = true
    trendData.value = []
    modelStats.value = []
  } finally {
    if (request === chartRequest) loadingCharts.value = false
  }
}

async function loadRecent() {
  const request = ++recentRequest
  loadingUsage.value = true
  recentFailed.value = false
  try {
    const res = await usageAPI.getByDateRange(startDate.value, endDate.value)
    if (request === recentRequest) recentUsage.value = res.items.slice(0, 5)
  } catch {
    if (request === recentRequest) recentFailed.value = true
  } finally {
    if (request === recentRequest) loadingUsage.value = false
  }
}

async function loadPlatformQuotas() {
  if (authStore.isSimpleMode) return
  quotaFailed.value = false
  try {
    const data = await getMyPlatformQuotas()
    platformQuotas.value = data.platform_quotas ?? []
  } catch {
    platformQuotas.value = null
    quotaFailed.value = true
  }
}

function loadRange() {
  void loadCharts()
  void loadRecent()
}

function refreshAll() {
  void loadStats()
  loadRange()
  void loadPlatformQuotas()
}

onMounted(refreshAll)
</script>

<style scoped>
/* The original chart controls predate the portal and share a single flex row. */
.portal-usage-charts :deep(.card:first-child > .flex > .flex) {
  min-width: 0;
  flex-wrap: wrap;
}
.portal-usage-charts :deep(.card.relative) {
  container-type: inline-size;
}
@container (max-width: 38rem) {
  .portal-usage-charts :deep(.card.relative > .flex-col) {
    flex-direction: column;
  }
  .portal-usage-charts :deep(.card.relative table :is(th, td) + :is(th, td)) {
    padding-left: 0.5rem;
  }
}
</style>
