<template>
  <section class="space-y-3 rounded-lg border border-gray-200 p-4 text-sm dark:border-dark-600">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <h3 class="font-semibold">Cyber 安全事件 · 独立设置</h3>
      <router-link v-if="!inCenter" class="text-primary-600" to="/admin/cyber-events">查看事件 →</router-link>
    </div>
    <fieldset v-if="settings" :disabled="saving" class="space-y-3">
      <label class="flex items-center gap-2"><input v-model="settings.enabled" type="checkbox" :disabled="!settings.persistent_key && !settings.enabled" />启用留证与 24 小时 Key 暂停</label>
      <p v-if="!settings.persistent_key" class="text-amber-700">启用前请先配置持久化的 TOTP 加密密钥。</p>
      <p class="text-xs text-ink-soft">覆盖所有分组和模型的上游明确命中。仅暂停触发的 Key，本地重试不续期。关闭后已有暂停仍按原期限结束。不会自动扣款。</p>
      <label class="flex items-center gap-2"><input v-model="settings.cache_turns" type="checkbox" />加密缓存可关联的普通会话轮次（30 分钟）</label>
      <p class="text-xs text-ink-soft">不开启缓存时只保存触发请求自带的上下文。证据留存 30 天，事件及处置记录留存 180 天。启用前请确认已告知用户。</p>
      <h4 class="font-medium">Cyber 用户白名单</h4>
      <OpenAIFastPolicyUserSelector v-model="settings.allowlist" />
      <p class="text-xs text-ink-soft">与通用白名单合并生效。所选用户的所有 Key 只留证，不新增暂停、会话屏蔽或违规计数。仅影响保存后的新事件。</p>
      <button type="button" class="btn btn-primary btn-sm" @click="save">{{ saving ? '保存中…' : '单独保存 Cyber 设置' }}</button>
    </fieldset>
    <p v-if="error" role="alert" class="text-danger-600">{{ error }}</p>
    <p v-else-if="!settings">正在读取设置…</p>
  </section>
</template>
<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { cyberAPI, type CyberSettings } from '@/api/admin/cyberEvents'
import { useAppStore } from '@/stores/app'
import OpenAIFastPolicyUserSelector from './OpenAIFastPolicyUserSelector.vue'

defineProps<{inCenter?: boolean}>()
const settings = ref<CyberSettings>()
const saving = ref(false)
const error = ref('')
const app = useAppStore()
onMounted(async () => {
  try {
    settings.value = await cyberAPI.settings()
  } catch (e) {
    error.value = `读取 Cyber 设置失败：${(e as Error).message}`
  }
})
async function save() {
  if (!settings.value || saving.value) return
  saving.value = true
  error.value = ''
  try {
    settings.value = await cyberAPI.save(settings.value)
    app.showSuccess('Cyber 设置已保存')
  } catch (e) {
    error.value = `保存失败：${(e as Error).message}`
  } finally {
    saving.value = false
  }
}
</script>
