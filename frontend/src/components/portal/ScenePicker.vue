<template>
  <div :class="home ? 'controls' : 'scene-button'">
    <button
      type="button"
      :aria-label="t('portal.theme')"
      :title="t('portal.theme')"
      aria-haspopup="dialog"
      @click="picker?.showModal()"
    >
      ◉ <span v-if="home || expanded">{{ t('portal.theme') }}</span>
    </button>
    <template v-if="home && !isClassic">
      <button
        class="motion-reduce:hidden"
        :aria-label="t(paused ? 'portal.resume' : 'portal.pause')"
        @click="paused = !paused"
      >
        {{ paused ? '▶' : 'Ⅱ' }}
      </button>
      <div v-if="timed" class="clock">
        <output>{{ label }}</output>
        <input
          :value="minutes"
          @input="manual = ($event.target as HTMLInputElement).valueAsNumber"
          type="range"
          min="0"
          max="1439"
          :aria-label="t('portal.preview')"
          :aria-valuetext="label"
        />
        <button :aria-pressed="manual === null" @click="manual = null">{{ t('portal.follow') }}</button>
      </div>
    </template>
  </div>
  <dialog
    ref="picker"
    @keydown.esc.stop
    class="m-auto w-[min(92vw,600px)] rounded-2xl border border-rule bg-surface p-5 text-ink shadow-xl backdrop:bg-black/40"
  >
    <div class="mb-4 flex items-center justify-between">
      <strong>{{ t('portal.theme') }}</strong
      ><button class="btn btn-ghost" :aria-label="t('common.close')" @click="picker?.close()">✕</button>
    </div>
    <div class="grid grid-cols-6 gap-3">
      <template v-for="(cover, key) in covers" :key="key">
        <p v-if="key === 'tide'" class="col-span-6 mt-2 text-sm">{{ t('portal.local') }}</p>
        <button
          :class="key === 'tide' || key === 'lake' ? 'col-span-3' : 'col-span-2'"
          class="rounded-lg border border-rule p-1 text-sm aria-pressed:ring-2 aria-pressed:ring-signal"
          :data-scene="key"
          :aria-pressed="!isClassic && theme === key"
          @click="select(key)"
        >
          <img class="mb-2 aspect-[2] w-full rounded-md object-cover" :src="cover" alt="" loading="lazy" />{{
            t('portal.' + key)
          }}
        </button>
      </template>
    </div>
    <button
      type="button"
      data-interface="classic"
      class="mt-3 flex w-full items-center gap-3 rounded-lg border border-rule p-2 text-sm aria-pressed:ring-2 aria-pressed:ring-signal"
      :aria-pressed="isClassic"
      @click="selectClassic"
    >
      <svg aria-hidden="true" class="h-9 w-16" viewBox="0 0 64 36" fill="none">
        <rect width="64" height="36" rx="4" fill="#f1f5f9" />
        <path d="M2 3h13v30H2zM17 3h45v6H17zM17 11h21v10H17zM40 11h22v10H40zM17 23h45v10H17z" fill="white" />
        <path d="M5 7h6M5 13h8M21 15h7M44 15h8M21 30l9-3 8 2 9-4 10 2" stroke="#0d9488" stroke-width="2" stroke-linecap="round" />
      </svg>
      {{ t('portal.classic') }}
      <span v-if="isClassic" class="ml-auto text-signal" aria-hidden="true">✓</span>
    </button>
    <div v-if="!home && !isClassic" class="mt-4 flex flex-wrap items-center gap-3 text-sm">
      <button
        class="motion-reduce:hidden"
        :aria-label="t(paused ? 'portal.resume' : 'portal.pause')"
        @click="paused = !paused"
      >
        {{ t(paused ? 'portal.resume' : 'portal.pause') }}
      </button>
      <div v-if="timed" class="clock">
        <output>{{ label }}</output>
        <input
          :value="minutes"
          @input="manual = ($event.target as HTMLInputElement).valueAsNumber"
          type="range"
          min="0"
          max="1439"
          :aria-label="t('portal.preview')"
          :aria-valuetext="label"
        />
        <button :aria-pressed="manual === null" @click="manual = null">{{ t('portal.follow') }}</button>
      </div>
    </div>
    <div class="mt-4 flex flex-wrap items-center gap-2 text-sm">
      <strong class="mr-auto">{{ t('portal.appearance') }}</strong>
      <button
        v-for="choice in ['system', 'light', 'dark'] as const"
        :key="choice"
        class="rounded-lg border border-rule px-3 py-2 aria-pressed:bg-signal/10 aria-pressed:text-signal"
        :aria-pressed="appearance === choice"
        @click="setAppearance(choice)"
      >
        {{ t(choice === 'system' ? 'portal.system' : choice === 'light' ? 'nav.lightMode' : 'nav.darkMode') }}
      </button>
    </div>
  </dialog>
</template>
<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { theme, paused, manual, timed, minutes, label, covers, choose } from '@/composables/useScene'
import { isClassic, setClassic } from '@/composables/useInterface'
import { appearance, setAppearance } from '@/composables/useTheme'
const props = defineProps<{ home?: boolean; expanded?: boolean }>()
const { t } = useI18n()
const picker = ref<HTMLDialogElement>()
function selectClassic() {
  picker.value?.close()
  setClassic(true)
}
function select(key: keyof typeof covers) {
  if (!isClassic.value || key !== theme.value) choose(key)
  setClassic(false)
  if (props.home || !timed.value) picker.value?.close()
}
</script>
<style scoped>
.scene-button > button {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 0.5rem;
  min-width: 2.5rem;
  min-height: 2.5rem;
  font-size: 1.2rem;
}
.scene-button span {
  font-size: 0.9rem;
}
.controls,
.clock {
  display: flex;
  align-items: center;
  gap: 0.4rem;
  flex-wrap: wrap;
}
.controls {
  position: absolute;
  bottom: 1rem;
  right: 5%;
  max-width: 90%;
  justify-content: flex-end;
  font-size: 13px;
}
.controls > button,
.clock {
  background: #021d38d9;
  border: 1px solid #ffffff50;
  border-radius: 2rem;
  padding: 0.5rem 0.8rem;
  color: white;
  min-height: 38px;
}
.clock input {
  width: clamp(74px, 11vw, 150px);
  accent-color: #94dbff;
}
.clock button[aria-pressed='true'] {
  color: #80dcff;
}
</style>
