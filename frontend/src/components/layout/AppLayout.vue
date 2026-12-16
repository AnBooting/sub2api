<template>
  <div class="min-h-screen text-ink" :class="portal ? 'bg-surface' : 'bg-paper'">
    <AppSidebar v-slot="{ groups, shortcuts }">
      <div
        class="relative min-h-screen transition-[margin] duration-200 ease-cut"
        :class="sidebarCollapsed ? 'lg:ml-[76px]' : 'lg:ml-60'"
      >
        <AppHeader :has-services="groups.length > 0" @search="directoryOpen = true" />
        <main class="px-3 pt-4 pb-dock sm:px-5 sm:pt-5 lg:px-7 lg:py-6" :class="{ 'mx-auto max-w-screen-2xl': portal }">
          <div v-if="scene!=='blue'" class="scene-strip" :class="{wide:portal}">
            <HomeScene class="compact" />
            <span class="relative text-sm font-medium text-white">{{t('portal.'+scene)}}</span>
          </div>
          <nav v-if="portal && shortcuts.length" class="portal-services" :aria-label="t('nav.quickAccess')">
            <h2 class="text-xl font-semibold">{{ t('nav.quickAccess') }}</h2>
            <div class="mt-3 flex flex-wrap">
              <router-link v-for="item in shortcuts" :key="item.path" :to="item.path">
                <component :is="item.icon" class="h-7 w-7" aria-hidden="true" />
                {{ item.label }}
              </router-link>
              <button type="button" aria-haspopup="dialog" @click="directoryOpen = true">
                <Icon name="arrowRight" class="h-7 w-7 text-signal" size="lg" />
                {{ t('nav.allServices') }}
              </button>
            </div>
          </nav>
          <slot />
        </main>
      </div>
      <ServiceDirectory :show="directoryOpen" :groups="groups" @close="directoryOpen = false" />
    </AppSidebar>
  </div>
</template>

<script setup lang="ts">
import HomeScene from '@/components/portal/HomeScene.vue'
import { theme as scene } from '@/composables/useScene'
import '@/styles/onboarding.css'
import { computed, onMounted, ref } from 'vue'
import { useAppStore } from '@/stores'
import { useAuthStore } from '@/stores/auth'
import { useOnboardingTour } from '@/composables/useOnboardingTour'
import { useOnboardingStore } from '@/stores/onboarding'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import ServiceDirectory from './ServiceDirectory.vue'
import AppSidebar from './AppSidebar.vue'
import AppHeader from './AppHeader.vue'

defineProps<{ portal?: boolean }>()
const { t } = useI18n()
const directoryOpen = ref(false)
const appStore = useAppStore()
const authStore = useAuthStore()
const sidebarCollapsed = computed(() => appStore.sidebarCollapsed)
const isAdmin = computed(() => authStore.user?.role === 'admin')

const { replayTour } = useOnboardingTour({
  storageKey: isAdmin.value ? 'admin_guide' : 'user_guide',
  autoStart: true
})

const onboardingStore = useOnboardingStore()

onMounted(() => {
  onboardingStore.setReplayCallback(replayTour)
})

defineExpose({ replayTour })
</script>

<style scoped>
.scene-strip {position:relative;display:flex;align-items:end;isolation:isolate;overflow:hidden;border-radius:1rem;padding:.8rem 1.25rem;margin-bottom:1rem;min-height:4rem;}
.scene-strip.wide {min-height:clamp(7rem,11vw,11rem);padding:1.5rem;}
@media(max-width: 700px){.scene-strip:not(.wide){min-height:2.75rem;padding:.5rem 1rem;margin-bottom:.5rem;}}

.portal-services {
  @apply mb-5 border-b border-rule pb-4;
}
.portal-services :is(a, button) {
  @apply flex w-1/3 justify-start flex-col items-center gap-2 px-1 py-3 text-center text-[0.8125rem] leading-tight hover:bg-paper-inset hover:text-signal;
  @apply sm:w-1/6 md:w-[10%];
}
.portal-services a :deep(svg) { color: rgb(var(--signal)); }
.portal-services a:nth-child(3n+2) :deep(svg) { @apply text-success-600 dark:text-success-400; }
.portal-services a:nth-child(3n) :deep(svg) { @apply text-warning-600 dark:text-warning-400; }
@media (max-width: 767px) {
  .portal-services a:nth-child(n+6) { display: none; }
}
</style>
