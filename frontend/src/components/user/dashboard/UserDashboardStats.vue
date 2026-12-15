<template>
  <div class="usage-cards grid min-w-0 grid-cols-2 gap-3 tabular-nums xl:grid-cols-4">
    <div v-if="!isSimple" class="wallet col-span-2 rounded-2xl p-5 sm:col-span-1">
      <span>{{ t('dashboard.remaining') }}</span>
      <strong>{{ formatCustomerCredit(balance, 2) }}</strong>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <span v-if="frozenBalance" class="text-slate-200">{{ t('common.frozenBalance') }} · {{ formatCustomerCredit(frozenBalance, 4) }}</span>
        <router-link to="/redeem" class="inline-flex items-center gap-2 text-sm hover:underline">{{ t('nav.redeem') }} <span aria-hidden="true">→</span></router-link>
      </div>
    </div>
    <div class="card p-4" :class="{ 'col-span-2': isSimple }">
      <span>{{ t('dashboard.todayCost') }}</span>
      <strong>{{ formatCustomerCredit(stats.today_actual_cost, 4) }}</strong>
      <span>{{ t('dashboard.standard') }} · {{ formatCustomerCredit(stats.today_cost, 4) }}</span>
    </div>
    <div class="card p-4">
      <span>{{ t('dashboard.usedTotal') }}</span>
      <strong>{{ formatCustomerCredit(stats.total_actual_cost, 4) }}</strong>
      <span>{{ t('dashboard.standard') }} · {{ formatCustomerCredit(stats.total_cost, 4) }}</span>
    </div>
    <div class="card p-4" :class="{ 'col-span-2 sm:col-span-1': !isSimple }">
      <span>{{ t('dashboard.apiKeys') }}</span>
      <strong>{{ stats.active_api_keys }} <small>/ {{ stats.total_api_keys }}</small></strong>
      <router-link class="text-sm text-signal hover:underline" to="/keys">{{ t('common.active') }} / {{ t('common.total') }} →</router-link>
    </div>
  </div>
  <section v-if="!isSimple" class="wallet-history card space-y-3 p-4 tabular-nums" aria-labelledby="wallet-history-title">
    <div class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
      <h2 id="wallet-history-title" class="font-semibold">{{ t('dashboard.walletHistory') }}</h2>
      <p class="text-xs text-ink-soft">{{ t('dashboard.walletBasis') }}</p>
    </div>
    <div class="grid gap-3 xl:grid-cols-4">
      <div class="grid gap-2 sm:grid-cols-3 xl:col-span-3" role="group" aria-labelledby="wallet-history-title">
        <button v-for="(period, index) in periods" :key="period.days" type="button"
          class="flex min-w-0 items-center justify-between gap-1 rounded-xl border p-3 text-left hover:bg-paper-inset sm:flex-col sm:items-start"
          :class="index === selectedPeriod ? 'border-signal bg-paper-inset text-signal' : 'border-rule'"
          :aria-pressed="index === selectedPeriod" @click="selectedPeriod = index">
          <span class="shrink-0 text-xs">{{ period.label }}</span>
          <strong class="min-w-0 [overflow-wrap:anywhere]">{{ formatCustomerCredit(period.cost) }}</strong>
        </button>
      </div>
      <div class="flex min-w-0 flex-col justify-center gap-1 text-xs text-ink-soft xl:pl-2" aria-live="polite">
        <span>{{ t('dashboard.walletRemaining') }}</span>
        <strong class="text-lg text-ink">{{ timeRemaining }}</strong>
        <span>{{ t('dashboard.walletDaily', { period: selected.label, cost: formatCustomerCredit(dailySpend) }) }}</span>
      </div>
    </div>
  </section>
  <div class="card grid grid-cols-2 gap-5 p-4 text-xs text-ink-soft tabular-nums xl:grid-cols-4">
    <div>
      {{ t('dashboard.todayRequests') }}
      <b class="my-1 block text-lg text-ink">{{ formatNumber(stats.today_requests) }}</b>
      {{ t('common.total') }} · {{ formatNumber(stats.total_requests) }}
    </div>
    <div>
      {{ t('dashboard.todayTokens') }}
      <b class="my-1 block text-lg text-ink">{{ formatTokens(stats.today_tokens) }}</b>
      {{ t('dashboard.totalTokens') }} · {{ formatTokens(stats.total_tokens) }}
    </div>
    <div>
      {{ t('dashboard.rateWindow') }}
      <b class="my-1 block text-lg text-ink">{{ formatNumber(stats.rpm) }} RPM</b>
      {{ formatTokens(stats.tpm) }} TPM
    </div>
    <div>
      {{ t('dashboard.avgAll') }}
      <b class="my-1 block text-lg text-ink">{{ stats.total_requests ? formatDuration(stats.average_duration_ms) : '—' }}</b>
    </div>
    <div class="col-span-full flex flex-wrap items-center gap-x-6 gap-y-2 border-t border-rule pt-3">
      <span class="font-medium text-ink">{{ t('dashboard.todayTokens') }}</span>
      <span v-for="item in tokenParts" :key="item.key" class="inline-flex items-center gap-2">
        {{ t('dashboard.' + item.key) }} <b class="text-ink">{{ formatTokens(item.value) }}</b>
      </span>
    </div>
  </div>
  <!-- Per-platform breakdown -->
  <div v-if="!isSimple && platformCards.length > 0" class="card p-4">
   <div class="mb-3 flex items-center justify-between">
   <h3 class="text-sm font-semibold text-ink">{{ t('dashboard.platformBreakdown') }}</h3>
   <span class="text-xs text-ink-soft">
   {{ t('dashboard.platformCount', { count: platformCount }) }}
   </span>
   </div>
   <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,15rem),1fr))] gap-3">
   <div
   v-for="item in platformCards"
   :key="item.platform"
   data-testid="platform-card"
   :data-platform="item.platform"
   :class="[ 'border p-3', item.isOther ? 'border-dashed border-rule-strong bg-paper-inset dark:border-dark-500 ' : 'border-rule dark:border-dark-600' ]"
   >
   <div class="flex items-center justify-between">
   <span class="text-sm font-semibold text-ink">
   {{ item.isOther ? t('dashboard.platformOther') : platformLabel(item.platform) }}
   </span>
   <span class="font-mono text-sm text-primary-600 dark:text-primary-400" :title="t('dashboard.actual')">
   {{ formatCustomerCredit(formatCost(item.total_actual_cost)) }}
   </span>
   </div>
   <div class="mt-2 space-y-1 text-xs">
   <div class="flex items-center justify-between">
   <span class="text-ink-soft">{{ t('dashboard.todayCost') }}</span>
   <span class="font-mono text-ink">{{ formatCustomerCredit(formatCost(item.today_actual_cost)) }}</span>
   </div>
   <div class="flex items-center justify-between">
   <span class="text-ink-soft">{{ t('dashboard.requests') }}</span>
   <span class="font-mono text-ink">
   {{ item.total_requests > 0 ? formatNumber(item.total_requests) : '-' }}
   </span>
   </div>
   <div class="flex items-center justify-between">
   <span class="text-ink-soft">{{ t('dashboard.tokens') }}</span>
   <span class="font-mono text-ink">
   {{ item.total_tokens > 0 ? formatTokens(item.total_tokens) : '-' }}
   </span>
   </div>
   </div>

   <!-- Quota 区：仅当 quota 配置存在、非 __other__ 且至少有一个窗口配了 limit 时显示 -->
   <div v-if="hasAnyLimit(item.quota) && !item.isOther" class="mt-3 space-y-2 border-t border-rule pt-2">
   <p class="text-[10px] text-ink-faint">
   {{ t('dashboard.platformQuota.title') }}
   </p>
   <template v-for="w in (['daily', 'weekly', 'monthly'] as const)" :key="w">
   <div v-if="quotaVal(item.quota, `${w}_limit_usd`) != null" class="space-y-0.5">
   <!-- limit=0：完全禁用 -->
   <template v-if="(quotaVal(item.quota, `${w}_limit_usd`) as number) === 0">
   <div class="flex items-center justify-between text-xs">
   <span class="text-ink-soft">{{ t(`dashboard.platformQuota.${w}`) }}</span>
   <span class="font-mono text-danger-500">{{ t('dashboard.platformQuota.disabled') }}</span>
   </div>
   <div class="h-1.5 w-full overflow-hidden rounded-full bg-rule">
   <div class="h-full w-full rounded-full bg-danger-500" />
   </div>
   </template>
   <!-- limit>0：正常用量进度条 -->
   <template v-else>
   <div class="flex items-center justify-between text-xs">
   <span class="text-ink-soft">{{ t(`dashboard.platformQuota.${w}`) }}</span>
   <span class="font-mono text-ink">
   {{ formatCustomerCredit(item.quota![`${w}_usage_usd`], 2) }} / {{ formatCustomerCredit(item.quota![`${w}_limit_usd`], 2) }}
   </span>
   </div>
   <div class="h-1.5 w-full overflow-hidden rounded-full bg-rule">
   <div
   class="h-full rounded-full transition-all"
   :class="quotaBarClass(calcPercent((quotaVal(item.quota, `${w}_usage_usd`) as number) ?? 0, quotaVal(item.quota, `${w}_limit_usd`) as number))"
   :style="{ width: calcPercent((quotaVal(item.quota, `${w}_usage_usd`) as number) ?? 0, quotaVal(item.quota, `${w}_limit_usd`) as number) + '%' }"
   />
   </div>
   <p class="text-xs text-ink-soft">{{ t('dashboard.quotaLeft') }} · {{ formatCustomerCredit(Math.max(0, item.quota![`${w}_limit_usd`]! - item.quota![`${w}_usage_usd`]), 2) }}</p>
   <p v-if="quotaVal(item.quota, `${w}_window_resets_at`)" class="text-[10px] text-ink-faint">
   {{ t('dashboard.platformQuota.resetsAt', { time: formatResetTime(quotaVal(item.quota, `${w}_window_resets_at`) as string) }) }}
   </p>
   </template>
   </div>
   </template>
   </div>
   </div>
   </div>
  </div>
</template>

<script setup lang="ts">
import { formatCustomerCredit } from '@/utils/billingCredits'
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import type { PlatformDashboardStats, UserDashboardStats as UserStatsType } from '@/api/usage'
import type { PlatformQuotaItem } from '@/types'

interface FusedPlatformCard {
  platform: string
  total_actual_cost: number
  today_actual_cost: number
  total_requests: number
  total_tokens: number
  isOther?: boolean
  quota?: PlatformQuotaItem
}

const props = defineProps<{
  stats: UserStatsType
  balance: number
  frozenBalance?: number
  isSimple: boolean
  platformQuotas?: PlatformQuotaItem[] | null
}>()
const { t } = useI18n()
const periods = computed(() => [
  { label: t('dashboard.wallet24h'), days: 1, cost: props.stats.wallet_cost_24h },
  { label: t('dashboard.wallet7d'), days: 7, cost: props.stats.wallet_cost_7d },
  { label: t('dashboard.wallet30d'), days: 30, cost: props.stats.wallet_cost_30d },
])
const selectedPeriod = ref(1)
const selected = computed(() => periods.value[selectedPeriod.value])
const dailySpend = computed(() => selected.value.cost / selected.value.days)
const timeRemaining = computed(() => {
  if (props.balance <= 0) return t('dashboard.walletEmpty')
  if (dailySpend.value <= 0) return t('dashboard.walletNoSpend')
  const days = props.balance / dailySpend.value
  if (days >= 1) return t('dashboard.walletDays', { count: Math.round(days * 10) / 10 })
  if (days * 24 < 1) return t('dashboard.walletUnderHour')
  return t('dashboard.walletHours', { count: Math.round(days * 24 * 10) / 10 })
})
const tokenParts = computed(() => [
  { key: 'input', value: props.stats.today_input_tokens },
  { key: 'output', value: props.stats.today_output_tokens },
  { key: 'cacheReads', value: props.stats.today_cache_read_tokens },
  { key: 'cacheWrites', value: props.stats.today_cache_creation_tokens },
])

const PLATFORM_LABELS: Record<string, string> = {
  anthropic: 'Claude',
  openai: 'OpenAI',
  gemini: 'Gemini',
  antigravity: 'Antigravity',
  grok: 'Grok',
  kimi: 'Kimi',
  zhipu: 'Zhipu GLM',
  deepseek: 'DeepSeek',
  minimax: 'MiniMax',
  typesafe: 'TypeSafe / Jev',
}

const platformLabel = (p: string) => PLATFORM_LABELS[p] ?? p

// 处理"各平台之和 < 总值"的差值：后端按平台聚合时过滤了无法归属平台的行
// （group 与 account 都缺 platform）。这里把差值作为"其他"卡片显式展示，
// 避免 Row 1 总值与 Row 3 平台拆分加总对不上、用户困惑。
const OTHER_THRESHOLD = 0.0001
const platformCards = computed<FusedPlatformCard[]>(() => {
  // 建立 by_platform Map
  const byPlat = new Map<string, PlatformDashboardStats>()
  for (const item of props.stats?.by_platform ?? []) byPlat.set(item.platform, item)

  // 建立 quota Map。三档全空的记录不产生卡片，挂到卡片上也不渲染配额区。
  const byQuota = new Map<string, PlatformQuotaItem>()
  for (const q of props.platformQuotas ?? []) byQuota.set(q.platform, q)

  // 卡片集合 = 有用量的平台 ∪ 至少配置了一档限额的平台。
  // 三档全空的限额记录等价于不限额，不单独产生卡片。
  // 后端 by_platform / quota 接口均不会返回 platform='__other__'，
  // 无需显式排除；__other__ 由下方差值补差逻辑单独追加。
  const platforms = new Set<string>(byPlat.keys())
  for (const [platform, q] of byQuota) {
   if (hasAnyLimit(q)) platforms.add(platform)
  }

  const PLATFORM_ORDER = ['anthropic', 'openai', 'gemini', 'antigravity', 'grok', 'typesafe']
  const cards: FusedPlatformCard[] = []

  for (const p of platforms) {
   const stat = byPlat.get(p)
   cards.push({
   platform: p,
   total_actual_cost: stat?.total_actual_cost ?? 0,
   today_actual_cost: stat?.today_actual_cost ?? 0,
   total_requests: stat?.total_requests ?? 0,
   total_tokens: stat?.total_tokens ?? 0,
   quota: byQuota.get(p),
   })
  }

  // 排序：按 PLATFORM_ORDER，未知平台按名称排序
  cards.sort((a, b) => {
   const ai = PLATFORM_ORDER.indexOf(a.platform)
   const bi = PLATFORM_ORDER.indexOf(b.platform)
   if (ai === -1 && bi === -1) return a.platform.localeCompare(b.platform)
   if (ai === -1) return 1
   if (bi === -1) return -1
   return ai - bi
  })

  // __other__ 补差逻辑：只对 by_platform 有 usage 数据的总和计算
  const total = props.stats?.total_actual_cost ?? 0
  const today = props.stats?.today_actual_cost ?? 0
  const sumTotal = cards.reduce((s, c) => s + c.total_actual_cost, 0)
  const sumToday = cards.reduce((s, c) => s + c.today_actual_cost, 0)
  const diffTotal = Math.max(0, total - sumTotal)
  const diffToday = Math.max(0, today - sumToday)

  if (diffTotal > OTHER_THRESHOLD || diffToday > OTHER_THRESHOLD) {
   cards.push({
   platform: '__other__',
   total_actual_cost: diffTotal,
   today_actual_cost: diffToday,
   total_requests: 0,
   total_tokens: 0,
   isOther: true,
   })
  }

  return cards
})

// 标题右侧的平台计数 = 实际渲染的平台卡片数，不含"其他"差额卡。
const platformCount = computed(() => platformCards.value.filter((c) => !c.isOther).length)

// Quota helpers

type QuotaWindow = 'daily' | 'weekly' | 'monthly'
type QuotaField = `${QuotaWindow}_limit_usd` | `${QuotaWindow}_usage_usd` | `${QuotaWindow}_window_resets_at`

function quotaVal(q: PlatformQuotaItem | undefined, key: QuotaField): PlatformQuotaItem[QuotaField] {
  return q?.[key]
}

function hasAnyLimit(q: PlatformQuotaItem | undefined): boolean {
  if (!q) return false
  return q.daily_limit_usd != null || q.weekly_limit_usd != null || q.monthly_limit_usd != null
}

function calcPercent(usage: number, limit: number): number {
  if (!limit || limit <= 0) return 0
  return Math.min(100, Math.max(0, Math.round((usage / limit) * 100)))
}

function quotaBarClass(p: number): string {
  if (p >= 95) return 'bg-danger-500'
  if (p >= 75) return 'bg-warning-500'
  return 'bg-success-500'
}

function formatResetTime(iso: string | null | undefined): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString(undefined, {
   month: 'numeric',
   day: 'numeric',
   hour: '2-digit',
   minute: '2-digit',
   hour12: false,
  })
}

const formatNumber = (n: number) => n.toLocaleString()
const formatCost = (c: number) => c.toFixed(4)
const formatTokens = (t: number) => {
  if (t >= 1_000_000) return `${(t / 1_000_000).toFixed(1)}M`
  if (t >= 1000) return `${(t / 1000).toFixed(1)}K`
  return t.toString()
}
const formatDuration = (ms: number) => ms >= 1000 ? `${(ms / 1000).toFixed(2)}s` : `${ms.toFixed(0)}ms`
</script>

<style scoped>
.usage-cards > div { min-width: 0; display: flex; flex-direction: column; justify-content: space-between; gap: .55rem; overflow-wrap: anywhere; font-size: .8rem; color: rgb(var(--ink-soft)); border-radius: 1rem; }
.usage-cards strong { color: rgb(var(--ink)); font-size: clamp(1.05rem, 1.65vw, 1.65rem); line-height: 1.25; letter-spacing: -.025em; }
.usage-cards small { font-size: .75em; font-weight: 400; }
.usage-cards .wallet { background: linear-gradient(115deg, #0d182e 30%, #0d182e8c), #000 url('/gateway/orbit.webp') right center / auto 110% no-repeat; }
.usage-cards .wallet, .wallet strong, .wallet a { color: white; }
</style>
