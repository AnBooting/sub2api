<template>
  <!-- 后台内嵌形态:已登录,套完整后台布局 -->
  <AppLayout v-if="isEmbedded">
    <ModelPlazaContent :response="data" :loading="loading" :error="loadFailed" @retry="load" embedded />
  </AppLayout>

  <!-- 独立形态:自带导航条(logo/站名 + 登录/回后台) -->
  <div v-else class="plaza-page min-h-screen bg-paper">
    <PlazaNavBar><ScenePicker /></PlazaNavBar>
    <main class="mx-auto max-w-[1480px] px-4 py-6 sm:px-6 lg:px-10 lg:py-10">
      <div v-if="scene!=='blue'" class="relative mb-5 h-28 overflow-hidden rounded-xl"><HomeScene class="compact"/></div>
      <ModelPlazaContent :response="data" :loading="loading" :error="loadFailed" @retry="load" />
    </main>
  </div>
</template>

<script setup lang="ts">
import HomeScene from '@/components/portal/HomeScene.vue'
import { theme as scene } from '@/composables/useScene'
import ScenePicker from '@/components/portal/ScenePicker.vue'
import { computed, onMounted, ref } from 'vue'
import AppLayout from '@/components/layout/AppLayout.vue'
import PlazaNavBar from '@/components/modelPlaza/PlazaNavBar.vue'
import ModelPlazaContent from '@/components/modelPlaza/ModelPlazaContent.vue'
import { getModelPlaza, type ModelPlazaResponse } from '@/api/modelPlaza'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const appStore = useAppStore()
const authStore = useAuthStore()

const isEmbedded = computed(() => authStore.isAuthenticated)

const data = ref<ModelPlazaResponse | null>(null)
const loading = ref(true)
const loadFailed = ref(false)

onMounted(() => {
  // 独立形态导航条需要站点名/Logo;有 __APP_CONFIG__ 注入时同步命中缓存。
  void appStore.fetchPublicSettings()
  void load()
})

async function load() {
  loading.value = true
  loadFailed.value = false
  try {
    data.value = await getModelPlaza()
  } catch {
    loadFailed.value = true
  } finally {
    loading.value = false
  }
}
</script>

<style scoped>
.plaza-page {
  background: linear-gradient(180deg, rgb(65 132 229 / 7%), transparent 24rem), rgb(var(--paper));
}
</style>
