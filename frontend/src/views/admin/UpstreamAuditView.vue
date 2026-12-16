<template>
  <AppLayout>
    <section class="audit space-y-4 pb-6">
      <div>
        <h1 class="page-title text-xl">{{ t('nav.upstreamAudit') }}</h1>
        <p class="mt-1 text-sm text-ink-faint">{{ tr('description') }}</p>
      </div>
      <form class="panel flex flex-wrap items-center gap-3" @submit.prevent="load(1, false, true)">
        <div class="flex min-w-0 flex-1 basis-60 gap-2">
          <input v-model.trim="query" type="search" class="input min-w-0" :placeholder="tr('search')" :aria-label="tr('search')" />
          <button class="btn btn-secondary" :disabled="busy" :aria-label="t('common.search')"><Icon name="search" /></button>
        </div>
        <label class="flex items-center gap-2">{{ tr('threshold') }}
          <select v-model.number="tolerance" class="input !w-auto">
            <option v-for="value in [1, 5, 10, 20]" :key="value" :value="value">{{ value }}%</option>
          </select>
        </label>
        <label class="flex items-center gap-2"><input v-model="alertsOnly" type="checkbox" />{{ tr('alertsOnly') }}</label>
        <button class="btn btn-primary" type="button" :disabled="busy" @click="load(query === search ? page : 1, false, true)">
          <Icon name="refresh" size="sm" :class="{ 'animate-spin': busy }" />{{ tr('reload') }}
        </button>
      </form>
      <p v-if="updatedAt" class="text-xs text-ink-faint">{{ tr('live', { time: updatedAt, seconds: refreshSeconds }) }}</p>
      <p v-if="error" role="alert" class="panel text-danger-700">{{ error }}</p>
      <p v-else-if="busy && !updatedAt" role="status" class="panel">{{ t('common.loading') }}</p>
      <template v-else>
        <dl class="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
          <div class="panel"><dt>{{ tr('alerts') }}</dt><dd :class="{ 'text-danger-700': summary.alerts }">{{ summary.alerts }}</dd><small>{{ tr('accounts', { count: rows.length }) }}</small></div>
          <div class="panel"><dt>{{ tr('matched') }}</dt><dd>{{ summary.matched }} / {{ summary.samples }}</dd><small>{{ tr('identifiable', { count: summary.identifiable }) }}</small></div>
          <div class="panel"><dt>{{ tr('allExpected') }}</dt><dd>{{ num(summary.estimate) }}</dd><small>{{ tr('estimateHint') }}</small></div>
          <div class="panel"><dt>{{ tr('rateMargin') }}</dt><dd :class="profitColor(summary.rateMargin)">{{ pct(summary.rateMargin) }}</dd><small :class="profitColor(summary.rateProfit)">{{ tr('rateProfit') }} {{ num(summary.rateProfit) }} Credit</small></div>
          <div class="panel"><dt>{{ tr('debits') }}</dt><dd>{{ num(summary.actual) }}</dd><small>{{ summary.matched ? tr('matchedExpected') + ' ' + num(summary.expected) : pendingReason }}</small></div>
          <div class="panel"><dt>{{ tr('profit') }}</dt><dd :class="profitColor(summary.profit)">{{ yuan(summary.profit) }}</dd><small>{{ !summary.matched ? pendingReason : summary.profit === null ? tr('prices') : `${tr('margin')} ${pct(summary.margin)}` }}</small></div>
        </dl>
        <p v-if="summary.estimatedProfit !== null" class="panel pair">{{ tr('estimatedProfit') }} <b :class="profitColor(summary.estimatedProfit)">{{ yuan(summary.estimatedProfit) }}</b></p>
        <div v-if="visible.length" class="cards">
          <article v-for="row in visible" :key="row.account.id" class="panel flex min-w-0 flex-col gap-4" :class="row.state">
            <header class="flex items-center gap-3">
              <span class="avatar">{{ row.account.name.slice(0, 1) }}</span>
              <div class="min-w-0 flex-1">
                <h2 class="truncate text-base font-semibold" :title="row.account.name">{{ row.account.name }}</h2>
                <small>{{ row.account.platform }} · #{{ row.account.id }}</small>
              </div>
              <span class="badge-state">{{ tr(row.state) }}</span>
            </header>
            <div class="grid grid-cols-2 gap-3 rounded-lg bg-paper p-3">
              <div>
                <small>{{ tr('local') }}</small><strong>{{ rate(row.account.rate) }}</strong>
                <small :class="{ 'text-warning-700': row.different }">{{ tr('declared') }} {{ rate(row.account.declared) }}</small>
              </div>
              <div class="border-l border-rule pl-3">
                <small>{{ tr('estimate') }}</small><strong>{{ row.samples.length ? num(row.estimate) : '—' }} <small>Credit</small></strong>
                <small>{{ tr('matched') }} {{ row.matched }} / {{ row.samples.length }}</small>
              </div>
              <div v-if="row.samples.length" class="col-span-2 flex items-center justify-between gap-2 border-t border-rule pt-2">
                <small>{{ tr('history') }} · {{ rate(row.samples[row.samples.length - 1].rate) }} → {{ rate(row.samples[0].rate) }}</small>
                <svg v-if="row.samples.length > 1" width="90" height="24" viewBox="0 0 90 24" aria-hidden="true" class="shrink-0 text-signal">
                  <polyline :points="trend(row.samples)" fill="none" stroke="currentColor" stroke-width="1.7" />
                </svg>
              </div>
            </div>
            <div v-if="row.samples.length" class="pair">
              <span>{{ tr('rateMargin') }}</span><b :class="profitColor(row.rateProfit)">{{ pct(row.rateMargin) }} · {{ num(row.rateProfit) }} Credit</b>
            </div>
            <div v-if="row.estimatedProfit !== null" class="pair">
              <span>{{ tr('estimatedProfit') }}</span><b :class="profitColor(row.estimatedProfit)">{{ yuan(row.estimatedProfit) }}</b>
            </div>
            <div v-if="row.matched" class="space-y-1">
              <div class="pair"><span>{{ tr('actual') }} / {{ tr('expected') }}</span><b>{{ num(row.actual) }} / {{ num(row.expected) }}</b></div>
              <div class="pair"><span>{{ tr('actualRate') }} · {{ tr('deviation') }}</span><b>{{ rate(row.actualRate) }} · {{ pct(row.deviation) }}</b></div>
              <div class="pair"><span>{{ tr('profit') }}</span><b :class="profitColor(row.profit)">{{ yuan(row.profit) }} · {{ pct(row.margin) }}</b></div>
              <p v-if="row.outliers" class="text-danger-700">{{ tr('outliers', { count: row.outliers }) }}</p>
            </div>
            <p v-else-if="!row.samples.length" class="text-ink-faint">{{ tr('noSamples') }}</p>
            <p v-else-if="!row.samples.some(s => s.request_id)" class="text-ink-faint">{{ tr('noId') }}</p>
            <p v-else class="text-ink-faint">{{ tr('awaiting') }}</p>
            <p v-if="row.different" class="text-warning-700">{{ tr('mismatch') }}</p>
            <p v-if="row.unmatched" class="text-warning-700">{{ tr('unmatched', { count: row.unmatched }) }}</p>
            <footer class="mt-auto flex flex-wrap items-center gap-2 border-t border-rule pt-3">
              <span v-for="group in row.account.groups" :key="group" class="chip">{{ group }}</span>
              <button class="ml-auto inline-flex items-center gap-1 font-semibold text-signal" @click="open(row.account)">{{ tr('details') }} <Icon name="chevronRight" size="sm" /></button>
            </footer>
          </article>
        </div>
        <p v-else class="panel text-center text-ink-faint">{{ tr('empty') }}</p>
        <nav v-if="pages > 1 || page > 1" class="flex items-center justify-center gap-4">
          <button class="btn btn-secondary" :disabled="page === 1" @click="load(page - 1)">{{ tr('prev') }}</button>
          {{ tr('page', { page, pages }) }}
          <button class="btn btn-secondary" :disabled="page >= pages" @click="load(page + 1)">{{ tr('next') }}</button>
        </nav>
        <p class="text-xs leading-5 text-ink-faint">{{ tr('current') }} {{ tr('rules') }}</p>
      </template>
    </section>
    <BaseDialog :show="!!selected" width="extra-wide" :title="`${selected?.account.name} · ${tr('details')}`" @close="!saving && (selectedId = null)">
      <form v-if="selected" id="audit-bill" class="space-y-4 text-sm" @submit.prevent="applyBill">
        <div class="grid gap-4 md:grid-cols-3">
          <div class="space-y-2 md:col-span-2">
            <label for="bill" class="font-semibold">{{ tr('bill') }}</label>
            <p class="text-xs leading-5 text-ink-faint">{{ tr('billHint') }}</p>
            <textarea id="bill" v-model="draft" class="input font-mono" rows="3" :placeholder="'req-001\t0.023\nreq-002\t0.041'" @input="invalid = ''"></textarea>
            <p v-if="invalid" class="text-danger-700" role="alert">{{ invalid }}</p>
          </div>
          <div class="space-y-3">
            <p class="text-xs text-ink-faint">{{ tr('saveHint') }}</p>
            <label class="block">{{ tr('buy') }}<input v-model="buy" class="input mt-1" type="number" min="0" step="any" :placeholder="tr('optional')" /></label>
            <label class="block">{{ tr('sell') }}<input v-model="sell" class="input mt-1" type="number" min="0" step="any" :placeholder="tr('optional')" /></label>
          </div>
        </div>
        <p v-if="selected.unmatched" class="text-warning-700">{{ tr('unmatched', { count: selected.unmatched }) }}</p>
        <p v-if="!selected.samples.length">{{ tr('noSamples') }}</p>
        <div v-else class="overflow-x-auto">
          <table class="w-full text-right text-xs tabular-nums">
            <thead><tr><th v-for="key in ['request', 'model', 'base', 'rate', 'expected', 'actual', 'saleRate', 'sales', 'rateMargin', 'grossProfit']" :key="key">{{ tr(key) }}</th></tr></thead>
            <tbody>
              <tr v-for="(s, index) in selected.samples" :key="index" :class="{ 'text-danger-700 bg-danger-50': s.outlier }">
                <td><div class="max-w-60 break-all font-mono">{{ s.request_id || '—' }}</div><small>{{ new Date(s.at).toLocaleString(locale) }}</small></td>
                <td>{{ s.model }}<small class="block">{{ s.group }}</small></td>
                <td>{{ num(s.base) }}</td><td>{{ rate(s.rate) }}</td><td>{{ num(s.cost) }}</td><td>{{ s.outlier ? '▲ ' : '' }}{{ num(s.debit) }}</td>
                <td>{{ rate(s.sale_rate) }}</td><td>{{ num(s.charged) }}</td>
                <td class="whitespace-nowrap" :class="profitColor(s.rateProfit)">
                  {{ pct(s.rateMargin) }}<span class="block">{{ num(s.rateProfit) }} Credit</span>
                </td>
                <td class="whitespace-nowrap" :class="profitColor(s.grossProfit)">
                  {{ yuan(s.grossProfit) }}
                  <small v-if="s.grossProfit !== null" class="block">{{ tr(s.debit === undefined ? 'estimated' : 'matchedBill') }}</small>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </form>
      <template #footer>
        <button class="btn btn-ghost mr-auto" @click="draft = ''; invalid = ''">{{ tr('clear') }}</button>
        <button class="btn btn-secondary" :disabled="saving" @click="selectedId = null">{{ t('common.cancel') }}</button>
        <button :disabled="saving" form="audit-bill" class="btn btn-primary">{{ tr('apply') }}</button>
      </template>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useIntervalFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import AppLayout from '@/components/layout/AppLayout.vue'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { apiClient } from '@/api/client'
import type { PaginatedResponse } from '@/types'
import { extractApiErrorMessage } from '@/utils/apiError'
import { auditAccount, parseBill, summarizeAudit, type AuditAccount } from '@/utils/upstreamAudit'

const { t, locale } = useI18n()
const tr = (key: string, args = {}) => t(`admin.upstreamAudit.${key}`, args)
const accounts = ref<AuditAccount[]>([])
const busy = ref(false), error = ref(''), search = ref(''), query = ref('')
const page = ref(1), pages = ref(1), alertsOnly = ref(false), tolerance = ref(5)
const bills = ref(new Map<number, { text: string; amounts: Map<string, number> }>())
const saving = ref(false)
const rows = computed(() => accounts.value.map(account => {
  const bill = bills.value.get(account.id)
  return auditAccount(account, bill?.amounts ?? new Map(), tolerance.value, account.purchase_price ?? undefined, account.sale_price ?? undefined)
}))
const summary = computed(() => summarizeAudit(rows.value))
const pendingReason = computed(() => tr(!summary.value.samples ? 'noSamples' : summary.value.identifiable ? 'awaiting' : 'missingId'))
const visible = computed(() => alertsOnly.value ? rows.value.filter(row => row.different || row.outliers) : rows.value)
const selectedId = ref<number | null>(null)
const selected = computed(() => rows.value.find(row => row.account.id === selectedId.value))
const draft = ref(''), invalid = ref(''), buy = ref<number | ''>(''), sell = ref<number | ''>('')

const updatedAt = ref('')
const refreshSeconds = 5
async function load(target: number, automatic = false, submitSearch = false) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  if (submitSearch) search.value = query.value
  try {
    const { data } = await apiClient.get<PaginatedResponse<AuditAccount>>('/admin/usage/upstream-audit', {
      params: { page: target, search: search.value }
    })
    if (automatic && selectedId.value !== null) return
    updatedAt.value = new Date().toLocaleTimeString(locale.value)
    accounts.value = data.items
    page.value = data.page
    pages.value = data.pages
  } catch (err) {
    error.value = extractApiErrorMessage(err, tr('loadError'))
  } finally {
    busy.value = false
  }
}
onMounted(() => load(1))
useIntervalFn(() => {
  if (!document.hidden && selectedId.value === null) void load(page.value, true)
}, refreshSeconds * 1000)

function open(account: AuditAccount) {
  const bill = bills.value.get(account.id)
  selectedId.value = account.id
  draft.value = bill?.text ?? ''
  buy.value = account.purchase_price ?? ''
  sell.value = account.sale_price ?? ''
  invalid.value = ''
}

async function applyBill() {
  const account = selected.value!.account
  let amounts: Map<string, number>
  try {
    amounts = parseBill(draft.value)
  } catch (err) {
    if (!(err instanceof SyntaxError)) throw err
    invalid.value = tr('invalid', { line: err.message })
    return
  }
  const purchase = buy.value === '' ? null : buy.value
  const sale = sell.value === '' ? null : sell.value
  const changes: Partial<Pick<AuditAccount, 'purchase_price' | 'sale_price'>> = {}
  if (purchase !== account.purchase_price) changes.purchase_price = purchase
  if (sale !== account.sale_price) changes.sale_price = sale
  const text = draft.value
  if (Object.keys(changes).length) {
    saving.value = true
    try {
      await apiClient.put(`/admin/usage/upstream-audit/${account.id}/prices`, changes)
      account.purchase_price = purchase
      for (const item of accounts.value) item.sale_price = sale
    } catch (err) {
      invalid.value = extractApiErrorMessage(err, tr('saveError'))
      return
    } finally {
      saving.value = false
    }
  }
  bills.value.set(account.id, { text, amounts })
  selectedId.value = null
}

const numeric = new Intl.NumberFormat('en', { maximumSignificantDigits: 7 })
const num = (value?: number | null) => value == null ? '—' : numeric.format(value)
const rate = (value: number | null) => value === null ? '—' : `×${num(value)}`
const yuan = (value: number | null) => value === null ? '—' : `¥${num(value)}`
const pct = (value: number | null) => value === null ? '—' : `${value.toFixed(1)}%`
const profitColor = (value: number | null) => value == null || value === 0 ? '' : value < 0 ? 'text-danger-700' : 'text-success-700'
function trend(samples: AuditAccount['samples']) {
  const rates = samples.map(s => s.rate).reverse()
  const low = Math.min(...rates), span = Math.max(...rates) - low
  return rates.map((v, i) => `${90 * i / (rates.length - 1)},${span ? 22 - (v - low) / span * 20 : 12}`).join(' ')
}
</script>

<style scoped>
.audit { @apply text-sm tabular-nums; }
.panel { @apply rounded-xl border border-rule bg-surface p-4; overflow-wrap: anywhere; }
.cards { display: grid; gap: 1rem; grid-template-columns: repeat(auto-fit, minmax(min(100%, 20rem), 1fr)); }
dt, small { @apply text-xs text-ink-faint; }
dd { @apply my-1 text-xl font-semibold; }
strong { @apply my-1 block text-lg font-semibold; }
.avatar { @apply flex h-10 w-10 shrink-0 items-center justify-center rounded-xl bg-signal/10 text-lg font-semibold text-signal; }
.badge-state, .chip { @apply rounded-md bg-paper px-2 py-1 text-xs font-medium text-ink-soft; }
.anomaly { @apply border-danger-400; }
.different { @apply border-warning-400; }
.anomaly .badge-state { @apply bg-danger-50 text-danger-700; }
.different .badge-state { @apply bg-warning-50 text-warning-700; }
.verified .badge-state { @apply bg-success-50 text-success-700; }
.pair { @apply flex flex-wrap justify-between gap-1 text-xs text-ink-soft; }
th, td { @apply border-b border-rule px-2 py-2; }
th { @apply whitespace-nowrap text-ink-faint; }
th:nth-child(-n+2), td:nth-child(-n+2) { @apply text-left; }
</style>
