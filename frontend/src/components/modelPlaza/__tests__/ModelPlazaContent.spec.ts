import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import type { ModelPlazaResponse, PlazaModel } from '@/api/modelPlaza'
import PlazaModelCard from '../PlazaModelCard.vue'
import ModelPlazaContent from '../ModelPlazaContent.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isAuthenticated: true }),
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copied: false, copyToClipboard: vi.fn() }),
}))

const response: ModelPlazaResponse = {
  description: '',
  groups: [
    {
      id: 1,
      name: 'Standard',
      description: '',
      platform: 'openai',
      subscription_type: 'standard',
      rate_multiplier: 1,
      peak_rate_enabled: false,
      peak_start: '',
      peak_end: '',
      peak_rate_multiplier: 1,
      is_exclusive: false,
      image_rate_independent: false,
      image_rate_multiplier: 1,
      video_rate_independent: false,
      video_rate_multiplier: 1,
      long_context_pricing_enabled: false,
      models: [],
    },
  ],
}

function mountContent(data = response) {
  return mount(ModelPlazaContent, {
    props: { response: data, loading: false, error: false },
    global: {
      stubs: {
        PlazaFilterBar: true,
        PlazaGroupSection: true,
        Icon: true,
      },
    },
  })
}

describe('ModelPlazaContent source price note', () => {
  it('explains that the table shows source-currency prices, not the Credit balance', () => {
    const wrapper = mountContent()

    expect(wrapper.get('[data-testid="model-plaza-source-price-note"]').text()).toBe(
      'modelPlaza.sourcePriceNote',
    )
    wrapper.unmount()
  })
})

describe('ModelPlazaContent model cards', () => {
  const group = response.groups[0]
  const model: PlazaModel = {
    name: 'shared-model', platform: 'openai', official_pricing: null,
    pricing: {
      billing_mode: 'token', input_price: 0.000003, output_price: 0.000015,
      cache_write_price: null, cache_read_price: null, image_input_price: null,
      image_output_price: null, per_request_price: null, intervals: [],
    },
  }

  it('merges only identical platform/name pairs and previews the first matching group by user rate', async () => {
    const wrapper = mountContent({ description: '', groups: [
      { ...group, models: [model, { ...model, platform: 'gemini' }] },
      { ...group, id: 2, name: 'Personal', rate_multiplier: 2, user_rate_multiplier: 0.4, models: [model] },
    ] })
    const cards = wrapper.findAllComponents(PlazaModelCard)
    expect(cards).toHaveLength(2)
    expect(cards[0].props('groups').map(g => g.id)).toEqual([2, 1])
    expect(cards[0].props('groups')[1].models).toEqual([model])
    expect(cards[0].text()).toContain('$1.20')
    expect(cards[0].text()).toContain('$6.00')
    const search = wrapper.get('input[type="search"]')
    await search.setValue('  StAndard ')
    expect(wrapper.getComponent(PlazaModelCard).props('groups')).toHaveLength(1)
    expect(wrapper.getComponent(PlazaModelCard).text()).toContain('$3.00')
    await search.setValue('unknown')
    expect(wrapper.text()).toContain('modelPlaza.noSearchResult')
    await wrapper.get('button.text-signal').trigger('click')
    expect(wrapper.findAllComponents(PlazaModelCard)).toHaveLength(2)
    wrapper.unmount()
  })

  it('does not display a missing price as free', () => {
    const wrapper = mountContent({ description: '', groups: [{ ...group, models: [{ ...model, pricing: null }] }] })
    const card = wrapper.getComponent(PlazaModelCard)
    expect(card.text()).toContain('modelPlaza.detail.noPricing')
    expect(card.text()).not.toContain('$0')
    wrapper.unmount()
  })

  it('shows a cache-write-only quote as a configured price', () => {
    const pricing = { ...model.pricing!, input_price: null, output_price: null, cache_write_price: 0.000002 }
    const wrapper = mountContent({ description: '', groups: [{ ...group, models: [{ ...model, pricing }] }] })
    const card = wrapper.getComponent(PlazaModelCard)
    expect(card.text()).toContain('modelPlaza.cacheWrite')
    expect(card.text()).toContain('$2.00')
    wrapper.unmount()
  })

  it('uses the independent video rate instead of the user rate and quotes seconds', () => {
    const wrapper = mountContent({ description: '', groups: [{
      ...group, user_rate_multiplier: 0.4, video_rate_independent: true, video_rate_multiplier: 0.25,
      models: [{ ...model, pricing: { ...model.pricing!, billing_mode: 'video', per_request_price: 0.24 } }],
    }] })
    const card = wrapper.getComponent(PlazaModelCard)
    expect(card.text()).toContain('$0.06')
    expect(card.text()).toContain('availableChannels.pricing.unitPerSecond')
    expect(card.text()).toContain('0.25×')
    wrapper.unmount()
  })
  it('shows reference prices without a fake group or a charge multiplier when no groups are available', async () => {
    const wrapper = mountContent({ description: '', groups: [], reference_models: [
      { ...model, pricing: { ...model.pricing!, currency: 'CNY' } }
    ] })
    expect(wrapper.text()).toContain('¥3.00')
    expect(wrapper.text()).not.toContain('modelPlaza.details')
    await wrapper.get('input[type="search"]').setValue('unknown')
    expect(wrapper.text()).toContain('modelPlaza.noSearchResult')
    await wrapper.setProps({ error: true })
    await wrapper.get('[role="alert"] button').trigger('click')
    expect(wrapper.emitted('retry')).toHaveLength(1)
    wrapper.unmount()
  })

  it('quotes image tokens per million without labeling them as a per-image price', () => {
    const wrapper = mountContent({ description: '', groups: [], reference_models: [
      { ...model, pricing: { ...model.pricing!, input_price: null, output_price: null, image_output_price: 0.00003 } }
    ] })
    const card = wrapper.getComponent(PlazaModelCard).text()
    expect(card).toContain('$30.00')
    expect(card).toContain('modelPlaza.tokenUnit')
    expect(card).not.toContain('modelPlaza.detail.noPricing')
    expect(card).not.toContain('modelPlaza.table.perImage')
    wrapper.unmount()
  })

  it('filters a mixed group by its actual model platform and independent image rate', async () => {
    const image = { ...model, name: 'nano-banana-pro', platform: 'gemini', pricing: {
      ...model.pricing!, billing_mode: 'image' as const, per_request_price: 0.085,
    } }
    const wrapper = mountContent({ description: '', groups: [{ ...group, platform: 'composite',
      user_rate_multiplier: 0.4, image_rate_independent: true, image_rate_multiplier: 2, models: [model, image] }] })
    const bar = wrapper.getComponent({ name: 'PlazaFilterBar' })
    bar.vm.$emit('update:platform', 'gemini')
    bar.vm.$emit('update:rate', 2)
    await wrapper.vm.$nextTick()
    expect(wrapper.findAllComponents(PlazaModelCard)).toHaveLength(1)
    expect(wrapper.text()).toContain('nano-banana-pro')
    expect(wrapper.text()).toContain('$0.17')
    wrapper.unmount()
  })
})
