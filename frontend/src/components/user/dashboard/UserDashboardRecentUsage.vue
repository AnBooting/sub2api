<template>
  <section class="card p-4">
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <h2 class="text-base font-semibold">{{ t('dashboard.recentUsage') }}</h2>
      <router-link v-if="showAll" to="/usage" class="inline-flex min-h-11 items-center gap-1 text-sm text-signal hover:underline">
        {{ t('dashboard.viewAllUsage') }}
        <Icon name="arrowRight" size="sm" />
      </router-link>
    </div>
    <div v-if="loading" role="status" :aria-label="t('common.loading')" class="flex justify-center py-12"><LoadingSpinner size="lg" /></div>
    <EmptyState v-else-if="!data.length" :title="t('dashboard.noUsageRecords')" :description="t('dashboard.startUsingApi')" />
    <table v-else class="w-full table-fixed text-left text-sm tabular-nums [overflow-wrap:anywhere]">
      <thead class="text-xs text-ink-soft">
        <tr>
          <th scope="col" class="w-1/3 py-2">{{ t('dashboard.model') }}</th>
          <th scope="col" class="hidden sm:table-cell">{{ t('usage.time') }}</th>
          <th scope="col" class="w-1/4 text-right sm:w-1/6">{{ t('dashboard.tokens') }}</th>
          <th scope="col" class="text-right">{{ t('dashboard.actual') }} / {{ t('dashboard.standard') }}</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="log in data" :key="log.id" class="border-t border-rule hover:bg-paper-inset">
          <td class="py-3 pr-2 font-medium">
            {{ log.model }}
            <span class="block text-xs font-normal text-ink-soft sm:hidden">{{ formatDateTime(log.created_at) }}</span>
          </td>
          <td class="hidden text-ink-soft sm:table-cell">{{ formatDateTime(log.created_at) }}</td>
          <td class="text-right">{{ (log.input_tokens + log.output_tokens + log.cache_creation_tokens + log.cache_read_tokens).toLocaleString() }}</td>
          <td class="text-right">
            <span class="text-success-700 dark:text-success-400" :title="t('dashboard.actual')">{{ formatCustomerCredit(formatCost(log.actual_cost)) }}</span>
            <span class="block text-ink-soft sm:inline" :title="t('dashboard.standard')"><span class="hidden sm:inline"> / </span>{{ formatCustomerCredit(formatCost(log.total_cost)) }}</span>
          </td>
        </tr>
      </tbody>
    </table>
  </section>
</template>

<script setup lang="ts">
import { formatCustomerCredit } from '@/utils/billingCredits'
import { useI18n } from 'vue-i18n'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import Icon from '@/components/icons/Icon.vue'
import { formatDateTime } from '@/utils/format'
import type { UsageLog } from '@/types'

defineProps<{
  showAll: boolean
  data: UsageLog[]
  loading: boolean
}>()
const { t } = useI18n()
const formatCost = (c: number) => c.toFixed(4)
</script>
