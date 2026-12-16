<template>
  <header class="sticky top-0 z-30 border-b border-rule bg-surface/90 backdrop-blur">
    <div class="mx-auto flex max-w-[1480px] items-center justify-between gap-4 px-4 py-3 sm:px-6 lg:px-10">
      <!-- 左:站点 logo + 名称 -->
      <RouterLink to="/home" class="flex min-w-0 items-center gap-3">
        <template v-if="settings">
          <span
            class="flex h-9 w-9 flex-shrink-0 items-center justify-center overflow-hidden rounded-xl bg-white ring-1 ring-gray-200 dark:bg-dark-800 dark:ring-dark-700"
          >
            <img :src="siteLogo || '/logo.svg'" alt="Logo" class="h-full w-full object-contain" />
          </span>
          <span class="truncate text-base font-semibold text-ink">
            {{ siteName }}
          </span>
        </template>
        <template v-else>
          <span class="skeleton h-9 w-9 flex-shrink-0" aria-hidden="true"></span>
          <span class="skeleton h-5 w-28 rounded" aria-hidden="true"></span>
        </template>
      </RouterLink>

      <div class="ml-auto"><slot /></div>
      <!-- 右:登录 / 回到后台 -->
      <RouterLink
        v-if="isAuthenticated"
        :to="backTarget"
        class="inline-flex flex-shrink-0 items-center justify-center gap-1.5 rounded-lg bg-signal px-4 py-2 text-sm font-semibold text-on-signal transition-colors duration-200 hover:bg-primary-600 dark:text-dark-950 dark:hover:bg-primary-400"
      >
        {{ t('modelPlaza.nav.backToDashboard') }}
      </RouterLink>
      <RouterLink
        v-else
        :to="{ path: '/login', query: { redirect: '/model-plaza' } }"
        class="inline-flex flex-shrink-0 items-center justify-center rounded-lg bg-signal px-4 py-2 text-sm font-semibold text-on-signal transition-colors duration-200 hover:bg-primary-600 dark:text-dark-950 dark:hover:bg-primary-400"
      >
        {{ t('modelPlaza.nav.login') }}
      </RouterLink>
    </div>
  </header>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { sanitizeUrl } from '@/utils/url'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const { t } = useI18n()
const appStore = useAppStore()
const authStore = useAuthStore()

const settings = computed(() => appStore.cachedPublicSettings)
const siteName = computed(() => settings.value?.site_name || 'Sub2API')
const siteLogo = computed(() =>
  sanitizeUrl(settings.value?.site_logo || '', { allowRelative: true, allowDataUrl: true })
)
const isAuthenticated = computed(() => authStore.isAuthenticated)
const backTarget = computed(() => (authStore.isAdmin ? '/admin/dashboard' : '/dashboard'))
</script>
