import { beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach } from 'vitest'
import PricingSettingsPanel from '../PricingSettingsPanel.vue'

const api = vi.hoisted(() => ({ get: vi.fn(), update: vi.fn(), refresh: vi.fn(), holidays: vi.fn(), stepUp: vi.fn((action: () => Promise<unknown>) => action()) }))
vi.mock('@/composables/useStepUp', () => ({ useStepUp: () => ({ run: api.stepUp }), isStepUpCancelled: () => false, isStepUpBlocked: () => false, stepUpBlockReason: () => '' }))
vi.mock('@/components/auth/TotpStepUpDialog.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/api/admin/pricing', () => ({ getPricingControls: api.get, updatePricingControls: api.update, refreshPricing: api.refresh, updateDeepseekHolidays: api.holidays }))
const app = vi.hoisted(() => ({ fetchPublicSettings: vi.fn(), showSuccess: vi.fn() }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key
  })
}))
vi.mock('@/stores/app', () => ({ useAppStore: () => app }))
vi.mock('@/utils/format', () => ({ formatDateTime: (value: string) => value }))
enableAutoUnmount(afterEach)

const initial = {
  remote_enabled: true,
  native_cny_enabled: false,
  usd_model_count: 10,
  cny_model_count: 0,
  usd_last_updated: '',
  cny_last_updated: '',
  cny_error: ''
}

const mountPanel = async (overrides: Record<string, unknown> = {}) => {
  api.get.mockResolvedValue({ ...initial, ...overrides })
  const wrapper = mount(PricingSettingsPanel)
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.resetAllMocks()
  api.stepUp.mockImplementation((action) => action())
  app.fetchPublicSettings.mockResolvedValue(undefined)
})

describe('DeepSeek 官方峰谷当前档位', () => {
  it('后端没有这个字段时不显示这一块', async () => {
    const wrapper = await mountPanel()
    expect(wrapper.find('[data-testid="deepseek-period"]').exists()).toBe(false)
  })

  it('显示服务端给的档位文案、倍率与下一档切换时间', async () => {
    const wrapper = await mountPanel({
      deepseek_current_period: {
        state: 'peak',
        label: '官方高峰时段',
        timezone: 'Asia/Shanghai',
        multiplier: 2,
        next_switch_at: '2026-10-21T11:00:00+08:00'
      }
    })
    const section = wrapper.get('[data-testid="deepseek-period"]')
    expect(section.text()).toContain('官方高峰时段')
    expect(wrapper.get('[data-testid="deepseek-period-multiplier"]').text()).toContain('2')
    const next = wrapper.get('[data-testid="deepseek-period-next-switch"]').text()
    expect(next).toContain('2026-10-21 11:00')
    expect(next).toContain('Asia/Shanghai')
  })

  it('当年假日日历缺失时给出提示', async () => {
    const wrapper = await mountPanel({
      deepseek_current_period: { state: 'valley', label: '谷价时段' },
      deepseek_calendar_year_missing: true
    })
    expect(wrapper.find('[data-testid="deepseek-period-year-missing"]').exists()).toBe(true)
  })

  it('日历已维护时不显示缺失提示', async () => {
    const wrapper = await mountPanel({
      deepseek_current_period: { state: 'valley', label: '谷价时段' },
      deepseek_calendar_year_missing: false
    })
    expect(wrapper.find('[data-testid="deepseek-period-year-missing"]').exists()).toBe(false)
  })

  it('切换时间缺失时不显示切换行', async () => {
    const wrapper = await mountPanel({
      deepseek_current_period: { state: 'valley', label: '谷价时段' }
    })
    expect(wrapper.find('[data-testid="deepseek-period-next-switch"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="deepseek-period"]').exists()).toBe(true)
  })
})

const channels = vi.hoisted(() => vi.fn())
vi.mock('@/api/admin/channels', () => ({ list: channels }))

describe('DeepSeek 峰谷计费范围', () => {
  it('回显已选渠道，单独保存人民币开关时保留范围草稿，关闭后隐藏档位', async () => {
    channels.mockResolvedValue({ items: [{ id: 9, name: 'Alpha' }, { id: 12, name: 'Beta' }], total: 2 })
    const saved = {
      deepseek_peak: { mode: 'selected', channel_ids: [9] },
      deepseek_current_period: { state: 'peak', label: '高峰' }
    }
    api.update.mockImplementation(async (patch) => ({ ...initial, ...saved, ...patch }))
    const wrapper = await mountPanel(saved)
    expect(wrapper.get<HTMLInputElement>('[data-testid="deepseek-channel-9"]').element.checked).toBe(true)
    await wrapper.get('[data-testid="deepseek-channel-12"]').setValue(true)
    await wrapper.get('[data-testid="native-cny-toggle"]').setValue(true)
    await flushPromises()
    expect(api.update).toHaveBeenCalledWith({ remote_enabled: true, native_cny_enabled: true })
    expect(wrapper.get<HTMLInputElement>('[data-testid="deepseek-channel-12"]').element.checked).toBe(true)
    expect(wrapper.find('[data-testid="deepseek-period"]').exists()).toBe(true)
    await wrapper.get('[data-testid="deepseek-peak-mode"]').setValue('off')
    await wrapper.get('[data-testid="deepseek-peak-save"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="deepseek-period"]').exists()).toBe(false)
  })

  it('指定渠道须勾选，保存后可以切到全部渠道或关闭，不改人民币开关', async () => {
    channels.mockResolvedValueOnce({ items: [{ id: 9, name: 'Alpha' }], total: 2 })
      .mockResolvedValueOnce({ items: [{ id: 12, name: 'Beta' }], total: 2 })
    api.update.mockImplementation(async (value) => ({ ...initial, ...value }))
    const wrapper = await mountPanel({ deepseek_peak: { mode: 'official' } })
    const mode = wrapper.get('[data-testid="deepseek-peak-mode"]')
    const save = wrapper.get('[data-testid="deepseek-peak-save"]')
    await mode.setValue('selected')
    await flushPromises()
    expect(save.attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('Beta')
    await wrapper.get('[data-testid="deepseek-channel-12"]').setValue(true)
    await save.trigger('click')
    await flushPromises()
    expect(api.update).toHaveBeenLastCalledWith({ remote_enabled: true, native_cny_enabled: false, deepseek_peak: { mode: 'selected', channel_ids: [12] } })
    for (const value of ['all', 'off']) {
      await mode.setValue(value)
      await save.trigger('click')
      await flushPromises()
      expect(api.update).toHaveBeenLastCalledWith({ remote_enabled: true, native_cny_enabled: false, deepseek_peak: { mode: value } })
    }
    expect(wrapper.find('[data-testid="deepseek-channel-12"]').exists()).toBe(false)
  })
})
