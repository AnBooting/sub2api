<template>
  <div
    class="relative flex min-h-screen flex-col bg-gray-50 text-gray-900 dark:bg-dark-950 dark:text-on-signal"
    :data-testid="compact ? 'compact-home' : undefined"
  >
    <ClassicBackdrop v-if="!compact" home />
    <header
      class="relative z-20 px-4 py-4 sm:px-6"
      :class="{ 'border-b border-gray-200 dark:border-dark-800': compact }"
    >
      <nav
        class="mx-auto flex flex-wrap items-center justify-between gap-2"
        :class="compact ? 'max-w-5xl' : 'max-w-6xl'"
      >
        <div class="flex min-w-0 flex-1 items-center gap-3">
          <img
            :src="siteLogo || '/logo.svg'"
            :alt="compact ? '' : siteName"
            class="shrink-0 object-contain"
            :class="compact ? 'h-9 w-9 rounded-lg' : 'h-10 w-10 rounded-xl shadow-md'"
          />
          <span v-if="compact" class="min-w-0 truncate font-semibold">{{ siteName }}</span>
        </div>
        <div
          class="order-last flex w-full flex-wrap items-center justify-between gap-1 text-gray-500 sm:order-none sm:w-auto sm:gap-3 dark:text-dark-400"
        >
          <ScenePicker />
          <LocaleSwitcher />
          <a
            v-if="docUrl"
            :href="docUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="nav-action"
            :aria-label="t('home.viewDocs')"
            :title="t('home.viewDocs')"
          >
            <Icon name="book" size="md" />
          </a>
          <router-link
            v-if="showModelPlaza"
            to="/model-plaza"
            class="nav-action"
            :aria-label="t('nav.modelPlaza')"
            :title="t('nav.modelPlaza')"
          >
            <Icon name="grid" size="md" />
            <span class="hidden sm:inline">{{ t('nav.modelPlaza') }}</span>
          </router-link>
          <button
            type="button"
            class="nav-action"
            :aria-label="t(isDarkTheme ? 'home.switchToLight' : 'home.switchToDark')"
            :title="t(isDarkTheme ? 'home.switchToLight' : 'home.switchToDark')"
            @click="toggleTheme"
          >
            <Icon :name="isDarkTheme ? 'sun' : 'moon'" size="md" />
          </button>
        </div>
        <router-link
          :to="dashboard || '/login'"
          class="inline-flex items-center gap-1.5 bg-gray-900 font-medium text-on-signal transition-colors hover:bg-gray-800"
          :class="
            compact
              ? 'min-h-10 rounded-lg px-4 py-2 text-sm dark:bg-on-signal dark:text-gray-900'
              : [
                  'min-h-10 rounded-full py-1 text-xs sm:min-h-0 dark:bg-gray-800 dark:hover:bg-gray-700',
                  dashboard ? 'pl-1 pr-2.5' : 'px-3',
                ]
          "
        >
          <span
            v-if="dashboard && !compact"
            class="flex h-5 w-5 items-center justify-center rounded-full bg-gradient-to-br from-primary-400 to-primary-600 text-[10px] font-semibold"
            >{{ userInitial }}</span
          >
          {{ t(dashboard ? 'home.dashboard' : 'home.login') }}
          <Icon v-if="dashboard && !compact" name="arrowRight" size="xs" class="-rotate-45 text-gray-400" />
        </router-link>
      </nav>
    </header>

    <main v-if="compact" class="flex min-w-0 flex-1 items-center justify-center px-4 py-16 sm:px-6">
      <div class="min-w-0 max-w-2xl text-center [overflow-wrap:anywhere]">
        <img
          :src="siteLogo || '/logo.svg'"
          alt=""
          class="mx-auto mb-6 h-20 w-20 rounded-2xl object-contain"
        />
        <h1 class="text-3xl font-bold md:text-4xl">{{ siteName }}</h1>
        <p class="mt-4 whitespace-pre-wrap text-gray-600 dark:text-dark-300">{{ siteSubtitle }}</p>
        <router-link
          :to="dashboard || '/login'"
          class="mt-8 inline-flex min-h-10 items-center justify-center rounded-lg bg-primary-600 px-5 py-2.5 text-sm font-medium text-on-signal hover:bg-primary-700"
        >
          {{ t(dashboard ? 'home.goToDashboard' : 'home.login') }}
        </router-link>
      </div>
    </main>

    <main v-else class="relative z-10 min-w-0 flex-1 px-4 py-10 sm:px-6 sm:py-16">
      <div class="mx-auto max-w-6xl">
        <div class="mb-12 flex flex-col items-center justify-between gap-12 lg:flex-row lg:gap-16">
          <div class="min-w-0 max-w-full flex-1 text-center [overflow-wrap:anywhere] lg:text-left">
            <h1 class="mb-4 text-4xl font-bold md:text-5xl lg:text-6xl">{{ siteName }}</h1>
            <p class="mb-8 text-lg text-gray-600 dark:text-dark-300 md:text-xl">{{ siteSubtitle }}</p>
            <router-link
              :to="dashboard || '/login'"
              class="btn btn-primary px-8 py-3 text-base shadow-lg shadow-primary-500/30"
            >
              {{ t(dashboard ? 'home.goToDashboard' : 'home.getStarted') }}
              <Icon name="arrowRight" size="md" class="ml-2" :stroke-width="2" />
            </router-link>
          </div>
          <div class="terminal-window">
            <!-- Window header -->
            <div class="terminal-header">
              <div class="terminal-buttons">
                <span class="btn-close"></span>
                <span class="btn-minimize"></span>
                <span class="btn-maximize"></span>
              </div>
              <span class="terminal-title">terminal</span>
            </div>
            <!-- Terminal content -->
            <div class="terminal-body">
              <div class="code-line line-1">
                <span class="code-prompt">$</span>
                <span class="code-cmd">curl</span>
                <span class="code-flag">-X POST</span>
                <span class="code-url">/v1/messages</span>
              </div>
              <div class="code-line line-2">
                <span class="code-comment"># Routing to upstream...</span>
              </div>
              <div class="code-line line-3">
                <span class="code-success">200 OK</span>
                <span class="code-response">{ "content": "Hello!" }</span>
              </div>
              <div class="code-line line-4">
                <span class="code-prompt">$</span>
                <span class="cursor"></span>
              </div>
            </div>
          </div>
        </div>

        <div class="mb-12 flex flex-wrap items-center justify-center gap-4 md:gap-6">
          <div
            v-for="tag in tags"
            :key="tag.label"
            class="inline-flex items-center gap-2.5 rounded-full border border-gray-200/50 bg-white/80 px-5 py-2.5 shadow-sm backdrop-blur-sm dark:border-dark-700/50 dark:bg-dark-800/80"
          >
            <Icon :name="tag.icon" size="sm" class="text-primary-500" />
            <span class="text-sm font-medium text-gray-700 dark:text-dark-200">{{ t(tag.label) }}</span>
          </div>
        </div>

        <div class="mb-12 grid gap-6 md:grid-cols-3">
          <div
            v-for="feature in features"
            :key="feature.title"
            class="group rounded-2xl border border-gray-200/50 bg-white/60 p-6 backdrop-blur-sm transition-shadow duration-300 hover:shadow-xl hover:shadow-primary-500/10 dark:border-dark-700/50 dark:bg-dark-800/60"
          >
            <div
              class="mb-4 flex h-12 w-12 items-center justify-center rounded-xl bg-gradient-to-br shadow-lg motion-safe:transition-transform motion-safe:group-hover:scale-110"
              :class="feature.color"
            >
              <Icon :name="feature.icon" size="lg" class="text-on-signal" />
            </div>
            <h3 class="mb-2 text-lg font-semibold">{{ t(feature.title) }}</h3>
            <p class="text-sm leading-relaxed text-gray-600 dark:text-dark-400">
              {{ t(feature.description) }}
            </p>
          </div>
        </div>

        <div class="mb-8 text-center">
          <h2 class="mb-3 text-2xl font-bold">{{ t('home.providers.title') }}</h2>
          <p class="text-sm text-gray-600 dark:text-dark-400">{{ t('home.providers.description') }}</p>
        </div>
        <div class="mb-16 flex flex-wrap items-center justify-center gap-4">
          <div
            v-for="provider in providers"
            :key="provider.name"
            class="flex items-center gap-2 rounded-xl border px-5 py-3 backdrop-blur-sm"
            :class="
              !provider.supported
                ? 'border-gray-200/50 bg-white/40 opacity-60 dark:border-dark-700/50 dark:bg-dark-800/40'
                : 'border-primary-200 bg-white/60 ring-1 ring-primary-500/20 dark:border-primary-800 dark:bg-dark-800/60'
            "
          >
            <span
              class="flex h-8 w-8 items-center justify-center rounded-lg bg-gradient-to-br text-xs font-bold text-on-signal"
              :class="provider.color"
              >{{ provider.initial }}</span
            >
            <span class="text-sm font-medium text-gray-700 dark:text-dark-200">{{ t(provider.name) }}</span>
            <span
              v-if="!provider.supported"
              class="rounded bg-gray-100 px-1.5 py-0.5 text-[10px] font-medium text-gray-500 dark:bg-dark-700 dark:text-dark-400"
              >{{ t('home.providers.soon') }}</span
            >
            <span
              v-else
              class="rounded bg-primary-100 px-1.5 py-0.5 text-[10px] font-medium text-primary-600 dark:bg-primary-900/30 dark:text-primary-400"
              >{{ t('home.providers.supported') }}</span
            >
          </div>
        </div>
      </div>
    </main>

    <footer
      class="relative z-10 border-t px-6 text-center text-sm text-gray-500 dark:text-dark-400"
      :class="
        compact
          ? 'border-gray-200 py-5 dark:border-dark-800'
          : 'border-gray-200/50 py-8 dark:border-dark-800/50'
      "
    >
      <div class="mx-auto flex max-w-6xl flex-col items-center justify-center gap-4 sm:flex-row">
        <p class="min-w-0 [overflow-wrap:anywhere]">
          &copy; {{ currentYear }} {{ siteName
          }}<template v-if="!compact">. {{ t('home.footer.allRightsReserved') }}</template>
        </p>
        <div v-if="!compact" class="flex shrink-0 items-center gap-4">
          <a
            v-if="docUrl"
            :href="docUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="hover:text-gray-700 dark:hover:text-on-signal"
            >{{ t('home.docs') }}</a
          >
          <a
            :href="githubUrl"
            target="_blank"
            rel="noopener noreferrer"
            class="hover:text-gray-700 dark:hover:text-on-signal"
            >GitHub</a
          >
        </div>
      </div>
    </footer>
  </div>
</template>

<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import LocaleSwitcher from '@/components/common/LocaleSwitcher.vue'
import Icon from '@/components/icons/Icon.vue'
import { isDarkTheme, toggleTheme } from '@/composables/useTheme'
import ClassicBackdrop from './ClassicBackdrop.vue'
import ScenePicker from './ScenePicker.vue'

defineProps<{
  compact: boolean
  siteName: string
  siteLogo: string
  siteSubtitle: string
  docUrl: string
  githubUrl: string
  showModelPlaza: boolean
  dashboard?: string
  userInitial?: string
}>()

const { t } = useI18n()
const currentYear = new Date().getFullYear()
const tags = [
  { icon: 'swap', label: 'home.tags.subscriptionToApi' },
  { icon: 'shield', label: 'home.tags.stickySession' },
  { icon: 'chart', label: 'home.tags.realtimeBilling' },
] as const
const features = [
  {
    icon: 'server',
    title: 'home.features.unifiedGateway',
    description: 'home.features.unifiedGatewayDesc',
    color: 'from-[#3b82f6] to-[#2563eb] shadow-[#3b82f6]/30',
  },
  {
    icon: 'users',
    title: 'home.features.multiAccount',
    description: 'home.features.multiAccountDesc',
    color: 'from-primary-500 to-primary-600 shadow-primary-500/30',
  },
  {
    icon: 'creditCard',
    title: 'home.features.balanceQuota',
    description: 'home.features.balanceQuotaDesc',
    color: 'from-[#a855f7] to-[#9333ea] shadow-[#a855f7]/30',
  },
] as const
const providers = [
  { supported: true, name: 'home.providers.claude', initial: 'C', color: 'from-[#fb923c] to-[#f97316]' },
  { supported: true, name: 'home.providers.gpt', initial: 'G', color: 'from-[#22c55e] to-[#16a34a]' },
  { supported: true, name: 'home.providers.gemini', initial: 'G', color: 'from-[#3b82f6] to-[#2563eb]' },
  { supported: true, name: 'home.providers.antigravity', initial: 'A', color: 'from-[#f43f5e] to-[#db2777]' },
  { supported: false, name: 'home.providers.more', initial: '+', color: 'from-gray-500 to-gray-600' },
]
</script>

<style scoped>
.nav-action {
  @apply inline-flex h-10 min-w-10 items-center justify-center gap-1.5 rounded-lg p-2 text-sm transition-colors hover:bg-gray-100 hover:text-gray-700 dark:hover:bg-dark-800 dark:hover:text-on-signal;
}
/* Terminal Window */
.terminal-window {
  width: min(100%, 420px);
  background: linear-gradient(145deg, #1e293b 0%, #0f172a 100%);
  border-radius: 14px;
  box-shadow:
    0 25px 50px -12px rgba(0, 0, 0, 0.4),
    0 0 0 1px rgba(255, 255, 255, 0.1),
    inset 0 1px 0 rgba(255, 255, 255, 0.1);
  overflow: hidden;
  transform: perspective(1000px) rotateX(2deg) rotateY(-2deg);
  transition: transform 0.3s ease;
}

.terminal-window:hover {
  transform: perspective(1000px) rotateX(0deg) rotateY(0deg) translateY(-4px);
}

/* Terminal Header */
.terminal-header {
  display: flex;
  align-items: center;
  padding: 12px 16px;
  background: rgba(30, 41, 59, 0.8);
  border-bottom: 1px solid rgba(255, 255, 255, 0.05);
}

.terminal-buttons {
  display: flex;
  gap: 8px;
}

.terminal-buttons span {
  width: 12px;
  height: 12px;
  border-radius: 50%;
}

.btn-close {
  background: #ef4444;
}
.btn-minimize {
  background: #eab308;
}
.btn-maximize {
  background: #22c55e;
}

.terminal-title {
  flex: 1;
  text-align: center;
  font-size: 12px;
  font-family: ui-monospace, monospace;
  color: #64748b;
  margin-right: 52px;
}

/* Terminal Body */
.terminal-body {
  padding: 20px 24px;
  font-family: ui-monospace, 'Fira Code', monospace;
  font-size: 14px;
  line-height: 2;
}

.code-line {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  opacity: 0;
  animation: line-appear 0.5s ease forwards;
}

.line-1 {
  animation-delay: 0.3s;
}
.line-2 {
  animation-delay: 1s;
}
.line-3 {
  animation-delay: 1.8s;
}
.line-4 {
  animation-delay: 2.5s;
}

@keyframes line-appear {
  from {
    opacity: 0;
    transform: translateY(5px);
  }
  to {
    opacity: 1;
    transform: translateY(0);
  }
}

.code-prompt {
  color: #22c55e;
  font-weight: bold;
}
.code-cmd {
  color: #38bdf8;
}
.code-flag {
  color: #a78bfa;
}
.code-url {
  color: #14b8a6;
}
.code-comment {
  color: #64748b;
  font-style: italic;
}
.code-success {
  color: #22c55e;
  background: rgba(34, 197, 94, 0.15);
  padding: 2px 8px;
  border-radius: 4px;
  font-weight: 600;
}
.code-response {
  color: #fbbf24;
}

/* Blinking Cursor */
.cursor {
  display: inline-block;
  width: 8px;
  height: 16px;
  background: #22c55e;
  animation: blink 1s step-end infinite;
}

@keyframes blink {
  0%,
  50% {
    opacity: 1;
  }
  51%,
  100% {
    opacity: 0;
  }
}

/* Dark mode adjustments */
.dark .terminal-window {
  box-shadow:
    0 25px 50px -12px rgba(0, 0, 0, 0.6),
    0 0 0 1px rgba(20, 184, 166, 0.2),
    0 0 40px rgba(20, 184, 166, 0.1),
    inset 0 1px 0 rgba(255, 255, 255, 0.1);
}

@media (prefers-reduced-motion: reduce) {
  .terminal-window,
  .terminal-window:hover {
    transform: none;
    transition: none;
  }
  .code-line,
  .cursor {
    opacity: 1;
    animation: none;
  }
}
</style>
