<template>
  <header class="sticky top-0 z-30 bg-[#0072bf] text-on-signal dark:border-b dark:border-rule dark:bg-surface dark:text-ink">
    <div class="mx-auto flex min-h-[50px] max-w-[1480px] items-center justify-between gap-4 px-4 sm:px-6 lg:px-10">
      <!-- 左:站点 logo + 名称 -->
      <RouterLink to="/home" class="flex min-w-0 items-center gap-2.5" :aria-label="siteName">
        <template v-if="settings">
          <span
            class="flex h-8 w-8 shrink-0 items-center justify-center overflow-hidden rounded-xl bg-surface"
          >
            <img :src="siteLogo || '/logo.svg'" alt="" class="h-full w-full object-contain" />
          </span>
          <span class="truncate text-base font-semibold">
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
        class="nav-action"
      >
        {{ t('modelPlaza.nav.backToDashboard') }}
      </RouterLink>
      <RouterLink
        v-else
        :to="{ path: '/login', query: { redirect: '/model-plaza' } }"
        class="nav-action"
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

<style scoped>
.nav-action {
  @apply shrink-0 rounded-lg border border-current px-3 py-1.5 text-sm font-medium hover:bg-surface/10 dark:hover:bg-paper;
}
a:focus-visible { outline-color: currentColor; }
</style>
