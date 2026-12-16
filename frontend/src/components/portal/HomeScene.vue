<template>
  <div class="scene" :class="[theme, { paused }]" aria-hidden="true">
    <div v-if="timed" class="frames" :key="theme">
      <img
        v-for="n in 5"
        :key="n"
        :src="'/gateway/' + theme + (n - 1) + '.webp'"
        alt=""
        :style="{
          opacity: n - 1 === frame.a ? 1 : n - 1 === frame.b ? frame.mix : 0,
          zIndex: n - 1 === frame.a ? 1 : 2
        }"
      />
      <div v-if="theme === 'tide'" class="sky"><b :style="disc"></b></div>
    </div>
    <div v-else-if="theme === 'signal'" class="garden">
      <i
        v-for="n in 30"
        :key="n"
        :style="{ height: 25 + 20 * Math.sin(n / 4) + n + '%', animationDelay: -n / 6 + 's' }"
      ></i>
    </div>
    <img v-else :src="covers[theme]" alt="" class="panorama" />
  </div>
  <div class="controls">
    <button @click="picker?.showModal()">◉ {{ t('portal.theme') }}</button>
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
  </div>
  <dialog
    ref="picker"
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
          :aria-pressed="theme === key"
          @click="choose(key)"
        >
          <img class="mb-2 aspect-[2] w-full rounded-md object-cover" :src="cover" alt="" loading="lazy" />{{
            t('portal.' + key)
          }}
        </button>
      </template>
    </div>
  </dialog>
</template>
<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
const { t } = useI18n()
const paused = defineModel<boolean>('paused', { required: true })
const covers = {
  blue: '/gateway/hero.webp',
  sunset: '/gateway/sunset.webp',
  signal: '/gateway/orbit.webp',
  tide: '/gateway/slices.webp',
  lake: '/gateway/lake2.webp'
}
type Theme = keyof typeof covers
const stored = localStorage.getItem('sub2.home.scene')
const theme = ref<Theme>(stored && Object.keys(covers).includes(stored) ? (stored as Theme) : 'blue')
const picker = ref<HTMLDialogElement>()
const manual = ref<number | null>(null)
const timed = computed(() => theme.value === 'lake' || theme.value === 'tide')
function choose(key: Theme) {
  theme.value = key
  manual.value = null
  localStorage.setItem('sub2.home.scene', key)
  picker.value?.close()
}
const now = ref(new Date())
let timer: ReturnType<typeof setTimeout>
function tick() {
  now.value = new Date()
  timer = setTimeout(tick, 60000 - (now.value.getTime() % 60000))
}
tick()
onUnmounted(() => clearTimeout(timer))
const minutes = computed(() => manual.value ?? now.value.getHours() * 60 + now.value.getMinutes())
const label = computed(() =>
  [Math.floor(minutes.value / 60), minutes.value % 60].map((n) => String(n).padStart(2, '0')).join(':')
)
const stops = [
  [0, 0],
  [240, 0],
  [390, 1],
  [600, 2],
  [900, 2],
  [1080, 3],
  [1200, 4],
  [1380, 0],
  [1440, 0]
]
const frame = computed(() => {
  const n = stops.findIndex(([at]) => at > minutes.value)
  const [start, a] = stops[n - 1],
    [end, b] = stops[n]
  return { a, b, mix: (minutes.value - start) / (end - start) }
})
const disc = computed(() => {
  const { a, b, mix } = frame.value
  const blend = (v: number[]) => v[a] + (v[b] - v[a]) * mix + '%'
  const colors = ['#bce7ff', '#fffbd0', '#fffffa', '#fff7ab', '#d2eaff']
  return {
    top: blend([25, 45.5, 25.4, 48.5, 33]),
    height: blend([10.4, 15.8, 13.6, 17.6, 11]),
    background: `color-mix(in srgb-linear, ${colors[a]}, ${colors[b]} ${mix * 100}%)`
  }
})
</script>
<style scoped>
.scene,
.frames,
.scene img,
.sky {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  overflow: hidden;
}
.scene {
  background: #022340;
  z-index: -1;
}
.panorama {
  object-fit: cover;
}
.scene:not(.blue)::after {
  content: '';
  position: absolute;
  inset: 0;
  z-index: 4;
  background: linear-gradient(90deg, #011b34ed, #022340a8 39%, transparent 75%);
}
.sky {
  z-index: 3;
  mask: url('/gateway/sky.png') center/100% 100%;
}
.sky b {
  position: absolute;
  left: 74.8%;
  transform: translate(-50%, -50%);
  border-radius: 50%;
  aspect-ratio: 1;
  box-shadow: 0 0 35px #fff7e066;
}
.garden {
  height: 100%;
  margin-left: 44%;
  display: flex;
  align-items: end;
  justify-content: space-around;
  background: radial-gradient(ellipse at bottom, #08668e, transparent 70%);
}
.garden i {
  width: 2px;
  background: linear-gradient(#b2ffff, transparent);
  box-shadow: 0 0 14px #57dfef;
}
.garden i:before {
  content: '';
  display: block;
  width: 10px;
  height: 10px;
  background: #a1fdfb;
  border-radius: 50%;
  transform: translateX(-4px);
  box-shadow: 0 0 12px #7deef8;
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
@media (prefers-reduced-motion: no-preference) {
  .panorama,
  .frames {
    animation: drift 18s ease-in-out infinite alternate;
  }
  .garden i {
    animation: glow 3.5s ease-in-out infinite alternate;
    transform-origin: bottom;
  }
  .paused * {
    animation-play-state: paused;
  }
}
@keyframes drift {
  to {
    transform: scale(1.045);
  }
}
@keyframes glow {
  to {
    transform: scaleY(0.6);
    opacity: 0.4;
  }
}
@media (max-width: 767px) {
  .scene .frames,
  .scene .panorama,
  .garden {
    inset: auto 0 0 auto;
    height: 55%;
    width: 115%;
    mask-image: linear-gradient(transparent, #000 48%);
  }
  .scene.tide .frames {
    width: 165%;
  }
  .garden {
    width: 100%;
    position: absolute;
  }
  .scene:not(.blue)::after {
    background: none;
  }
}
</style>
