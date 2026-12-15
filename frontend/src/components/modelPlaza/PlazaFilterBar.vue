<template>
  <aside class="rounded-xl border border-rule bg-surface p-4" :aria-label="t('modelPlaza.filters.title')">
    <div class="flex items-center justify-between gap-2">
      <h2 class="flex items-center gap-2 text-sm font-semibold"><Icon name="filter" size="sm" />{{ t('modelPlaza.filters.title') }}</h2>
      <button type="button" class="flex min-h-8 items-center gap-1 text-xs text-signal disabled:text-ink-faint" :disabled="!active" @click="$emit('reset')">
        <Icon name="refresh" size="xs" />{{ t('modelPlaza.filters.reset') }}
      </button>
    </div>
    <fieldset>
      <legend>{{ t('modelPlaza.filters.platformLabel') }}</legend>
      <div class="options">
        <button
          v-for="p in ['all', ...platforms]" :key="p" type="button"
          :aria-pressed="platform === p" :disabled="p !== 'all' && !enabled(p, groupId, rate)"
          @click="$emit('update:platform', p)"
        >
          <PlatformIcon v-if="p !== 'all'" :platform="p as GroupPlatform" size="sm" />
          {{ p === 'all' ? t('modelPlaza.filters.all') : platformLabel(p) }}
        </button>
      </div>
    </fieldset>
    <fieldset>
      <legend>{{ t('modelPlaza.filters.groupLabel') }}</legend>
      <div class="options">
        <button type="button" :aria-pressed="groupId === 'all'" @click="$emit('update:groupId', 'all')">
          {{ t('modelPlaza.filters.all') }}
        </button>
        <button
          v-for="g in groups" :key="g.id" type="button"
          :aria-pressed="groupId === g.id" :disabled="!enabled(platform, g.id, rate)"
          @click="$emit('update:groupId', g.id)"
        >
          <span>{{ g.name }}</span>
        </button>
      </div>
    </fieldset>
    <fieldset>
      <legend>{{ t('modelPlaza.filters.rateLabel') }}</legend>
      <div class="options">
        <button type="button" :aria-pressed="rate === 'all'" @click="$emit('update:rate', 'all')">
          {{ t('modelPlaza.filters.all') }}
        </button>
        <button
          v-for="r in rates" :key="r" type="button"
          :aria-pressed="rate === r" :disabled="!enabled(platform, groupId, r)" @click="$emit('update:rate', r)"
        >{{ r }}×</button>
      </div>
    </fieldset>
  </aside>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import { platformLabel } from '@/utils/platformColors'
import type { GroupPlatform } from '@/types'

const props = defineProps<{
  /** 数据中出现的平台(去重排序后)。 */
  platforms: string[]
  /** 全量分组(含平台与生效倍率),三个维度的置灰联动由此推导。 */
  groups: Array<{ id: number; name: string; options: Array<{ platform: string; rate: number }> }>
  /** 全量生效倍率去重升序。 */
  rates: number[]
  platform: string
  groupId: number | 'all'
  rate: number | 'all'
  active: boolean
}>()

defineEmits<{
  'update:platform': [value: string]
  'update:groupId': [value: number | 'all']
  'update:rate': [value: number | 'all']
  reset: []
}>()

const { t } = useI18n()

/**
 * 三个维度互为约束(faceted):某选项可点 ⟺ 在「其他两维」当前选择下仍有分组命中。
 * 「全部」永远可点,作为解除本维约束的出口;可点项组合恒有结果,无需选择修正。
 */
function enabled(platform: string, id: number | 'all', rate: number | 'all') {
  return props.groups.some(g => (id === 'all' || id === g.id) &&
    g.options.some(c => (platform === 'all' || c.platform === platform) && (rate === 'all' || c.rate === rate)))
}
</script>

<style scoped>
fieldset {
  @apply mt-4 min-w-0 border-t border-rule;
}
legend {
  @apply float-left mb-2 mt-4 text-xs font-semibold text-ink-soft;
}
.options {
  @apply clear-both flex flex-wrap gap-1.5;
}
.options button {
  @apply inline-flex min-h-9 max-w-full items-center gap-1.5 rounded-lg border border-rule px-2.5 text-left text-xs font-medium text-ink-soft enabled:hover:border-signal disabled:cursor-not-allowed disabled:opacity-40;
  overflow-wrap: anywhere;
}
.options button[aria-pressed='true'] {
  @apply border-signal/30 bg-signal/10 text-signal;
}
</style>
