<template>
  <AppLayout>
    <section class="space-y-3" :aria-label="t('mediaCanvas.title')">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="flex min-w-0 w-full sm:flex-1 items-center gap-2">
          <select v-model="keyId" class="input min-w-0 max-w-sm" :disabled="loading || !keys.length" :aria-label="t('mediaCanvas.key')">
            <option :value="null" disabled>{{ t(loading ? 'mediaCanvas.loading' : 'mediaCanvas.selectKey') }}</option>
            <option v-for="key in keys" :key="key.id" :value="key.id">#{{ key.id }} {{ key.name }}</option>
          </select>
          <button type="button" class="btn btn-icon btn-secondary" :disabled="loading" :aria-label="t('mediaCanvas.refresh')" @click="loadKeys">
            <Icon name="refresh" />
          </button>
        </div>
        <button type="button" class="btn btn-secondary w-full sm:w-auto" @click="addPrompt">
          <Icon name="plus" /> {{ t('mediaCanvas.add') }}
        </button>
      </div>
      <p v-if="!loading && !keys.length" role="status" class="text-sm text-ink-soft">{{ t(keyError ? 'mediaCanvas.keyError' : 'mediaCanvas.noKeys') }}</p>
      <p class="text-xs text-ink-soft">{{ t('mediaCanvas.notice') }}</p>
      <div ref="board" class="relative h-[68dvh] min-h-[420px] overflow-hidden rounded-lg border border-rule bg-paper-inset">
        <VueFlow
          v-model:nodes="nodes"
          v-model:edges="edges"
          :nodes-connectable="false"
          :delete-key-code="null"
          :zoom-on-double-click="false"
          :min-zoom="0.15"
          fit-view
          :fit-view-options="{ maxZoom: 1, padding: 0.12 }"
          @init="flow = $event"
        >
          <Background :gap="20" color="rgb(var(--rule-strong))" />
          <template #node-prompt="{ id }">
            <article v-if="prompts[id]" class="canvas-node" @click.stop>
              <header class="flex items-center justify-between">
                <strong>{{ t('mediaCanvas.prompt') }} · {{ id }}</strong>
                <button :disabled="busy(id)" type="button" class="btn btn-ghost nodrag" :aria-label="t('mediaCanvas.remove')" @click="remove(id)">
                  <Icon name="x" />
                </button>
              </header>
              <div class="nodrag nopan space-y-3">
                <textarea
                  v-model="prompts[id].prompt"
                  class="input nowheel resize-none"
                  :aria-label="t('mediaCanvas.prompt')"
                  :placeholder="t('mediaCanvas.placeholder')"
                  rows="4"
                />
                <div class="flex gap-2">
                  <button
                    v-for="kind in kinds" :key="kind" type="button" class="btn flex-1"
                    :class="prompts[id].kind === kind ? 'btn-secondary text-signal' : 'btn-ghost'"
                    :aria-pressed="prompts[id].kind === kind" @click="changeKind(id, kind)"
                  >{{ t('mediaCanvas.' + kind) }}</button>
                </div>
                <select v-model="prompts[id].model" class="input" :aria-label="t('mediaCanvas.model')">
                  <option v-for="model in mediaModels[prompts[id].kind]" :key="model">{{ model }}</option>
                </select>
                <button
                  type="button" class="btn btn-primary w-full"
                  :disabled="!keyId || !prompts[id].prompt.trim() || busy(id)" @click="submit(id)"
                >
                  <Icon name="sparkles" /> {{ t(busy(id) ? 'mediaCanvas.waiting' : 'mediaCanvas.generate') }}
                </button>
              </div>
              <Handle type="source" :position="Position.Right" />
            </article>
          </template>
          <template #node-result="{ id }">
            <article v-if="jobs[id]" class="canvas-node" @click.stop>
              <Handle type="target" :position="Position.Left" />
              <header class="flex items-center justify-between gap-2">
                <strong>{{ t('mediaCanvas.' + jobs[id].request.kind) }} · {{ id }}</strong>
                <button v-if="jobs[id].state !== 'waiting'" class="btn btn-ghost nodrag" type="button" :aria-label="t('mediaCanvas.remove')" @click="remove(id)">
                  <Icon name="x" />
                </button>
              </header>
              <div class="nodrag nopan space-y-3">
                <p class="truncate text-xs text-ink-soft" :title="jobs[id].request.prompt">{{ jobs[id].request.model }} · {{ jobs[id].request.prompt }}</p>
                <template v-if="jobs[id].url">
                  <img v-if="jobs[id].request.kind === 'image'" class="h-44 w-full object-contain" :src="jobs[id].url" :alt="jobs[id].request.prompt" />
                  <video v-else controls playsinline class="h-44 w-full" :src="jobs[id].url" />
                  <div class="flex gap-2">
                    <button type="button" class="btn btn-secondary flex-1" @click="previewId = id">{{ t('mediaCanvas.view') }}</button>
                    <a class="btn btn-primary flex-1" :href="jobs[id].url" :download="jobs[id].filename"><Icon name="download" />{{ t('mediaCanvas.download') }}</a>
                  </div>
                </template>
                <div v-else class="space-y-3 rounded bg-paper-inset p-4 text-center">
                  <p role="status">{{ t('mediaCanvas.' + jobs[id].state) }}</p>
                  <button v-if="jobs[id].state === 'waiting'" type="button" class="btn btn-secondary" @click="stop(id)">{{ t('mediaCanvas.cancel') }}</button>
                  <button v-else-if="jobs[id].taskId" type="button" class="btn btn-secondary" :disabled="busy(jobs[id].source)" @click="resume(id)">{{ t('mediaCanvas.resume') }}</button>
                </div>
                <button v-if="prompts[jobs[id].source]" type="button" class="btn btn-ghost w-full" @click="locate(jobs[id].source)">
                  {{ t('mediaCanvas.back') }} · {{ jobs[id].source }}
                </button>
              </div>
            </article>
          </template>
        </VueFlow>
        <button v-if="!nodes.length" class="btn btn-secondary absolute inset-0 m-auto h-fit w-fit" @click="addPrompt">
          {{ t('mediaCanvas.empty') }}
        </button>
      </div>
      <div class="flex flex-wrap items-center justify-between gap-2">
        <p class="text-xs text-ink-soft">{{ t('mediaCanvas.hint') }}</p>
        <div class="flex rounded border border-rule bg-surface">
          <button type="button" class="btn btn-ghost" :aria-label="t('mediaCanvas.zoomOut')" @click="flow?.zoomOut()">−</button>
          <button type="button" class="btn btn-ghost" :aria-label="t('mediaCanvas.zoomIn')" @click="flow?.zoomIn()">+</button>
          <button type="button" class="btn btn-ghost" @click="flow?.fitView({ maxZoom: 1 })">{{ t('mediaCanvas.fit') }}</button>
        </div>
      </div>
    </section>
    <BaseDialog :show="!!preview" :title="t('mediaCanvas.view')" width="extra-wide" @close="previewId = ''">
      <template v-if="preview">
        <img v-if="preview.request.kind === 'image'" class="max-h-[70dvh] w-full object-contain" :src="preview.url" :alt="preview.request.prompt" />
        <video v-else controls playsinline class="max-h-[70dvh] w-full" :src="preview.url" />
        <p class="mt-3 break-words">{{ preview.request.prompt }}</p>
      </template>
    </BaseDialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, shallowRef } from 'vue'
import { mediaModels, listMediaKeys, type KeyOption, type MediaKind, type MediaRequest } from '@/api/mediaCanvas'
import { useMediaJobs } from '@/components/mediaCanvas/useMediaJobs'
import BaseDialog from '@/components/common/BaseDialog.vue'
import { useI18n } from 'vue-i18n'
import { Background, Handle, Position, VueFlow, type Edge, type Node, type VueFlowInstance } from '@xyflow/vue'
import '@xyflow/vue/style.css'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'

const { t } = useI18n()
const flow = shallowRef<VueFlowInstance>()
const nodes = ref<Node[]>([])
const edges = ref<Edge[]>([])
const kinds: MediaKind[] = ['image', 'video']
const prompts = reactive<Record<string, Omit<MediaRequest, 'keyId'>>>({})
const { busy, jobs, run, resume, stop, discard } = useMediaJobs()
const previewId = ref('')
const preview = computed(() => jobs[previewId.value])
const keys = ref<KeyOption[]>([])
const keyId = ref<number | null>(null)
const loading = ref(false)
const keyError = ref(false)
const keyController = new AbortController()
const board = ref<HTMLElement>()
let sequence = 0

async function loadKeys() {
  loading.value = true
  keyError.value = false
  keyId.value = null
  try {
    keys.value = await listMediaKeys(keyController.signal)
  } catch {
    keys.value = []
    keyError.value = true
  } finally {
    loading.value = false
  }
}

onMounted(loadKeys)
onBeforeUnmount(() => keyController.abort())

function changeKind(id: string, kind: MediaKind) {
  if (prompts[id].kind === kind) return
  prompts[id].kind = kind
  prompts[id].model = mediaModels[kind][0]
}

function submit(source: string) {
  const draft = prompts[source]
  const position = nodes.value.find(n => n.id === source)?.position
  if (!position || !keyId.value || !draft.prompt.trim() || busy(source)) return
  const id = addNode('result', position.x + 420, position.y)
  edges.value = [...edges.value, { id: 'edge-' + id, source, target: id, style: { stroke: 'rgb(var(--signal))', strokeWidth: 2 } }]
  void run(id, source, { ...draft, prompt: draft.prompt.trim(), keyId: keyId.value })
}

function locate(id: string) {
  const position = nodes.value.find(n => n.id === id)?.position
  if (!position) return
  const width = board.value?.clientWidth || 800
  const zoom = Math.min(1, width / 350, (board.value?.clientHeight || 500) / 410)
  void flow.value?.setCenter(position.x + 160, position.y + 180, { zoom })
}

function addNode(type: string, x: number, y: number) {
  const id = String(++sequence)
  while (nodes.value.some(n => Math.abs(n.position.x - x) < 340 && Math.abs(n.position.y - y) < 400)) {
    y += 420
  }
  nodes.value = [...nodes.value, { id, type, position: { x, y }, data: {} }]
  locate(id)
  return id
}

function addPrompt() {
  const id = addNode('prompt', 0, 0)
  prompts[id] = { prompt: '', kind: 'image', model: mediaModels.image[0] }
}

function remove(id: string) {
  discard(id)
  delete prompts[id]
  nodes.value = nodes.value.filter(n => n.id !== id)
  edges.value = edges.value.filter(e => e.source !== id && e.target !== id)
}

addPrompt()
</script>

<style scoped>
.canvas-node {
  @apply w-80 space-y-3 rounded-lg border border-rule-strong bg-surface p-4 text-sm text-ink shadow-sm;
}
.canvas-node:focus-within {
  @apply border-signal;
}
</style>
