import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import PricingEntryCard from '../PricingEntryCard.vue'
import type { PricingFormEntry } from '../types'
import channelsAPI from '@/api/admin/channels'

vi.mock('@/api/admin/channels', () => ({
  default: { getModelDefaultPricing: vi.fn() },
}))

vi.mock('vue-i18n', async importOriginal => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))

const getModelDefaultPricing = vi.mocked(channelsAPI.getModelDefaultPricing)

function createEntry(models: string[] = []): PricingFormEntry {
  return {
    models,
    billing_mode: 'token',
    input_price: null,
    output_price: null,
    cache_write_price: null,
    cache_read_price: null,
    fast_multiplier: null,
    flex_multiplier: null,
    ultrafast_multiplier: null,
    reasoning_effort_multipliers: null,
    image_input_price: null,
    image_output_price: null,
    per_request_price: null,
    intervals: [],
    time_pricing: {
      timezone: 'Asia/Shanghai',
      weekdays_only: false,
      periods: [],
    },
  }
}

function addModels(entry: PricingFormEntry, models: string[]) {
  const wrapper = shallowMount(PricingEntryCard, { props: { entry } })
  wrapper.findComponent({ name: 'ModelTagInput' }).vm.$emit('update:models', models)
  // Mirror the parent's synchronous write-back of the model selection.
  void wrapper.setProps({ entry: wrapper.emitted('update')![0][0] as PricingFormEntry })
  return wrapper
}

const emittedEntries = (wrapper: ReturnType<typeof shallowMount>) =>
  (wrapper.emitted('update') ?? []).map(e => e[0] as PricingFormEntry)

describe('PricingEntryCard default price auto-fill', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getModelDefaultPricing.mockResolvedValue({ found: true, input_price: 3e-6, output_price: 15e-6 })
  })

  it('shows native CNY without freezing a manual price', async () => {
    getModelDefaultPricing.mockResolvedValue({ found: true, native_cny: true, currency: 'CNY', snapshot_ready: false,
      input_price: 1e-6, output_price: 4e-6, cache_read_price: 2e-8, cache_write_price: null })
    const wrapper = addModels({ ...createEntry(), ultrafast_multiplier: 1.5 }, ['deepseek-flash-latest'])
    await flushPromises()
    const entry = emittedEntries(wrapper).at(-1)!
    expect(entry).toMatchObject({ input_price: null, cache_write_price: null, ultrafast_multiplier: 1.5, nativePreview: { currency: 'CNY' } })
    await wrapper.setProps({ entry })
    expect(wrapper.text()).toContain('¥1')
    expect(wrapper.text()).toContain('¥4')
    expect(wrapper.text()).toContain('¥0.02')
  })

  it('does not fill timed entries or incomplete static prices', async () => {
    const entry = createEntry()
    entry.time_pricing.periods.push({ start_time: '08:00:00', end_time: '10:00:00', multiplier: 2 })
    addModels(entry, ['timed'])
    expect(getModelDefaultPricing).not.toHaveBeenCalled()
    getModelDefaultPricing.mockResolvedValue({ found: true, input_price: 1e-6 })
    const wrapper = addModels(createEntry(), ['partial'])
    await flushPromises()
    expect(emittedEntries(wrapper).at(-1)?.input_price).toBeNull()
    expect(wrapper.get('[role=alert]').text()).toContain('autoPricingMissing')
  })

  it.each(['manual', 'removed'] as const)('discards a late quote after a %s edit', async change => {
    let resolvePrice!: (price: { found: boolean, input_price: number, output_price: number }) => void
    getModelDefaultPricing.mockReturnValue(new Promise(resolve => { resolvePrice = resolve }))
    const wrapper = addModels(createEntry(), ['example-model'])
    await flushPromises()
    expect(getModelDefaultPricing).toHaveBeenCalledWith('example-model')
    const selected = emittedEntries(wrapper)[0]
    const entry = change === 'manual' ? { ...selected, input_price: '0' } : createEntry()
    // Queue the response and the parent edit in the same tick.
    resolvePrice({ found: true, input_price: 3e-6, output_price: 15e-6 })
    await wrapper.setProps({ entry })
    await flushPromises()
    expect(emittedEntries(wrapper)).toHaveLength(1)
  })

  it('auto-fills the default price when a model is added to an empty entry', async () => {
    const wrapper = addModels(createEntry(), ['claude-opus-4-8'])
    await flushPromises()

    expect(getModelDefaultPricing).toHaveBeenCalledTimes(1)
    expect(getModelDefaultPricing).toHaveBeenCalledWith('claude-opus-4-8')
    expect(emittedEntries(wrapper).at(-1)).toMatchObject({
      models: ['claude-opus-4-8'],
      input_price: 3,
      output_price: 15,
    })
  })

  it('does not overwrite prices when appending a model to an entry that already has one', async () => {
    const entry = createEntry(['claude-opus-4-7'])
    const wrapper = addModels(entry, ['claude-opus-4-7', 'claude-opus-4-8'])
    await flushPromises()

    expect(getModelDefaultPricing).not.toHaveBeenCalled()
    expect(emittedEntries(wrapper).at(-1)).toMatchObject({
      models: ['claude-opus-4-7', 'claude-opus-4-8'],
    })
    for (const emitted of emittedEntries(wrapper)) {
      expect(emitted.input_price).toBeNull()
      expect(emitted.output_price).toBeNull()
      expect(emitted.cache_write_price).toBeNull()
      expect(emitted.cache_read_price).toBeNull()
    }
  })

  it('does not auto-fill a shared price when several models are added to an empty entry at once', async () => {
    const wrapper = addModels(createEntry(), ['claude-opus-4-7', 'claude-opus-4-8'])
    await flushPromises()

    expect(getModelDefaultPricing).not.toHaveBeenCalled()
    expect(emittedEntries(wrapper).at(-1)).toMatchObject({
      models: ['claude-opus-4-7', 'claude-opus-4-8'],
      input_price: null,
      output_price: null,
    })
  })

  it('keeps manual prices untouched when a model is appended', async () => {
    const entry = { ...createEntry(['claude-opus-4-7']), input_price: '1.5' }
    const wrapper = addModels(entry, ['claude-opus-4-7', 'claude-opus-4-8'])
    await flushPromises()

    expect(getModelDefaultPricing).not.toHaveBeenCalled()
    for (const emitted of emittedEntries(wrapper)) {
      expect(emitted.input_price).toBe('1.5')
    }
  })
})
