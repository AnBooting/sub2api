<template>
  <section class="studio mb-6 min-w-0 space-y-3">
    <header class="flex flex-wrap items-center gap-2">
      <h1 class="mr-3 text-xl font-semibold">{{ t('portal.canvas') }}</h1>
      <input
        :disabled="locked"
        v-model="project.title"
        class="input max-w-48"
        maxlength="120"
        :aria-label="t('portal.project')"
      />
      <select
        :disabled="locked"
        class="input max-w-44"
        :aria-label="t('portal.select')"
        :value="project.id"
        @change="restore(($event.target as HTMLSelectElement).value)"
      >
        <option v-if="!projects.some((p) => p.id === project.id)" :value="project.id">
          {{ t('portal.newProject') }}
        </option>
        <option v-for="p in projects" :key="p.id" :value="p.id">{{ p.title }}</option>
      </select>
      <button class="btn btn-secondary" :disabled="locked" @click="save">{{ t('portal.save') }}</button>
      <button class="btn btn-ghost" :disabled="locked" @click="newProject">
        {{ t('portal.newProject') }}
      </button>
      <a v-if="batch" href="#jobs" class="ml-auto text-sm text-signal">{{ t('portal.history') }} ↓</a>
    </header>
    <nav class="flex flex-wrap gap-1 border-b border-rule" :aria-label="t('portal.create')">
      <button v-for="tab in tabs" :key="tab" class="tab" :aria-pressed="mode === tab" @click="mode = tab">
        {{ t('portal.' + tab) }}
      </button>
    </nav>
    <div v-if="mode === 'gallery'" class="grid grid-cols-2 gap-4 sm:grid-cols-3 lg:grid-cols-4">
      <p v-if="!artwork.length" class="col-span-full py-12 text-center text-ink-soft">
        {{ t('portal.noResults') }}
      </p>
      <figure
        v-for="{ url, index, n } in artwork"
        :key="index + '-' + n"
        class="min-w-0 rounded-xl border border-rule bg-surface p-2"
      >
        <button class="w-full" @click="inspect(url)">
          <img
            :src="url"
            referrerpolicy="no-referrer"
            :alt="t('portal.outputs')"
            class="aspect-square w-full rounded-lg object-contain"
          />
        </button>
        <figcaption class="mt-2 flex flex-wrap gap-3 text-sm text-signal">
          <button @click="editShot(index, url)">{{ t('portal.shot') }} {{ index + 1 }} ↗</button>
          <button :disabled="locked || !limit" @click="add(url)">{{ t('portal.nextRef') }}</button>
          <a :href="url" :download="'shot-' + (index + 1) + '-' + (n + 1)" target="_blank" rel="noreferrer">{{
            t('portal.download')
          }}</a>
        </figcaption>
      </figure>
    </div>
    <div
      v-show="mode !== 'gallery'"
      class="studio-grid grid min-w-0 gap-3 lg:grid-cols-[minmax(0,1fr)_350px]"
    >
      <section
        v-if="mode === 'studio'"
        class="preview flex min-w-0 flex-col items-center justify-center gap-4 rounded-xl border border-rule bg-paper-inset p-4"
      >
        <template v-if="picture(shot)">
          <button class="w-full" @click="inspect(picture(shot))">
            <img
              class="mx-auto max-h-[54vh] w-full rounded-lg object-contain"
              :src="picture(shot)"
              referrerpolicy="no-referrer"
              :alt="t('portal.previewImage')"
            />
          </button>
          <div class="flex flex-wrap justify-center gap-3 text-sm text-signal">
            <button @click="inspect(picture(shot))">{{ t('portal.previewImage') }}</button>
            <button v-if="limit" :disabled="locked" @click="add(picture(shot))">
              {{ t('portal.nextRef') }}
            </button>
            <a :href="picture(shot)" download="image" target="_blank" rel="noreferrer"
              >{{ t('portal.download') }} ↗</a
            >
          </div>
        </template>
        <div v-else class="text-center text-ink-soft">
          <svg
            class="mx-auto mb-3 h-12 w-12 text-signal"
            viewBox="0 0 48 48"
            fill="none"
            stroke="currentColor"
            stroke-width="1.6"
            aria-hidden="true"
          >
            <rect x="5" y="7" width="38" height="34" rx="6" />
            <circle cx="17" cy="18" r="4" />
            <path d="M5 34l10-8 7 5 10-11 11 12" />
          </svg>
          <strong>{{ t(running ? 'portal.loading' : 'portal.ready') }}</strong>
          <p class="mt-1 text-sm">{{ t('portal.startImage') }}</p>
        </div>
      </section>
      <div
        v-show="mode === 'board'"
        ref="work"
        class="work relative overflow-hidden rounded-xl border border-rule"
      >
        <div
          class="absolute inset-0 touch-none"
          @pointerdown="begin($event)"
          @pointermove="move"
          @pointerup="drag = undefined"
          @pointercancel="drag = undefined"
          @wheel.prevent="zoom($event.deltaY > 0 ? -0.1 : 0.1)"
        >
          <div
            class="absolute origin-top-left"
            :style="{
              transform: 'translate(' + project.x + 'px,' + project.y + 'px) scale(' + project.zoom + ')'
            }"
          >
            <svg
              class="pointer-events-none absolute overflow-visible"
              width="1"
              height="1"
              aria-hidden="true"
            >
              <path
                v-for="(s, i) in project.shots.slice(1)"
                :key="s.localId"
                :d="line(project.shots[i], s)"
                fill="none"
                stroke="#499dd7"
                stroke-width="2"
              />
            </svg>
            <button
              v-for="(s, i) in project.shots"
              :key="s.localId"
              :style="{ left: s.x + 'px', top: s.y + 'px' }"
              class="node"
              :aria-pressed="s === shot"
              @pointerdown.stop="begin($event, s)"
              @click="selected = i"
            >
              <span class="flex justify-between p-3 text-xs font-semibold"
                >{{ t('portal.shot') }} {{ i + 1 }}
                <span
                  >{{ s.duration }} s · {{ s.run?.completed ?? 0 }}/{{ s.output_count }}
                  {{ s.run?.failure ? '!' : '' }}</span
                ></span
              >
              <img v-if="picture(s)" :src="picture(s)" alt="" class="h-36 w-full object-cover" />
              <span
                v-else
                class="grid h-36 place-items-center bg-gradient-to-br from-[#022340] to-[#1077b3] text-5xl font-light text-sky-200"
                >{{ String(i + 1).padStart(2, '0') }}</span
              >
              <span class="block truncate p-3 text-sm">{{ s.prompt || t('portal.prompt') }}</span>
            </button>
          </div>
        </div>
        <div
          class="absolute bottom-3 left-3 flex flex-wrap items-center gap-1 rounded-lg border border-rule bg-surface p-1 text-sm shadow-sm"
        >
          <button class="btn btn-ghost" :aria-label="t('portal.zoom') + ' −'" @click="zoom(-0.1)">−</button>
          <button :aria-label="t('portal.fit')" @click="resetView">
            {{ Math.round(project.zoom * 100) }}%
          </button>
          <button class="btn btn-ghost" :aria-label="t('portal.zoom') + ' +'" @click="zoom(0.1)">+</button>
          <button class="btn btn-primary" :disabled="locked" @click="add()">＋ {{ t('portal.add') }}</button>
        </div>
      </div>
      <aside class="min-w-0 space-y-3 rounded-xl border border-rule bg-surface p-4 text-sm">
        <fieldset :disabled="locked" class="min-w-0 space-y-3">
          <div class="flex items-center justify-between">
            <strong>{{ t('portal.shot') }} {{ selected + 1 }}</strong>
            <button
              :disabled="locked || project.shots.length === 1"
              class="text-signal disabled:opacity-40"
              @click="remove"
            >
              {{ t('portal.remove') }}
            </button>
          </div>
          <textarea
            v-model="shot.prompt"
            rows="3"
            class="input"
            :placeholder="t('portal.prompt')"
            :aria-label="t('portal.prompt')"
          ></textarea>
          <slot />
          <div class="flex flex-wrap items-center gap-2">
            <label
              >{{ t('batchImage.create.estimatedOutput') }}
              <select v-model.number="shot.output_count" class="rounded border border-rule bg-surface p-1">
                <option v-for="n in 4" :key="n">{{ n }}</option>
              </select></label
            >
            <label v-if="mode === 'board'"
              ><select v-model.number="shot.duration" class="rounded border border-rule bg-surface p-1">
                <option v-for="n in 15" :key="n">{{ n }}</option>
              </select>
              {{ t('portal.seconds') }}</label
            >
            <span v-if="batch">1K</span>
            <select
              v-else
              v-model="size"
              class="rounded border border-rule bg-surface p-1"
              :disabled="locked"
              :aria-label="t('portal.size')"
            >
              <option v-for="(_, label) in sizes" :key="label">{{ label }}</option>
            </select>
            <select
              v-if="!batch"
              v-model="ratio"
              class="rounded border border-rule bg-surface p-1"
              :aria-label="t('portal.aspect')"
            >
              <option v-for="r in ratios" :key="r">{{ r }}</option>
            </select>
          </div>
          <label v-if="limit" class="block"
            >{{ t('portal.ref') }} ({{ shot.reference_images.length }}/{{ limit }})
            <input
              type="file"
              multiple
              :disabled="shot.reference_images.length >= limit"
              class="mt-1 block w-full text-xs"
              accept="image/png,image/jpeg,image/webp"
              @change="upload"
            />
          </label>
          <div class="flex flex-wrap gap-2">
            <button
              v-for="(img, n) in shot.reference_images"
              :key="n"
              class="relative"
              :title="t('portal.remove')"
              @click="shot.reference_images.splice(n, 1)"
            >
              <img class="h-12 w-12 rounded-md object-cover" :src="dataUrl(img)" alt="" /><span
                class="absolute right-0 top-0 bg-black/75 px-1 text-white"
                >×</span
              >
            </button>
          </div>
          <div v-if="shot.outputs?.length" class="flex flex-wrap gap-2">
            <button
              v-for="(url, i) in shot.outputs"
              :key="i"
              :aria-label="t('portal.addResult') + ' ' + (i + 1)"
              :aria-pressed="shot.picture === url"
              class="rounded-md aria-pressed:ring-2 aria-pressed:ring-signal"
              @click="shot.picture = url"
            >
              <img :src="url" class="h-14 w-14 rounded-md object-cover" referrerpolicy="no-referrer" alt="" />
            </button>
            <button
              v-if="limit && shot.picture"
              class="text-sm text-signal"
              @click="useReference(shot.picture)"
            >
              {{ t('portal.asRef') }}
            </button>
          </div>
          <label v-if="project.shots.length > 1" class="flex items-center gap-2">
            <input type="checkbox" v-model="allShots" />
            {{ t('portal.allShots') }}
          </label>
        </fieldset>
        <div v-if="!batch && failures.length" role="alert" class="text-danger-600">
          <button
            v-for="item in failures"
            :key="item.target.localId"
            class="mr-2 underline"
            @click="focus(project.shots.indexOf(item.target))"
          >
            {{ t('portal.shot') }} {{ project.shots.indexOf(item.target) + 1 }} · {{ item.run.failure }}
          </button>
          <p>
            {{ t('portal.resultError') }}
            <RouterLink to="/usage" class="underline">{{ t('portal.usage') }}</RouterLink>
          </p>
        </div>
        <p v-if="invalidRefs" role="alert">{{ t('portal.invalidRef') }}</p>
        <p v-if="quoteFailed || (!batch && pricing && !quote)" role="alert">{{ t('portal.quoteError') }}</p>
        <dl class="space-y-1 rounded-lg bg-paper-inset p-3 text-xs tabular-nums">
          <div v-for="(amount, key) in amounts" :key="key" class="flex justify-between gap-1">
            <dt>{{ t('portal.' + key) }}</dt>
            <dd>{{ formatCustomerCredit(amount, 4) }}</dd>
          </div>
        </dl>
        <p v-if="insufficient" role="alert" class="text-danger-600">{{ t('portal.insufficient') }}</p>
        <p class="text-xs text-ink-soft">{{ t('portal.priceNote') }}</p>
        <div class="action-bar" aria-live="polite">
          <button
            class="btn btn-primary w-full"
            :disabled="!apiKey || !model || !quote || locked || insufficient || invalidRefs || !count"
            @click="submit"
          >
            <template v-if="running"
              >{{ t('portal.loading') }} · {{ progress.done }} / {{ progress.total }}</template
            >
            <template v-else
              >{{ t('portal.' + action) }} · {{ count }}
              <span v-if="quote" class="ml-2">{{ formatCustomerCredit(amounts.estimate, 4) }}</span></template
            >
          </button>
        </div>
      </aside>
    </div>
    <div v-if="mode !== 'gallery'" class="flex flex-wrap items-center gap-2">
      <button
        v-for="(s, i) in project.shots"
        :key="s.localId"
        class="btn"
        :class="i === selected ? 'btn-primary' : 'btn-secondary'"
        @click="focus(i)"
      >
        {{ i + 1 }} · {{ s.duration }}s
      </button>
      <button v-if="mode === 'studio'" class="btn btn-secondary" :disabled="locked" @click="add()">
        ＋ {{ t('portal.add') }}
      </button>
      <template v-if="mode === 'board'">
        <button class="btn btn-ghost" :disabled="locked || selected === 0" @click="reorder(-1)">
          ← {{ t('portal.up') }}
        </button>
        <button
          class="btn btn-ghost"
          :disabled="locked || selected === project.shots.length - 1"
          @click="reorder(1)"
        >
          {{ t('portal.down') }} →
        </button>
        <button class="btn btn-secondary" @click="play">▷ {{ t('portal.play') }}</button>
        <button class="btn btn-ghost" @click="exportShots">{{ t('portal.export') }}</button>
        <RouterLink to="/video-tasks" class="text-sm text-signal">{{ t('portal.video') }} ↗</RouterLink>
      </template>
    </div>
    <dialog
      ref="viewer"
      class="m-auto max-w-[95vw] rounded-xl bg-surface p-3 text-ink backdrop:bg-black/80"
      @close="preview = ''"
    >
      <button class="btn btn-ghost mb-1" @click="viewer?.close()">{{ t('common.close') }} ✕</button>
      <img
        :src="preview || undefined"
        referrerpolicy="no-referrer"
        class="max-h-[80vh] object-contain"
        :alt="t('portal.outputs')"
      />
    </dialog>
    <dialog
      ref="player"
      class="m-auto w-[min(90vw,840px)] rounded-xl bg-[#022340] p-5 text-white backdrop:bg-black/70"
      @close="clearPlayback"
    >
      <div class="mb-3 flex justify-between">
        {{ project.title }} · {{ playing + 1 }} / {{ project.shots.length
        }}<button :aria-label="t('common.close')" @click="player?.close()">✕</button>
      </div>
      <template v-if="project.shots[playing]">
        <img
          v-if="picture(project.shots[playing])"
          class="max-h-[60vh] w-full object-contain"
          :src="picture(project.shots[playing])"
          alt=""
        />
        <p class="my-6 break-words text-center text-lg">
          {{ project.shots[playing].prompt || t('portal.shot') + ' ' + (playing + 1) }}
        </p>
      </template>
    </dialog>
  </section>
</template>
<script setup lang="ts">
import { computed, ref, onMounted, onUnmounted, watch, toRaw } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAuthStore, useAppStore } from '@/stores'
import { quoteBatchImage, saveBlob, type BatchImageReferenceImage } from '@/api/batchImage'
import { formatCustomerCredit } from '@/utils/billingCredits'
import type { ModelPlazaGroup, PlazaModel } from '@/api/modelPlaza'
import { independentRate, mediaRates, requestIntervals } from '@/components/modelPlaza/pricing'
import { generateImage, sizes, planImages, referenceFromImage } from './generate'
import { openProjects, type Project, type Shot } from './projects'

const props = defineProps<{
  keyId: number
  apiKey: string
  model: string
  limit: number
  busy: boolean
  platform: string
  batch: boolean
  subscription: boolean
  pricing?: { group: ModelPlazaGroup; model: PlazaModel }
}>()
const emit = defineEmits<{ generate: [shots: Shot[], title: string] }>()
const auth = useAuthStore(),
  app = useAppStore()
const { t } = useI18n()
const projects = ref<Project[]>([])
const selected = ref(0)
function makeShot(n: number): Shot {
  const id = crypto.randomUUID()
  return {
    localId: id,
    custom_id: 'shot_' + id,
    prompt: '',
    output_count: 1,
    reference_images: [],
    duration: 3,
    x: (n % 3) * 310,
    y: Math.floor(n / 3) * 280
  }
}
function fresh(): Project {
  return {
    id: crypto.randomUUID(),
    title: t('portal.story') + ' ' + (projects.value.length + 1),
    shots: [makeShot(0)],
    zoom: 1,
    x: 20,
    y: 30
  }
}
const project = ref(fresh())
const shot = computed(() => project.value.shots[selected.value])
const tabs = ['studio', 'board', 'gallery'] as const
const mode = ref<(typeof tabs)[number]>('studio')
const preview = ref('')
const viewer = ref<HTMLDialogElement>()
function inspect(url: string) {
  preview.value = url
  viewer.value!.showModal()
}
function editShot(index: number, url: string) {
  selected.value = index
  shot.value.picture = url
  mode.value = 'studio'
}
const artwork = computed(() =>
  project.value.shots.flatMap((s, index) => (s.outputs ?? []).map((url, n) => ({ url, index, n })))
)
const allShots = ref(false)
const running = ref(false)
const importing = ref(false)
const locked = computed(() => running.value || importing.value || props.busy)
const progress = ref({ done: 0, total: 0 })
const size = ref<keyof typeof sizes>('1K')
const ratios = computed(() =>
  props.platform === 'gemini'
    ? ['1:1', '3:2', '2:3', '16:9', '9:16', '4:3', '3:4']
    : Object.keys(sizes[size.value])
)
const ratio = ref(ratios.value[0])
watch(ratios, (list) => {
  if (!list.includes(ratio.value)) ratio.value = list[0]
})
const settings = computed(() => ({
  keyId: props.keyId,
  model: props.model,
  size: size.value,
  ratio: ratio.value
}))
const targets = computed(() =>
  (allShots.value ? project.value.shots : [shot.value]).filter((s) => s.prompt.trim())
)
const pending = computed(() => planImages(targets.value, settings.value))
const failures = computed(() => pending.value.filter((item) => item.run.failure))
const repeat = computed(() => !props.batch && !pending.value.length && targets.value.length > 0)
const action = computed(() =>
  props.batch
    ? 'submit'
    : repeat.value
      ? 'repeat'
      : failures.value.length === pending.value.length && failures.value.length
        ? 'retry'
        : allShots.value
          ? 'pending'
          : 'submit'
)
const count = computed(() =>
  props.batch || repeat.value
    ? targets.value.reduce((n, s) => n + s.output_count, 0)
    : pending.value.reduce((n, item) => n + item.count, 0)
)
const invalidRefs = computed(() =>
  (props.batch || repeat.value ? targets.value : pending.value.map((item) => item.target)).some(
    (s) => s.reference_images.length > props.limit
  )
)
const storage = openProjects(auth.user!.id)
onMounted(async () => {
  const db = await storage
  projects.value = await db.list()
})
let disposed = false
onUnmounted(async () => {
  disposed = true
  ;(await storage).close()
})
async function save() {
  const db = await storage
  try {
    await db.save(structuredClone(toRaw(project.value)))
    projects.value = await db.list()
  } catch (e) {
    app.showError(t('portal.saveError'))
    throw e
  }
  app.showSuccess(t('portal.saved'))
}
function restore(id: string) {
  project.value = structuredClone(toRaw(projects.value.find((p) => p.id === id)!))
  selected.value = 0
  allShots.value = false
  const run = shot.value.run
  size.value = run?.size ?? '1K'
  ratio.value = run && ratios.value.includes(run.ratio) ? run.ratio : ratios.value[0]
  mode.value = 'studio'
}
function newProject() {
  selected.value = 0
  project.value = fresh()
  allShots.value = false
  mode.value = 'studio'
}
const work = ref<HTMLElement>()
function resetView() {
  project.value.zoom = 1
  project.value.x = 20
  project.value.y = 30
  focus(0)
}
function focus(i: number) {
  selected.value = i
  if (mode.value !== 'board') return
  const p = project.value
  const left = shot.value.x * p.zoom,
    top = shot.value.y * p.zoom
  p.x = Math.max(20 - left, Math.min(p.x, work.value!.clientWidth - 20 - 248 * p.zoom - left))
  p.y = Math.max(20 - top, Math.min(p.y, work.value!.clientHeight - 80 - 230 * p.zoom - top))
}
watch(
  mode,
  (tab) => {
    if (tab === 'board') focus(selected.value)
  },
  { flush: 'post' }
)
async function add(image?: string, prompt = '') {
  if (locked.value) return
  const s = makeShot(project.value.shots.length)
  if (image) {
    if (!(await appendReferences(s, [image]))) return
    s.picture = image
    if (mode.value === 'gallery') mode.value = 'studio'
  }
  allShots.value = false
  s.prompt = prompt
  project.value.shots.push(s)
  focus(project.value.shots.length - 1)
}
defineExpose({ add })
function remove() {
  project.value.shots.splice(selected.value, 1)
  focus(Math.max(0, selected.value - 1))
}
function reorder(direction: number) {
  const list = project.value.shots
  const target = selected.value + direction
  list.splice(target, 0, ...list.splice(selected.value, 1))
  focus(target)
}
function dataUrl(img: BatchImageReferenceImage) {
  return 'data:' + img.mime_type + ';base64,' + img.data
}
function picture(s: Shot) {
  return s.picture || (s.reference_images.length ? dataUrl(s.reference_images[0]) : '')
}
async function appendReferences(target: Shot, files: (string | Blob)[]) {
  if (files.length + target.reference_images.length > props.limit) {
    app.showError(t('portal.invalidRef'))
    return false
  }
  importing.value = true
  try {
    target.reference_images.push(...(await Promise.all(files.map(referenceFromImage))))
    return true
  } catch {
    app.showError(t('portal.refError'))
    return false
  } finally {
    importing.value = false
  }
}
function useReference(url: string) {
  return appendReferences(shot.value, [url])
}
function upload(e: Event) {
  const input = e.target as HTMLInputElement
  const files = Array.from(input.files!)
  input.value = ''
  return appendReferences(shot.value, files)
}
function line(a: Shot, b: Shot) {
  const x = a.x + 124,
    y = a.y + 115,
    u = b.x + 124,
    v = b.y + 115
  return `M${x} ${y} C${(x + u) / 2} ${y}, ${(x + u) / 2} ${v}, ${u} ${v}`
}
let drag:
  | { x: number; y: number; startX: number; startY: number; target: Shot | Project; scale: number }
  | undefined
function begin(e: PointerEvent, s?: Shot) {
  const target = s ?? project.value
  if (s) selected.value = project.value.shots.indexOf(s)
  ;(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId)
  drag = {
    x: e.clientX,
    y: e.clientY,
    startX: target.x,
    startY: target.y,
    target,
    scale: s ? project.value.zoom : 1
  }
}
function move(e: PointerEvent) {
  if (!drag) return
  drag.target.x = drag.startX + (e.clientX - drag.x) / drag.scale
  drag.target.y = drag.startY + (e.clientY - drag.y) / drag.scale
}
function zoom(amount: number) {
  const p = project.value
  const next = Math.min(2, Math.max(0.25, p.zoom + amount))
  p.x += (shot.value.x + 124) * (p.zoom - next)
  p.y += (shot.value.y + 115) * (p.zoom - next)
  p.zoom = next
}
const player = ref<HTMLDialogElement>(),
  playing = ref(0)
let playback: ReturnType<typeof setTimeout>
function clearPlayback() {
  clearTimeout(playback)
}
onUnmounted(clearPlayback)
function play() {
  playing.value = 0
  player.value!.showModal()
  function schedule() {
    playback = setTimeout(() => {
      if (playing.value === project.value.shots.length - 1) player.value!.close()
      else {
        playing.value++
        schedule()
      }
    }, project.value.shots[playing.value].duration * 1000)
  }
  schedule()
}
function exportShots() {
  saveBlob(
    new Blob([JSON.stringify(project.value, null, 2)], { type: 'application/json' }),
    project.value.title + '.json'
  )
}
const batchQuote = ref<{ price: number; hold: number }>()
const quote = computed(() => {
  if (props.batch) return batchQuote.value
  if (!props.pricing) return
  const { model, group } = props.pricing
  const intervals = requestIntervals(model)
  const unit = intervals.length
    ? intervals.find((iv) => iv.tier_label === size.value)?.per_request_price
    : model.pricing?.per_request_price
  if (unit == null) return
  const rate =
    independentRate(model, mediaRates(group)) ?? group.user_rate_multiplier ?? group.rate_multiplier
  return { price: unit * rate, hold: 0 }
})
async function submit() {
  if (locked.value) return
  if (props.batch) {
    emit('generate', targets.value, project.value.title)
    return
  }
  const { apiKey, platform } = props
  const total = count.value
  if (repeat.value) for (const target of targets.value) delete target.run
  const queue = pending.value
  progress.value = { done: 0, total }
  running.value = true
  try {
    for (const { target, run, count } of queue) {
      target.run = run
      delete target.run.failure
      for (let i = 0; i < count; i++) {
        if (disposed) return
        try {
          const url = await generateImage(
            apiKey,
            platform,
            run.model,
            run.size,
            { prompt: run.prompt, reference_images: target.reference_images },
            run.ratio
          )
          ;(target.outputs ??= []).push(url)
          target.picture = url
          target.run.completed++
        } catch (e) {
          target.run.failure =
            e instanceof Error && /^HTTP [0-9]{3}$/.test(e.message) ? e.message : t('portal.unknownResult')
          break
        } finally {
          progress.value.done++
        }
      }
    }
  } finally {
    running.value = false
    if (!disposed) await auth.refreshUser()
  }
}
const quoteFailed = ref(false)
watch(
  [() => props.apiKey, () => props.model, () => props.batch] as const,
  async ([key, model, batch], _, cleanup) => {
    batchQuote.value = undefined
    quoteFailed.value = false
    if (!batch || !key || !model) return
    const controller = new AbortController()
    cleanup(() => controller.abort())
    try {
      const result = await quoteBatchImage(key, model, controller.signal)
      if (!controller.signal.aborted) batchQuote.value = result
    } catch {
      if (!controller.signal.aborted) quoteFailed.value = true
    }
  },
  { immediate: true }
)
const usesWallet = computed(() => props.batch || !props.subscription)
const amounts = computed<{ balance?: number; estimate?: number; hold?: number; remaining?: number }>(() => {
  const estimate = quote.value && quote.value.price * count.value
  if (!usesWallet.value) return { estimate }
  const balance = auth.user!.balance
  return {
    balance,
    estimate,
    ...(props.batch ? { hold: quote.value && quote.value.hold * count.value } : {}),
    remaining: estimate === undefined ? undefined : balance - estimate
  }
})
const insufficient = computed(() => {
  const { balance, hold, estimate } = amounts.value
  return balance !== undefined && balance < (hold ?? estimate ?? 0)
})
</script>
<style scoped>
.tab {
  padding: 0.75rem 1rem;
  font-size: 0.9rem;
  border-bottom: 2px solid transparent;
}
.tab[aria-pressed='true'] {
  border-color: rgb(var(--signal));
  color: rgb(var(--signal));
  font-weight: 600;
}
.preview {
  min-height: 24rem;
}
@media (max-width: 1023px) {
  .studio-grid aside {
    grid-row: 1;
  }
  .preview {
    min-height: 10rem;
  }
  .action-bar {
    position: sticky;
    z-index: 10;
    bottom: calc(3.4rem + env(safe-area-inset-bottom));
    background: rgb(var(--surface));
    padding-block: 0.5rem;
  }
}

.work {
  min-height: 520px;
  background-color: rgb(var(--paper));
  background-image: radial-gradient(rgb(var(--ink) / 0.18) 1px, transparent 1px);
  background-size: 19px 19px;
}
.node {
  position: absolute;
  touch-action: none;
  cursor: grab;
  width: 248px;
  overflow: hidden;
  text-align: left;
  border-radius: 15px;
  background: rgb(var(--surface));
  box-shadow: 0 6px 24px #01264b16;
  border: 1px solid rgb(var(--rule));
}
.node[aria-pressed='true'] {
  outline: 2px solid rgb(var(--signal));
  outline-offset: 3px;
}
.node:active {
  cursor: grabbing;
}
@media (max-width: 700px) {
  .work {
    min-height: 375px;
  }
}
</style>
