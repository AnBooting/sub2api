<template>
  <BaseDialog
    :show="show"
    :title="t('nav.allServices')"
    width="wide"
    :show-close-button="false"
    :close-on-click-outside="true"
    @close="close"
  >
    <div class="flex items-center gap-2">
      <input
        v-model="query"
        type="search"
        class="input min-w-0"
        :placeholder="t('nav.searchServices')"
        :aria-label="t('nav.searchServices')"
      />
      <button type="button" class="btn btn-ghost btn-icon shrink-0" :aria-label="t('common.close')" @click="close">
        <Icon name="x" size="md" />
      </button>
    </div>
    <div class="max-h-[60dvh] overflow-y-auto">
      <p v-if="!results.length" role="status" class="py-6 text-sm text-ink-soft">{{ t('nav.noServices') }}</p>
      <section v-for="group in results" :key="group.label" class="mt-4">
        <h4 class="border-b border-rule pb-2 text-sm font-semibold">{{ group.label }}</h4>
        <div class="grid sm:grid-cols-2">
          <router-link
            v-for="item in group.items"
            :key="item.path"
            :to="{ path: item.path, query: item.query }"
            class="flex min-h-11 min-w-0 items-center gap-3 rounded px-2 text-sm hover:bg-paper-inset hover:text-signal focus-visible:-outline-offset-2"
            @click="close"
          >
            <span v-if="item.iconSvg" aria-hidden="true" class="h-5 w-5 shrink-0 [&_svg]:h-full [&_svg]:w-full" v-html="sanitizeSvg(item.iconSvg)" />
            <component :is="item.icon" v-else-if="item.icon" class="h-5 w-5 shrink-0 text-signal" aria-hidden="true" />
            <Icon v-else name="grid" size="md" class="shrink-0 text-signal" />
            <span class="[overflow-wrap:anywhere]">{{ item.label }}</span>
          </router-link>
        </div>
      </section>
    </div>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import { sanitizeSvg } from '@/utils/sanitize'

const props = defineProps<{
  show: boolean
  groups: {
    label: string
    items: {
      path: string
      query?: Record<string, string>
      label: string
      searchAlias?: string
      icon: unknown
      iconSvg?: string
    }[]
  }[]
}>()
const emit = defineEmits<{ close: [] }>()
const { t } = useI18n()
const query = ref('')
const results = computed(() => {
  const term = query.value.trim().toLowerCase()
  return props.groups.map(group => ({
    label: group.label,
    items: group.items.filter(item =>
      item.label.toLowerCase().includes(term) || item.searchAlias?.toLowerCase().includes(term)
    )
  })).filter(group => group.items.length)
})

function close() {
  query.value = ''
  emit('close')
}
</script>
