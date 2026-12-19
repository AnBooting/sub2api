<template>
  <div class="card" data-testid="pricing-settings">
    <div class="border-b border-gray-100 px-6 py-4 dark:border-dark-700">
      <h2 class="text-lg font-semibold">{{ t('admin.settings.pricing.title') }}</h2>
      <p class="mt-1 text-sm text-gray-500">{{ t('admin.settings.pricing.description') }}</p>
    </div>
    <div class="space-y-5 p-6">
      <p v-if="loading" class="text-sm text-gray-500">{{ t('common.loading') }}</p>
      <template v-else-if="status">
        <label class="flex items-start justify-between gap-4">
          <span>
            <span class="block font-medium">{{ t('admin.settings.pricing.nativeCNY') }}</span>
            <span class="mt-1 block text-xs text-gray-500">{{ t('admin.settings.pricing.nativeCNYHint') }}</span>
          </span>
          <input type="checkbox" :checked="status.native_cny_enabled" :disabled="saving" data-testid="native-cny-toggle" @change="save({ native_cny_enabled: ($event.target as HTMLInputElement).checked })" />
        </label>
        <label class="flex items-start justify-between gap-4">
          <span>
            <span class="block font-medium">{{ t('admin.settings.pricing.remote') }}</span>
            <span class="mt-1 block text-xs text-gray-500">{{ t('admin.settings.pricing.remoteHint') }}</span>
          </span>
          <input type="checkbox" :checked="status.remote_enabled" :disabled="saving" data-testid="remote-pull-toggle" @change="save({ remote_enabled: ($event.target as HTMLInputElement).checked })" />
        </label>
        <label class="flex items-start justify-between gap-4">
          <span>
            <span class="block font-medium">{{ t('admin.settings.pricing.syncInterval') }}</span>
            <span class="mt-1 block text-xs text-gray-500">{{ t('admin.settings.pricing.syncIntervalHint', { min: 1, max: 720 }) }}</span>
            <span class="mt-1 block text-xs text-gray-500" data-testid="sync-interval-effective">{{ t('admin.settings.pricing.syncIntervalEffective', { hours: status.effective_interval_hours ?? status.update_interval_hours ?? 0 }) }}</span>
          </span>
          <span class="flex items-center gap-2">
            <input
              v-model.number="intervalDraft"
              type="number"
              min="1"
              max="720"
              step="1"
              class="input w-24"
              :disabled="saving"
              :aria-invalid="Boolean(intervalError)"
              data-testid="sync-interval-input"
            />
            <button
              type="button"
              class="btn btn-secondary"
              :disabled="saving || !intervalDirty || Boolean(intervalError)"
              data-testid="sync-interval-save"
              @click="saveInterval"
            >
              {{ t('admin.settings.pricing.syncIntervalSave') }}
            </button>
          </span>
        </label>
        <p v-if="intervalError" role="alert" class="text-sm text-danger-600" data-testid="sync-interval-error">{{ intervalError }}</p>
        <p v-if="!status.remote_enabled" class="rounded bg-gray-100 p-3 text-sm dark:bg-dark-700">{{ t('admin.settings.pricing.offline') }}</p>
        <div class="grid gap-3 text-sm sm:grid-cols-2">
          <div>USD: {{ status.usd_model_count }} · {{ timestamp(status.usd_last_updated) }}</div>
          <div>CNY: {{ status.cny_model_count }} · {{ timestamp(status.cny_last_updated) }}</div>
        </div>
        <p v-if="status.native_cny_enabled && !status.cny_model_count" class="text-sm text-warning-600">{{ t('admin.settings.pricing.noCNY') }}</p>
        <p v-if="status.cny_error" class="break-words text-sm text-warning-600">{{ status.cny_error }}</p>
        <p v-if="status.usd_error" class="break-words text-sm text-warning-600">{{ status.usd_error }}</p>
        <p class="text-xs text-gray-500">{{ t('admin.settings.pricing.calendarYears') }}: {{ (status.deepseek_calendar_years || []).join(', ') }}</p>
        <p v-if="status.deepseek_calendar_error" class="text-sm text-warning-600" role="alert">{{ status.deepseek_calendar_error }}</p>
        <p class="text-xs text-gray-500">{{ t('admin.settings.pricing.sources') }} <a href="https://github.com/basellm/llm-metadata" target="_blank" rel="noopener noreferrer" class="underline">basellm</a> · <a href="https://llmabacus.com" target="_blank" rel="noopener noreferrer" class="underline">LLM Abacus</a></p>
        <button type="button" class="btn btn-secondary" :disabled="saving || refreshing || !status.remote_enabled" data-testid="refresh-pricing" @click="refresh">{{ t('admin.settings.pricing.refresh') }}</button>
        <fieldset v-if="status.deepseek_peak" class="min-w-0 space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-600" :disabled="saving">
          <legend class="px-1 font-medium">{{ t('admin.settings.pricing.peakScope.title') }}</legend>
          <label class="flex flex-wrap items-center gap-3 text-sm">
            {{ t('admin.settings.pricing.peakScope.range') }}
            <select v-model="peakMode" class="input w-auto max-w-full" data-testid="deepseek-peak-mode" aria-describedby="peak-scope-hint">
              <option v-for="mode in ['official', 'off', 'all', 'selected']" :key="mode" :value="mode">
                {{ t(`admin.settings.pricing.peakScope.${mode}`) }}
              </option>
            </select>
          </label>
          <p id="peak-scope-hint" class="text-sm text-gray-600 dark:text-gray-300">{{ t('admin.settings.pricing.peakScope.hint') }}</p>
          <div v-if="peakMode === 'selected'" class="space-y-2 text-sm">
            <p class="font-medium">{{ t('admin.settings.pricing.peakScope.channels') }}</p>
            <p v-if="loadingChannels" role="status">{{ t('common.loading') }}</p>
            <template v-else-if="!channels.length">
              <p v-if="channelError" role="alert" class="text-danger-600">{{ t('admin.settings.pricing.peakScope.loadFailed') }}</p>
              <p v-else role="status">{{ t('admin.settings.pricing.peakScope.empty') }}</p>
            </template>
            <template v-else>
              <div class="max-h-48 space-y-2 overflow-y-auto">
                <label v-for="channel in channels" :key="channel.id" class="flex items-center gap-2">
                  <input v-model="peakChannels" type="checkbox" :value="channel.id" :data-testid="`deepseek-channel-${channel.id}`" />
                  <span class="min-w-0 break-words">{{ channel.name }} #{{ channel.id }}</span>
                </label>
              </div>
              <p v-for="id in unavailableIds" :key="id" class="flex flex-wrap items-center gap-2">
                {{ t('admin.settings.pricing.peakScope.unavailable', { id }) }}
                <button type="button" class="btn btn-secondary" :data-testid="`deepseek-channel-remove-${id}`" @click="removeChannel(id)">
                  {{ t('admin.settings.pricing.peakScope.remove', { id }) }}
                </button>
              </p>
            </template>
            <button v-if="!loadingChannels && (!channels.length || unavailableIds.length)" type="button" class="btn btn-secondary" data-testid="deepseek-channel-retry" @click="loadChannels">
              {{ t('admin.settings.pricing.retry') }}
            </button>
          </div>
          <div v-if="peakMode === 'selected'" class="space-y-2 text-sm">
            <p class="font-medium">{{ t('admin.settings.pricing.peakScope.groups') }}</p>
            <p v-if="loadingGroups" role="status">{{ t('common.loading') }}</p>
            <template v-else>
              <p v-if="groupError" role="alert" class="text-danger-600">{{ t('admin.settings.pricing.peakScope.groupLoadFailed') }}</p>
              <p v-else-if="!groups.length" role="status">{{ t('admin.settings.pricing.peakScope.groupsEmpty') }}</p>
              <div v-else class="max-h-48 space-y-2 overflow-y-auto">
                <label v-for="group in groups" :key="group.id" class="flex items-center gap-2">
                  <input v-model="peakGroups" type="checkbox" :value="group.id" :data-testid="`deepseek-group-${group.id}`" />
                  <span class="min-w-0 break-words">{{ group.name }} #{{ group.id }}</span>
                </label>
              </div>
              <p v-for="id in unavailableGroupIds" :key="id" class="flex flex-wrap items-center gap-2">
                {{ t('admin.settings.pricing.peakScope.groupUnavailable', { id }) }}
                <button type="button" class="btn btn-secondary" :data-testid="`deepseek-group-remove-${id}`" @click="peakGroups = peakGroups.filter(selected => selected !== id)">
                  {{ t('admin.settings.pricing.peakScope.remove', { id }) }}
                </button>
              </p>
              <button v-if="groupError || unavailableGroupIds.length" type="button" class="btn btn-secondary" @click="loadGroups">
                {{ t('admin.settings.pricing.retry') }}
              </button>
            </template>
            <p v-if="!peakChannels.length && !peakGroups.length" role="status">{{ t('admin.settings.pricing.peakScope.choose') }}</p>
          </div>
          <button type="button" class="btn btn-secondary" data-testid="deepseek-peak-save" :disabled="!canSavePeak" @click="save({ deepseek_peak: peakPolicy })">
            {{ t('admin.settings.pricing.peakScope.save') }}
          </button>
        </fieldset>
        <section
          v-if="deepSeekPeriod"
          class="space-y-2 border-t border-gray-100 pt-5 dark:border-dark-700"
          aria-labelledby="deepseek-period-title"
          data-testid="deepseek-period"
        >
          <h3 id="deepseek-period-title" class="font-semibold">{{ t('admin.settings.pricing.deepseekPeriod.title') }}</h3>
          <p class="text-sm" data-testid="deepseek-period-state">
            {{ t('admin.settings.pricing.deepseekPeriod.current') }}: {{ deepSeekPeriodLabel }}
            <span v-if="deepSeekPeriod && deepSeekPeriod.multiplier != null" data-testid="deepseek-period-multiplier">
              · {{ t('admin.settings.pricing.deepseekPeriod.multiplier', { multiplier: deepSeekPeriod.multiplier }) }}
            </span>
          </p>
          <p
            v-if="deepSeekPeriod && deepSeekPeriod.nextSwitchText"
            class="text-xs text-gray-500"
            data-testid="deepseek-period-next-switch"
          >
            {{ t('admin.settings.pricing.deepseekPeriod.nextSwitch', { time: deepSeekPeriod.nextSwitchText, timezone: deepSeekPeriod.timezone }) }}
          </p>
          <p
            v-if="deepSeekPeriod && deepSeekPeriod.calendarYearMissing"
            class="text-sm text-warning-600"
            data-testid="deepseek-period-year-missing"
          >
            {{ t('admin.settings.pricing.deepseekPeriod.yearMissing') }}
          </p>
        </section>
        <section class="space-y-3 border-t border-gray-100 pt-5 dark:border-dark-700" aria-labelledby="deepseek-calendar-title" data-testid="deepseek-calendar">
          <h3 id="deepseek-calendar-title" class="font-semibold">{{ t('admin.settings.pricing.calendar.title') }}</h3>
          <p class="text-sm text-gray-500">{{ t('admin.settings.pricing.calendar.rules') }}</p>
          <p v-if="!calendarSupported" class="rounded-lg bg-gray-50 p-3 text-sm text-gray-500 dark:bg-dark-700" data-testid="calendar-unsupported">{{ t('admin.settings.pricing.calendar.unsupported') }}</p>
          <template v-else>
            <p v-if="status.deepseek_calendar_year_missing === true" role="status" class="rounded-lg bg-warning-50 p-3 text-sm text-warning-700 dark:bg-warning-900/20 dark:text-warning-300" data-testid="calendar-year-missing">{{ t('admin.settings.pricing.calendar.yearMissing') }}</p>
            <p v-else class="text-sm text-success-600 dark:text-success-400" data-testid="calendar-year-maintained">{{ t('admin.settings.pricing.calendar.yearMaintained') }}</p>
            <label for="deepseek-calendar-json" class="input-label">{{ t('admin.settings.pricing.calendar.editorLabel') }}</label>
            <textarea id="deepseek-calendar-json" v-model="calendarDraft" rows="8" spellcheck="false" class="input font-mono text-xs" :disabled="saving" :aria-invalid="Boolean(calendarError)" aria-describedby="deepseek-calendar-help" data-testid="calendar-draft" @input="calendarError = ''"></textarea>
            <p id="deepseek-calendar-help" class="input-hint">{{ t('admin.settings.pricing.calendar.editorHelp') }}</p>
            <p v-if="calendarDirty" class="text-sm text-warning-600 dark:text-warning-400" data-testid="calendar-unsaved">{{ t('admin.settings.pricing.calendar.unsaved') }}</p>
            <p v-if="calendarError" role="alert" class="text-sm text-danger-600" data-testid="calendar-error">{{ calendarError }}</p>
            <div class="flex flex-wrap gap-2">
              <button type="button" class="btn btn-primary" :disabled="saving || !calendarDirty" data-testid="calendar-save" @click="saveCalendar">{{ t('admin.settings.pricing.calendar.save') }}</button>
              <button type="button" class="btn btn-secondary" :disabled="saving || !calendarDirty" data-testid="calendar-reset" @click="resetCalendarDraft">{{ t('admin.settings.pricing.calendar.resetDraft') }}</button>
            </div>
            <details class="text-xs text-gray-500" data-testid="calendar-saved-state">
              <summary class="cursor-pointer font-medium">{{ t('admin.settings.pricing.calendar.savedState') }}</summary>
              <pre class="mt-2 max-h-48 overflow-auto whitespace-pre-wrap break-words rounded-lg bg-gray-50 p-3 dark:bg-dark-700">{{ savedCalendarText }}</pre>
            </details>
          </template>
        </section>
      </template>
      <p v-if="error" role="alert" class="text-sm text-danger-600">{{ error }}</p>
      <button v-if="!status && !loading" type="button" class="btn btn-secondary" @click="load()">{{ t('admin.settings.pricing.retry') }}</button>
      <TotpStepUpDialog :controller="holidayStepUp" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch, onMounted, onUnmounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { formatDateTime } from '@/utils/format'
import { useStepUp, isStepUpCancelled, isStepUpBlocked, stepUpBlockReason } from '@/composables/useStepUp'
import TotpStepUpDialog from '@/components/auth/TotpStepUpDialog.vue'
import { parseDeepSeekCalendar, serializeDeepSeekCalendar, validateDeepSeekCalendar } from '@/utils/deepseekCalendar'
import { getPricingControls, updatePricingControls, refreshPricing, type PricingStatus, type PricingControls, type DeepSeekPeakPolicy } from '@/api/admin/pricing'
import { list as listChannels } from '@/api/admin/channels'
import { getAllIncludingInactive as listGroups } from '@/api/admin/groups'
import { readDeepSeekPeriod, resolvePeriodLabel } from '@/components/admin/pricing/deepseekPeriod'

const { t } = useI18n()
const app = useAppStore()
const status = ref<PricingStatus | null>(null)
const saving = ref(false)
const refreshing = ref(false)
const loading = ref(true)
const error = ref('')
const holidayStepUp = useStepUp()
const calendarDraft = ref('')
const savedCalendarText = ref('')
// PRD-01/K-6: the sync period is a stored override. The draft starts from the
// stored value (0 = "using the config default") and only a dirty draft can be saved,
// so a stray click cannot rewrite the period.
const intervalDraft = ref(0)
const intervalError = ref('')
const intervalDirty = computed(() => intervalDraft.value !== (status.value?.update_interval_hours ?? 0))
// Keep draft selections separate from the saved policy, even when temporarily switching modes.
const modeDraft = ref<DeepSeekPeakPolicy['mode']>()
const channelDraft = ref<number[]>()
const groupDraft = ref<number[]>()
const peakMode = computed({
  get: () => modeDraft.value ?? status.value?.deepseek_peak?.mode ?? 'official',
  set: (mode: DeepSeekPeakPolicy['mode']) => { modeDraft.value = mode }
})
const peakChannels = computed({
  get: () => channelDraft.value ?? status.value?.deepseek_peak?.channel_ids ?? [],
  set: (ids: number[]) => {
    modeDraft.value = 'selected'
    channelDraft.value = ids
  }
})
const peakGroups = computed({
  get: () => groupDraft.value ?? status.value?.deepseek_peak?.group_ids ?? [],
  set: (ids: number[]) => {
    modeDraft.value = 'selected'
    groupDraft.value = ids
  }
})
const peakPolicy = computed<DeepSeekPeakPolicy>(() => peakMode.value === 'selected'
  ? {
      mode: 'selected',
      ...(peakChannels.value.length ? { channel_ids: [...peakChannels.value] } : {}),
      ...(peakGroups.value.length ? { group_ids: [...peakGroups.value] } : {})
    }
  : { mode: peakMode.value })
function samePolicy(saved: DeepSeekPeakPolicy | undefined, draft: DeepSeekPeakPolicy) {
  if (!saved || saved.mode !== draft.mode) return false
  return (['channel_ids', 'group_ids'] as const).every(key => {
    const ids = new Set(saved[key])
    return ids.size === (draft[key]?.length ?? 0) && (draft[key] ?? []).every(id => ids.has(id))
  })
}
const channels = ref<{ id: number; name: string }[]>([])
const loadingChannels = ref(false)
const channelError = ref(false)
const groups = ref<{ id: number; name: string }[]>([])
const loadingGroups = ref(false)
const groupError = ref(false)
const unavailableIds = computed(() => {
  const available = new Set(channels.value.map(channel => channel.id))
  return peakChannels.value.filter(id => !available.has(id))
})
function removeChannel(id: number) {
  peakChannels.value = peakChannels.value.filter(selected => selected !== id)
}
const unavailableGroupIds = computed(() => {
  if (groupError.value) return []
  const available = new Set(groups.value.map(group => group.id))
  return peakGroups.value.filter(id => !available.has(id))
})
const canSavePeak = computed(() => {
  const saved = status.value?.deepseek_peak
  if (saving.value || !saved || samePolicy(saved, peakPolicy.value)) return false
  return peakMode.value !== 'selected' || (
    peakChannels.value.length + peakGroups.value.length > 0 &&
    (!peakChannels.value.length || (!loadingChannels.value && !channelError.value && unavailableIds.value.length === 0)) &&
    (!peakGroups.value.length || (!loadingGroups.value && !groupError.value && unavailableGroupIds.value.length === 0))
  )
})
watch(peakMode, mode => {
  if (mode !== 'selected') return
  void loadChannels()
  void loadGroups()
})
async function loadGroups() {
  if (loadingGroups.value) return
  loadingGroups.value = true
  groupError.value = false
  try { groups.value = await listGroups() }
  catch { groupError.value = true }
  finally { loadingGroups.value = false }
}
async function loadChannels() {
  if (loadingChannels.value) return
  loadingChannels.value = true
  channelError.value = false
  channels.value = []
  try {
    // Publish only a complete list. Failed or overlapping pages must not hide saved IDs.
    const choices = new Map<number, string>()
    for (let page = 1; ; page++) {
      const { items, total } = await listChannels(page, 100)
      if (disposed || peakMode.value !== 'selected') return
      for (const { id, name } of items) {
        if (!Number.isSafeInteger(id) || id <= 0 || choices.has(id)) throw new Error('Invalid channel ID')
        choices.set(id, name)
      }
      if (choices.size === total) break
      if (!items.length || !Number.isSafeInteger(total) || choices.size > total) throw new Error('Incomplete channel list')
    }
    channels.value = Array.from(choices, ([id, name]) => ({ id, name }))
  } catch { channelError.value = true }
  finally { loadingChannels.value = false }
}
const deepSeekPeriod = computed(() => status.value?.deepseek_peak?.mode === 'off' ? null : readDeepSeekPeriod(status.value))
const deepSeekPeriodLabel = computed(() =>
  deepSeekPeriod.value ? resolvePeriodLabel(deepSeekPeriod.value, t) : ''
)
const calendarError = ref('')
const calendarDirty = computed(() => calendarDraft.value !== savedCalendarText.value)
const calendarSupported = computed(() => status.value?.deepseek_holidays !== undefined && typeof status.value?.deepseek_calendar_year_missing === 'boolean' && validateDeepSeekCalendar(status.value.deepseek_holidays).ok)
let revision = 0
let disposed = false
const timestamp = (date: string) => date && !date.startsWith('0001-') ? formatDateTime(date) : t('admin.settings.pricing.never')
const message = (err: unknown) => (err as { response?: { data?: { message?: string } }; message?: string }).response?.data?.message || (err as { message?: string }).message || t('admin.settings.pricing.failed')

function applyStatus(next: PricingStatus, replaceDraft = false) {
  const keepDraft = calendarDirty.value && !replaceDraft
  const keepIntervalDraft = intervalDirty.value && !replaceDraft
  status.value = next
  if (!keepIntervalDraft) intervalDraft.value = next.update_interval_hours ?? 0
  if (next.deepseek_holidays !== undefined && validateDeepSeekCalendar(next.deepseek_holidays).ok) {
    const serialized = serializeDeepSeekCalendar(next.deepseek_holidays)
    savedCalendarText.value = serialized
    if (!keepDraft) calendarDraft.value = serialized
  }
}
function resetCalendarDraft() { calendarDraft.value = savedCalendarText.value; calendarError.value = '' }
// Validate locally with the same bounds the backend enforces, so the user gets the
// error before a round trip. 0 is never a valid period: omitting the field is how
// "keep using the config default" is expressed.
function validateInterval(value: number): string {
  if (!Number.isInteger(value) || value < 1 || value > 720) return t('admin.settings.pricing.syncIntervalInvalid')
  return ''
}
async function saveInterval() {
  if (!status.value || saving.value) return
  const invalid = validateInterval(intervalDraft.value)
  if (invalid) { intervalError.value = invalid; return }
  saving.value = true
  revision++
  error.value = ''
  intervalError.value = ''
  try {
    const next = await updatePricingControls({
      remote_enabled: status.value.remote_enabled,
      native_cny_enabled: status.value.native_cny_enabled,
      update_interval_hours: intervalDraft.value
    })
    if (disposed) return
    applyStatus(next)
    intervalDraft.value = next.update_interval_hours ?? intervalDraft.value
    await app.fetchPublicSettings(true)
    app.showSuccess(t('admin.settings.pricing.saved'))
  } catch (err) { const detail = message(err); await load(); intervalError.value = detail }
  finally { saving.value = false }
}
async function load() {
  const expected = revision
  loading.value = true
  error.value = ''
  try { const next = await getPricingControls(); if (!disposed && expected === revision) applyStatus(next) }
  catch (err) { if (!disposed && expected === revision) error.value = message(err) }
  finally { if (!disposed && expected === revision) loading.value = false }
}
async function save(patch: Pick<Partial<PricingControls>, 'remote_enabled' | 'native_cny_enabled' | 'deepseek_peak'>) {
  if (!status.value || saving.value) return
  if (patch.deepseek_peak && !canSavePeak.value) return
  saving.value = true
  revision++
  error.value = ''
  try {
    // Deliberately omit the calendar: switch changes cannot replay a stale map
    // or submit an unreviewed JSON draft. The backend preserves its latest map.
    const next = await updatePricingControls({ remote_enabled: status.value.remote_enabled, native_cny_enabled: status.value.native_cny_enabled, ...patch })
    if (disposed) return
    if (patch.deepseek_peak) {
      if (!samePolicy(next.deepseek_peak, patch.deepseek_peak)) {
        throw new Error(t('admin.settings.pricing.peakScope.missingReadback'))
      }
      modeDraft.value = undefined
      channelDraft.value = undefined
      groupDraft.value = undefined
    }
    applyStatus(next)
    await app.fetchPublicSettings(true)
    app.showSuccess(t('admin.settings.pricing.saved'))
  } catch (err) { const detail = message(err); await load(); error.value = detail }
  finally { saving.value = false }
}
async function saveCalendar() {
  if (!status.value || !calendarSupported.value || saving.value || !calendarDirty.value) return
  const parsed = parseDeepSeekCalendar(calendarDraft.value)
  if (!parsed.ok) { calendarError.value = t('admin.settings.pricing.calendar.errors.' + parsed.error, { value: parsed.value ?? '' }); return }
  saving.value = true
  revision++
  calendarError.value = ''
  try {
    const controls = { remote_enabled: status.value.remote_enabled, native_cny_enabled: status.value.native_cny_enabled, deepseek_holidays: parsed.calendar }
    const next = await holidayStepUp.run(() => updatePricingControls(controls))
    if (disposed) return
    // A malformed/older response is not proof that the submitted calendar took effect.
    if (next.deepseek_holidays === undefined || typeof next.deepseek_calendar_year_missing !== 'boolean' || !validateDeepSeekCalendar(next.deepseek_holidays).ok) throw new Error(t('admin.settings.pricing.calendar.missingReadback'))
    applyStatus(next, true)
    await app.fetchPublicSettings(true)
    app.showSuccess(t('admin.settings.pricing.calendar.saved'))
  } catch (err) {
    if (disposed || isStepUpCancelled(err)) return
    calendarError.value = isStepUpBlocked(err)
      ? t(stepUpBlockReason(err) === 'STEP_UP_ADMIN_API_KEY_FORBIDDEN' ? 'stepUp.adminApiKeyForbidden' : 'stepUp.notEnabled')
      : message(err)
  }
  finally { saving.value = false }
}
async function refresh() {
  if (!status.value?.remote_enabled || saving.value || refreshing.value) return
  refreshing.value = true
  const expected = ++revision
  error.value = ''
  try {
    await refreshPricing()
    if (disposed || expected !== revision) return
    const next = await getPricingControls()
    if (!disposed && expected === revision) applyStatus(next)
  } catch (err) { if (!disposed && expected === revision) error.value = message(err) }
  finally { refreshing.value = false }
}
let poll: ReturnType<typeof setInterval> | undefined
onMounted(async () => {
  await load()
  if (disposed) return
  poll = setInterval(async () => {
    if (saving.value || refreshing.value || !status.value?.remote_enabled || !status.value.native_cny_enabled) return
    const expected = revision
    try { const next = await getPricingControls(); if (!disposed && expected === revision && !saving.value) applyStatus(next) } catch { /* keep the last saved state and draft */ }
  }, 5000)
})
onUnmounted(() => { disposed = true; revision++; if (poll) clearInterval(poll) })
</script>
