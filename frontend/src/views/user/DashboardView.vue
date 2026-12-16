<template>
  <AppLayout portal>
    <div class="gateway-dashboard space-y-4">
      <header>
        <h1>{{ t('dashboard.usageOverview') }}</h1>
        <p v-if="!authStore.isSimpleMode" class="mt-1 text-sm text-ink-soft">{{ t('dashboard.usageSummary') }}</p>
      </header>
      <div v-if="loading" class="flex items-center justify-center py-12"><LoadingSpinner /></div>
      <template v-else-if="stats && authStore.user">
        <nav v-if="!authStore.isSimpleMode" class="panel flex flex-wrap items-center gap-4 p-4 text-sm" :aria-label="t('portal.steps')">
          <strong>{{ t('portal.steps') }}</strong>
          <RouterLink v-for="(step,i) in steps" :key="step.path" :to="step.path" class="flex items-center gap-2 font-medium text-signal hover:underline">
            <span class="grid h-6 w-6 place-items-center rounded-full bg-signal/10">{{ step.done ? '✓' : i+1 }}</span>{{ t('portal.'+step.key) }}
          </RouterLink>
          <RouterLink class="ml-auto text-signal" to="/docs">{{ t('portal.guide') }} ↗</RouterLink>
        </nav>
        <UserDashboardStats :stats="stats" :balance="authStore.user.balance" :frozen-balance="authStore.user.frozen_balance" :is-simple="authStore.isSimpleMode" :platform-quotas="platformQuotas" />
        <p v-if="quotaFailed" role="alert" class="text-sm text-danger-600">{{ t('dashboard.quotaFailed') }}</p>
      </template>
      <div v-else role="alert" class="panel flex flex-wrap items-center justify-between gap-3 p-5">
        {{ t('dashboard.loadFailed') }}
        <button type="button" class="btn btn-secondary" @click="refreshAll">{{ t('common.refresh') }}</button>
      </div>
      <UserDashboardCharts
        v-model:startDate="startDate" v-model:endDate="endDate" v-model:granularity="granularity"
        :loading="loadingRange" :failed="rangeFailed" :trend="trend" :models="models" :groups="groups"
        :refreshing="loading" @refresh="refreshAll"
      />
      <UserDashboardRecentUsage v-if="!rangeFailed" :show-all="!authStore.isSimpleMode" :data="recentUsage" :loading="loadingRange" />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { computed, ref, watch, onMounted } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { usageAPI, type UserDashboardStats as UserStatsType } from '@/api/usage'
import AppLayout from '@/components/layout/AppLayout.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import UserDashboardStats from '@/components/user/dashboard/UserDashboardStats.vue'
import UserDashboardCharts from '@/components/user/dashboard/UserDashboardCharts.vue'
import UserDashboardRecentUsage from '@/components/user/dashboard/UserDashboardRecentUsage.vue'
import type { UsageLog, TrendDataPoint, ModelStat, GroupStat, PlatformQuotaItem } from '@/types'
import { getMyPlatformQuotas } from '@/api/user'
import { formatDateLocalInput } from '@/utils/format'

const { t } = useI18n()
const authStore = useAuthStore()
const stats = ref<UserStatsType | null>(null)
const steps = computed(() => [
  {key:'keys', path:'/keys', done:!!stats.value?.active_api_keys},
  {key:'first', path:'/docs?chapter=api', done:!!stats.value?.total_requests},
  {key:'check', path:'/usage', done:!!stats.value?.total_requests && localStorage.getItem('sub2.reviewed.'+authStore.user?.id)==='yes'}
])
const loading = ref(true)
const platformQuotas = ref<PlatformQuotaItem[] | null>(null)
const quotaFailed = ref(false)
const loadingRange = ref(true)
const rangeFailed = ref(false)
const trend = ref<TrendDataPoint[]>([])
const models = ref<ModelStat[]>([])
const groups = ref<GroupStat[]>([])
const recentUsage = ref<UsageLog[]>([])
const today = new Date()
const endDate = ref(formatDateLocalInput(today))
const startDate = ref(formatDateLocalInput(new Date(today.getFullYear(), today.getMonth(), today.getDate() - 6)))
const granularity = ref<'day' | 'hour'>('day')

async function loadOverview() {
  loading.value = true
  const [user, usage, quotas] = await Promise.allSettled([
    authStore.refreshUser(), usageAPI.getDashboardStats(),
    authStore.isSimpleMode ? null : getMyPlatformQuotas()
  ])
  stats.value = user.status === 'fulfilled' && usage.status === 'fulfilled' ? usage.value : null
  quotaFailed.value = quotas.status === 'rejected'
  platformQuotas.value = quotas.status === 'fulfilled' ? quotas.value?.platform_quotas ?? null : null
  loading.value = false
}

let rangeRequest = 0
async function loadRange() {
  const request = ++rangeRequest
  const dates = { start_date: startDate.value, end_date: endDate.value }
  loadingRange.value = true
  rangeFailed.value = false
  try {
    const [snapshot, recent] = await Promise.all([
      usageAPI.getDashboardSnapshotV2({ ...dates, granularity: granularity.value, include_group_stats: true }),
      usageAPI.query({ ...dates, page: 1, page_size: 5 })
    ])
    if (request !== rangeRequest) return
    trend.value = snapshot.trend ?? []
    models.value = snapshot.models ?? []
    groups.value = snapshot.groups ?? []
    recentUsage.value = recent.items
  } catch (error) {
    if (request !== rangeRequest) return
    rangeFailed.value = true
    console.error('Failed to load dashboard range:', error)
  } finally {
    if (request === rangeRequest) loadingRange.value = false
  }
}

function refreshAll() {
  loadOverview()
  loadRange()
}
watch([startDate, endDate, granularity], loadRange)
onMounted(refreshAll)
</script>
