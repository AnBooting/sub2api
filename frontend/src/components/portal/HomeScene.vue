<template>
  <div class="scene" :class="[theme, { paused }]" aria-hidden="true">
    <div v-if="timed" class="frames" :key="theme">
      <img
        v-for="n in frames"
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
</template>
<script setup lang="ts">
import { computed } from 'vue'
import { theme, paused, timed, frame, covers } from '@/composables/useScene'
const frames = computed(() =>
  frame.value.a === frame.value.b ? [frame.value.a + 1] : [frame.value.a + 1, frame.value.b + 1]
)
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
.scene.compact {
  z-index: 0;
  pointer-events: none;
}
.scene.compact img {
  object-fit: cover;
  object-position: center 55%;
}
.scene.compact::after {
  background: linear-gradient(90deg, #021c32ed, #021c3299 48%, #021c3240);
}
@media (max-width: 767px) {
  .scene:not(.compact) .frames,
  .scene:not(.compact) .panorama,
  .garden {
    inset: auto 0 0 auto;
    height: 55%;
    width: 115%;
    mask-image: linear-gradient(transparent, #000 48%);
  }
  .scene.tide:not(.compact) .frames {
    width: 165%;
  }
  .garden {
    width: 100%;
    position: absolute;
  }
  .scene:not(.blue):not(.compact)::after {
    background: none;
  }
}
</style>
