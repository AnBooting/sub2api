<template>
  <div class="plaza space-y-[18px] text-ink">
    <header class="mx-auto max-w-[600px] text-center">
      <h1 :class="embedded ? 'sr-only' : 'font-sans text-2xl font-semibold tracking-normal sm:text-3xl'">
        {{ t('modelPlaza.title') }}
      </h1>
      <p v-if="response" class="text-sm text-ink-soft" :class="{ 'mt-2': !embedded }">
        {{ t('modelPlaza.description', { models: totalModels, groups: response.groups.length }) }}
      </p>
      <div
        v-if="response && !loading && !error"
        class="mt-4 flex items-center gap-3 rounded-xl border border-rule-strong bg-surface px-3.5 shadow-sm focus-within:border-signal focus-within:ring-2 focus-within:ring-signal/20"
      >
        <Icon name="search" size="md" class="shrink-0 text-ink-faint" aria-hidden="true" />
        <input
          v-model="searchQuery"
          type="search"
          class="h-[42px] min-w-0 flex-1 border-none bg-transparent text-base outline-none placeholder:text-ink-faint focus:ring-0 sm:text-sm"
          :placeholder="t('modelPlaza.filters.searchPlaceholder')"
          :aria-label="t('modelPlaza.filters.searchPlaceholder')"
        />
      </div>
      <p v-if="!isAuthenticated" class="mt-3 text-xs text-ink-faint">{{ t('modelPlaza.anonymousHint') }}</p>
    </header>

    <!-- 全局价格说明(管理员配置,Markdown) -->
    <div
      v-if="descriptionHtml"
      class="plaza-description panel px-5 py-4 text-sm"
      v-html="descriptionHtml"
    ></div>

    <div v-if="loading" role="status" class="flex min-h-[240px] items-center justify-center">
      <span class="sr-only">{{ t('modelPlaza.loading') }}</span>
      <div class="h-8 w-8 animate-spin rounded-full border-2 border-signal/25 border-t-signal motion-reduce:animate-none"></div>
    </div>
    <div
      v-else-if="error"
      role="alert"
      class="border border-danger-300 bg-danger-50 px-5 py-8 text-center text-sm text-danger-700 dark:border-danger-800 dark:bg-danger-950/60 dark:text-danger-300"
    >
      {{ t('modelPlaza.loadFailed') }}
    </div>
    <div v-else class="catalog grid grid-cols-1 items-start gap-3.5" :class="{ list: listView }">
      <button
        type="button"
        class="filter-toggle flex min-h-11 items-center justify-center gap-2 rounded-lg border border-rule bg-surface text-sm"
        :aria-expanded="filtersOpen"
        :aria-controls="filterId"
        @click="filtersOpen = !filtersOpen"
      >
        <Icon name="filter" size="sm" />{{ t('modelPlaza.filters.title') }}
        <span v-if="filterCount" class="font-semibold text-signal">{{ filterCount }}</span>
        <Icon :name="filtersOpen ? 'chevronUp' : 'chevronDown'" size="sm" />
      </button>
      <PlazaFilterBar
        :id="filterId"
        v-model:platform="selectedPlatform"
        v-model:group-id="selectedGroupId"
        v-model:rate="selectedRate"
        class="filters"
        :class="{ expanded: filtersOpen }"
        :platforms="platforms"
        :groups="groupOptions"
        :rates="rates"
        :active="active"
        @reset="reset"
      />
      <div class="min-w-0 space-y-3.5">
        <div class="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-rule bg-surface px-3.5 py-2">
          <div class="flex flex-wrap items-center gap-3 text-sm">
            <h2 class="font-sans text-sm font-semibold tracking-normal">
              <span role="status">{{ t('modelPlaza.count', { count: cards.length }) }}</span>
            </h2>
            <button v-if="active" type="button" class="text-xs font-medium text-signal" @click="reset">{{ t('modelPlaza.filters.reset') }}</button>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <select
              v-if="!listView"
              v-model="sort"
              class="h-8 rounded-lg border border-rule bg-surface px-2 text-xs text-ink-soft"
              :aria-label="t('modelPlaza.sort')"
            >
              <option value="name">{{ t('modelPlaza.byName') }}</option>
              <option value="groups">{{ t('modelPlaza.byGroups') }}</option>
            </select>
            <div class="flex rounded-lg bg-paper-inset p-0.5">
              <button
                v-for="view in views"
                :key="view.key"
                type="button"
                class="view-button"
                :aria-pressed="view.list === listView"
                :title="t(view.key)"
                :aria-label="t(view.key)"
                @click="listView = view.list"
              >
                <Icon :name="view.icon" size="md" aria-hidden="true" />
              </button>
            </div>
          </div>
        </div>
        <details class="text-xs leading-relaxed text-ink-soft">
          <summary class="w-fit cursor-pointer font-medium">{{ t('modelPlaza.pricingGuide') }}</summary>
          <p class="mt-2" data-testid="model-plaza-source-price-note">{{ t('modelPlaza.sourcePriceNote') }}</p>
        </details>
        <div v-if="listView && filteredGroups.length" class="space-y-4">
          <PlazaGroupSection v-for="group in filteredGroups" :key="group.id" :group="group" />
        </div>
        <div v-else-if="cards.length" class="cards grid gap-3.5">
          <PlazaModelCard
            v-for="card in cards"
            :key="card.key"
            :groups="card.groups"
            @details="selectedKey = card.key"
          />
        </div>
        <div v-else class="rounded-xl border border-dashed border-rule-strong px-5 py-12 text-center text-sm text-ink-soft">
          <p>{{ active ? t('modelPlaza.noSearchResult') : t('modelPlaza.empty') }}</p>
          <button v-if="active" type="button" class="mt-3 text-signal" @click="reset">{{ t('modelPlaza.filters.reset') }}</button>
        </div>
      </div>
    </div>

    <BaseDialog
      :show="!!selected"
      :title="t('modelPlaza.details')"
      width="extra-wide"
      close-on-click-outside
      @close="selectedKey = null"
    >
      <div v-if="selected" class="quote space-y-4">
        <h2 class="font-sans text-base font-semibold tracking-normal text-ink [overflow-wrap:anywhere]">{{ selected.name }}</h2>
        <p class="text-xs leading-relaxed text-ink-soft">{{ t('modelPlaza.sourcePriceNote') }}</p>
        <PlazaGroupSection v-for="group in selected.groups" :key="group.id" :group="group" />
      </div>
    </BaseDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { marked } from 'marked'
import DOMPurify from 'dompurify'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { platformLabel } from '@/utils/platformColors'
import PlazaModelCard from './PlazaModelCard.vue'
import Icon from '@/components/icons/Icon.vue'
import PlazaFilterBar from './PlazaFilterBar.vue'
import PlazaGroupSection from './PlazaGroupSection.vue'
import type { ModelPlazaGroup, ModelPlazaResponse, PlazaModel } from '@/api/modelPlaza'
import { useAuthStore } from '@/stores/auth'

const props = defineProps<{
  response: ModelPlazaResponse | null
  loading: boolean
  error?: boolean
  /** 后台形态中顶栏已显示标题，保留语义化标题供读屏使用。 */
  embedded?: boolean
}>()

const { t } = useI18n()
const authStore = useAuthStore()
const isAuthenticated = computed(() => authStore.isAuthenticated)

const selectedPlatform = ref<string>('all')
const selectedGroupId = ref<number | 'all'>('all')
const selectedRate = ref<number | 'all'>('all')
const searchQuery = ref('')

const filterId = useId()
const filtersOpen = ref(false)
const listView = ref(false)
const sort = ref<'name' | 'groups'>('name')
const views = [
  { key: 'modelPlaza.cards', icon: 'grid', list: false },
  { key: 'modelPlaza.list', icon: 'menu', list: true }
] as const
const filterCount = computed(() => [selectedGroupId.value, selectedPlatform.value, selectedRate.value].filter(v => v !== 'all').length)
const active = computed(() => filterCount.value > 0 || searchQuery.value.trim() !== '')

function reset() {
  selectedPlatform.value = 'all'
  selectedGroupId.value = 'all'
  selectedRate.value = 'all'
  searchQuery.value = ''
}

interface ModelCard {
  key: string
  name: string
  groups: ModelPlazaGroup[]
}
const selectedKey = ref<string | null>(null)

function modelKey(model: PlazaModel) {
  return JSON.stringify([model.platform, model.name])
}

const totalModels = computed(() => new Set(props.response?.groups.flatMap(g => g.models.map(modelKey))).size)

const descriptionHtml = computed(() => {
  const md = props.response?.description?.trim()
  if (!md) return ''
  return DOMPurify.sanitize(marked.parse(md) as string)
})

/** 生效倍率 = 用户专属倍率 ?? 分组默认倍率。 */
function effectiveRate(g: ModelPlazaGroup): number {
  return g.user_rate_multiplier ?? g.rate_multiplier
}

// Composite 既可整体筛选，也可只看其中一个具体请求平台。
const platforms = computed(() =>
  [...new Set(groupOptions.value.flatMap(g => g.platforms))].sort()
)

const groupOptions = computed(() =>
  (props.response?.groups ?? []).map((g) => ({
    id: g.id,
    name: g.name,
    platforms: [...new Set([g.platform, ...g.models.map(model => model.platform)].filter(Boolean))],
    rate: effectiveRate(g)
  }))
)

/** 全量生效倍率;当前组合下不可用的项由 FilterBar 置灰而非隐藏。 */
const rates = computed(() =>
  [...new Set(groupOptions.value.map(g => g.rate))].sort((a, b) => a - b)
)

/** 刷新后重置已不可选的条件，保留其余筛选。 */
watch(groupOptions, (options) => {
  if (!options.some(g => g.id === selectedGroupId.value)) selectedGroupId.value = 'all'
  if (!platforms.value.includes(selectedPlatform.value)) selectedPlatform.value = 'all'
  const list = rates.value
  if (selectedRate.value !== 'all' && !list.includes(selectedRate.value)) {
    selectedRate.value = 'all'
  }
})

const filteredGroups = computed(() => {
  let groups = props.response?.groups ?? []
  if (selectedGroupId.value !== 'all') {
    groups = groups.filter((g) => g.id === selectedGroupId.value)
  }
  if (selectedRate.value !== 'all') {
    groups = groups.filter((g) => effectiveRate(g) === selectedRate.value)
  }
  const q = searchQuery.value.trim().toLowerCase()
  const platform = selectedPlatform.value
  const matches = (value: string) => value.toLowerCase().includes(q)
  if (q || platform !== 'all') {
    groups = groups
      .map(g => {
        const showGroup = platform === 'all' || platform === g.platform
        const groupHit = !q || matches(g.name) || matches(g.platform) || matches(platformLabel(g.platform))
        const models = g.models.filter(m =>
          (showGroup || platform === m.platform) &&
          (groupHit || matches(m.name) || matches(m.platform) || matches(platformLabel(m.platform)))
        )
        return { ...g, models }
      })
      .filter(g => g.models.length > 0)
  }
  // 专属倍率会改变生效值,不能只依赖后端按默认倍率的排序。
  return [...groups].sort(
    (a, b) => effectiveRate(a) - effectiveRate(b) || a.name.localeCompare(b.name)
  )
})

// 一个分组只保留当前模型，详情和列表复用同一套报价组件。
const cards = computed(() => {
  const index = new Map<string, ModelCard>()
  for (const group of filteredGroups.value) {
    for (const model of group.models) {
      const key = modelKey(model)
      const card: ModelCard = index.get(key) ?? { key, name: model.name, groups: [] }
      card.groups.push({ ...group, models: [model] })
      index.set(key, card)
    }
  }
  return [...index.values()].sort((a, b) => {
    if (sort.value === 'groups' && a.groups.length !== b.groups.length) return b.groups.length - a.groups.length
    return a.name.localeCompare(b.name)
  })
})

// 只保留键，授权范围或响应刷新时不能继续显示旧报价。
const selected = computed(() => {
  if (props.loading || props.error || !selectedKey.value) return null
  return cards.value.find(card => card.key === selectedKey.value) ?? null
})
watch(selected, card => {
  if (!card) selectedKey.value = null
})
</script>

<style scoped>
.plaza { container-type: inline-size; }
/* 独立页和挂载在 body 的报价层不依赖门户布局注入，暗色仍沿用站点令牌。 */
:root:not(.dark) .plaza,
:root:not(.dark) .quote {
  --paper-inset: 237 241 246;
  --surface: 255 255 255;
  --ink: 32 39 49;
  --ink-soft: 66 80 99;
  --ink-faint: 93 106 125;
  --rule: 224 230 238;
  --rule-strong: 200 209 221;
  --signal: var(--portal-blue, 0 105 180);
}
.cards { grid-template-columns: repeat(auto-fill, minmax(min(100%, 244px), 1fr)); }
.view-button { @apply flex h-8 w-9 items-center justify-center rounded-md text-ink-soft hover:text-signal; }
.view-button[aria-pressed='true'] { @apply bg-surface text-signal shadow-sm; }
.filters:not(.expanded) { display: none; }
@container (min-width: 780px) {
  .catalog:not(.list) { grid-template-columns: 217px minmax(0, 1fr); }
  .catalog:not(.list) .filter-toggle { display: none; }
  .catalog:not(.list) .filters {
    display: block;
    position: sticky;
    top: 4rem;
    max-height: calc(100dvh - 5rem);
    overflow-y: auto;
  }
}
@container (min-width: 1160px) {
  .catalog.list { grid-template-columns: 217px minmax(0, 1fr); }
  .list .filter-toggle { display: none; }
  .list .filters { display: block; }
}

.plaza-description {
  line-height: 1.7;
  overflow-wrap: anywhere;
}

.plaza-description :deep(h1),
.plaza-description :deep(h2),
.plaza-description :deep(h3) {
  @apply mb-2 mt-3 font-semibold text-gray-900 first:mt-0 dark:text-on-signal;
}

.plaza-description :deep(p) {
  @apply mb-2 text-gray-700 last:mb-0 dark:text-dark-200;
}

.plaza-description :deep(a) {
  @apply text-primary-600 underline underline-offset-4 hover:text-primary-700 dark:text-primary-300;
}

.plaza-description :deep(ul) {
  @apply mb-2 list-disc pl-5;
}

.plaza-description :deep(ol) {
  @apply mb-2 list-decimal pl-5;
}

.plaza-description :deep(li) {
  @apply mb-0.5 text-gray-700 dark:text-dark-200;
}

.plaza-description :deep(code) {
  @apply rounded bg-gray-100 px-1.5 py-0.5 font-mono text-xs dark:bg-dark-800;
}

.plaza-description :deep(blockquote) {
  @apply my-2 border-l-4 border-gray-300 pl-3 text-gray-600 dark:border-dark-600 dark:text-dark-300;
}
</style>
