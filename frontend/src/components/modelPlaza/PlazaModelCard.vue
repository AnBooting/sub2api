<template>
  <article class="relative flex min-h-[204px] min-w-0 flex-col rounded-xl border border-rule bg-surface p-3.5 hover:border-signal/50">
    <div class="flex items-start gap-2.5">
      <span class="platform" :style="{ color: accent }" aria-hidden="true">
        <PlatformIcon :platform="model.platform as GroupPlatform" size="lg" />
      </span>
      <div class="min-w-0 flex-1">
        <h3 class="text-sm font-semibold text-ink">{{ model.name }}</h3>
        <p class="mt-0.5 text-xs text-ink-faint">{{ platformLabel(model.platform) }}</p>
      </div>
      <button
        type="button"
        class="relative z-10 -mr-2 -mt-2 flex h-9 w-9 shrink-0 items-center justify-center rounded-lg text-ink-faint hover:bg-paper-inset hover:text-signal"
        :aria-label="t('modelPlaza.copy', { name: model.name })" :title="t('modelPlaza.copy', { name: model.name })"
        @click="copyToClipboard(model.name)"
      >
        <Icon :name="copied ? 'check' : 'copy'" size="sm" aria-hidden="true" />
      </button>
    </div>
    <div class="mb-2.5 mt-4 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-ink-soft">
      <span class="rounded-md bg-signal/10 px-2 py-1 font-medium text-signal">{{ pricingLabel }}</span>
      <span v-if="tiers.length">· {{ tierLabel(tiers[0]) }}</span>
      <span v-if="model.time_pricing?.periods.length || hasPeakRate(group)">· {{ t('modelPlaza.standard') }}</span>
    </div>
    <dl v-if="hasTokenPrices && prices" class="grid grid-cols-3 gap-2">
      <div v-for="field in priceFields" :key="field.label">
        <dt>{{ t(field.label) }}</dt>
        <dd>{{ formatPaidPrice(model, prices[field.key], rate, PER_MILLION) }}</dd>
      </div>
    </dl>
    <p v-else-if="requestPrice != null" class="text-sm font-semibold tabular-nums">
      {{ formatPaidPrice(model, requestPrice, rate, 1) }}
      <span class="text-xs font-normal text-ink-faint">{{ t(requestUnit(model).unit) }}</span>
    </p>
    <div class="mt-auto pt-4">
      <div class="flex items-center justify-between gap-2 border-t border-rule pt-2.5 text-xs">
        <div class="min-w-0 text-ink-soft">
          <p class="[overflow-wrap:anywhere]">{{ group.name }} <span class="ml-1 font-medium text-ink">{{ rate }}×</span></p>
          <p v-if="groups.length > 1" class="mt-1 text-ink-faint">{{ t('modelPlaza.moreGroups', { count: groups.length - 1 }) }}</p>
        </div>
        <button
          type="button"
          class="flex min-h-8 shrink-0 items-center gap-1 font-semibold text-signal after:absolute after:inset-0 after:rounded-xl"
          :aria-label="[t('modelPlaza.details'), model.name, platformLabel(model.platform)].join(' · ')"
          aria-haspopup="dialog"
          @click="$emit('details')"
        >
          {{ t('modelPlaza.details') }}<Icon name="chevronRight" size="xs" aria-hidden="true" />
        </button>
      </div>
    </div>
  </article>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ModelPlazaGroup } from '@/api/modelPlaza'
import type { GroupPlatform } from '@/types'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Icon from '@/components/icons/Icon.vue'
import { useClipboard } from '@/composables/useClipboard'
import { platformAccentColor, platformLabel } from '@/utils/platformColors'
import { hasPeakRate } from '@/utils/peak-rate'
import { BILLING_MODE_TOKEN } from '@/constants/channel'
import {
  hasOpenAIWriteTiers,
  formatPaidPrice, independentRate, mediaRates, PER_MILLION, requestIntervals, requestUnit, tierLabel, tokenIntervals
} from './pricing'

const props = defineProps<{ groups: ModelPlazaGroup[] }>()
defineEmits<{ details: [] }>()
const { t } = useI18n()
const { copied, copyToClipboard } = useClipboard()
// 预览取同一个分组的整套标准时段价格，不拼接不同分组的最低单价。
const group = computed(() => props.groups[0])
const model = computed(() => group.value.models[0])
const accent = computed(() => platformAccentColor(model.value.platform))
const rate = computed(() =>
  independentRate(model.value, mediaRates(group.value)) ?? group.value.user_rate_multiplier ?? group.value.rate_multiplier
)
const token = computed(() => model.value.pricing?.billing_mode === BILLING_MODE_TOKEN)
const tiers = computed(() => token.value ? tokenIntervals(model.value) : requestIntervals(model.value))
const prices = computed(() => tiers.value[0] ?? model.value.pricing)
const requestPrice = computed(() => token.value ? null : prices.value?.per_request_price)
const cacheField = computed(() => {
  const price = prices.value
  if (price?.cache_read_price == null) {
    if (price?.cache_write_price != null) {
      const label = hasOpenAIWriteTiers(model.value, price) ? 'modelPlaza.cacheWrite30m' : 'modelPlaza.cacheWrite'
      return { label, key: 'cache_write_price' } as const
    }
    if (price?.cache_write_12h_price != null) {
      return { label: 'availableChannels.pricing.cacheWrite12hPrice', key: 'cache_write_12h_price' } as const
    }
    if (price?.cache_write_1h_price != null) return { label: 'modelPlaza.cacheWriteHour', key: 'cache_write_1h_price' } as const
  }
  return { label: 'modelPlaza.cached', key: 'cache_read_price' } as const
})
const priceFields = computed(() => [
  { label: 'modelPlaza.table.input', key: 'input_price' },
  { label: 'modelPlaza.table.output', key: 'output_price' },
  cacheField.value
] as const)
const hasTokenPrices = computed(() => token.value && priceFields.value.some(field => prices.value?.[field.key] != null))
const pricingLabel = computed(() => {
  if (hasTokenPrices.value) return t('modelPlaza.tokenUnit')
  if (requestPrice.value == null) return t('modelPlaza.detail.noPricing')
  return t(requestUnit(model.value).label)
})
</script>

<style scoped>
article { overflow-wrap: anywhere; }
.platform {
  @apply flex h-9 w-9 shrink-0 items-center justify-center rounded-xl;
  background-color: color-mix(in srgb, currentColor 10%, transparent);
}
dt { @apply text-xs text-ink-faint; }
dd { @apply mt-1 text-sm font-semibold tabular-nums [overflow-wrap:anywhere]; }
</style>
