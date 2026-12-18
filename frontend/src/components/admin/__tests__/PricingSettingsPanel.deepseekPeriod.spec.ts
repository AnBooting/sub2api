import { beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach } from 'vitest'
import PricingSettingsPanel from '../PricingSettingsPanel.vue'

const api = vi.hoisted(() => ({ get: vi.fn(), update: vi.fn(), refresh: vi.fn(), holidays: vi.fn(), stepUp: vi.fn((action: () => Promise<unknown>) => action()) }))
vi.mock('@/composables/useStepUp', () => ({ useStepUp: () => ({ run: api.stepUp }), isStepUpCancelled: () => false, isStepUpBlocked: () => false, stepUpBlockReason: () => '' }))
const listChannels = vi.hoisted(() => vi.fn())
vi.mock('@/api/admin/channels', () => ({ list: listChannels }))
const listGroups = vi.hoisted(() => vi.fn())
vi.mock('@/api/admin/groups', () => ({ getAllIncludingInactive: listGroups }))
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
  listGroups.mockResolvedValue([])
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

describe('DeepSeek 峰谷计费范围', () => {
  const mode = '[data-testid="deepseek-peak-mode"]'
  const save = '[data-testid="deepseek-peak-save"]'
  const alpha = '[data-testid="deepseek-channel-9"]'
  const beta = '[data-testid="deepseek-channel-12"]'
  const saved = { deepseek_peak: { mode: 'selected', channel_ids: [9] } }
  const list = { items: [{ id: 9, name: 'Alpha' }, { id: 12, name: 'Beta' }], total: 2 }

  it('旧服务未返回策略时不提供编辑，也不加载渠道', async () => {
    const wrapper = await mountPanel()
    expect(wrapper.find(mode).exists()).toBe(false)
    expect(listChannels).not.toHaveBeenCalled()
  })

  it('默认仅官方价，分页加载后才允许指定非空渠道，切换范围不改人民币开关', async () => {
    listChannels.mockResolvedValueOnce({ items: list.items.slice(0, 1), total: 2 })
      .mockResolvedValueOnce({ items: list.items.slice(1), total: 2 })
    api.update.mockImplementation(async patch => ({ ...initial, ...patch }))
    const wrapper = await mountPanel({ deepseek_peak: { mode: 'official' } })
    expect(wrapper.get<HTMLSelectElement>(mode).element.value).toBe('official')
    expect(listChannels).not.toHaveBeenCalled()
    expect(wrapper.get<HTMLButtonElement>(save).element.disabled).toBe(true)
    await wrapper.get(mode).setValue('selected')
    await flushPromises()
    expect(listChannels).toHaveBeenNthCalledWith(2, 2, 100)
    expect(wrapper.get<HTMLButtonElement>(save).element.disabled).toBe(true)
    await wrapper.get(beta).setValue(true)
    await wrapper.get(save).trigger('click')
    await flushPromises()
    expect(api.update).toHaveBeenCalledWith({
      remote_enabled: true, native_cny_enabled: false, deepseek_peak: { mode: 'selected', channel_ids: [12] }
    })
    for (const value of ['all', 'off', 'official']) {
      await wrapper.get(mode).setValue(value)
      await wrapper.get(save).trigger('click')
      await flushPromises()
      expect(api.update).toHaveBeenLastCalledWith({
        remote_enabled: true, native_cny_enabled: false, deepseek_peak: { mode: value }
      })
    }
  })

  it('可同时保存渠道和不同平台的分组，也可以只保存分组', async () => {
    listChannels.mockResolvedValue(list)
    listGroups.mockResolvedValue([{ id: 17, name: 'OpenAI Relay', platform: 'openai' }])
    api.update.mockImplementation(async patch => ({ ...initial, ...patch }))
    const wrapper = await mountPanel(saved)
    const group = '[data-testid="deepseek-group-17"]'
    expect(wrapper.get<HTMLInputElement>(alpha).element.checked).toBe(true)
    await wrapper.get(group).setValue(true)
    await wrapper.get(save).trigger('click')
    await flushPromises()
    expect(api.update.mock.calls[0][0].deepseek_peak).toEqual({ mode: 'selected', channel_ids: [9], group_ids: [17] })
    expect(wrapper.get<HTMLInputElement>(group).element.checked).toBe(true)
    await wrapper.get(alpha).setValue(false)
    await wrapper.get(save).trigger('click')
    await flushPromises()
    expect(api.update.mock.calls[1][0].deepseek_peak).toEqual({ mode: 'selected', group_ids: [17] })
  })

  it('回显已有选择，独立开关和模式切换保留草稿，确认关闭后才隐藏档位', async () => {
    listChannels.mockResolvedValue(list)
    const state = { ...saved, deepseek_current_period: { state: 'peak' } }
    api.update.mockImplementation(async patch => ({ ...initial, ...state, ...patch }))
    const wrapper = await mountPanel(state)
    expect(wrapper.get<HTMLInputElement>(alpha).element.checked).toBe(true)
    await wrapper.get(beta).setValue(true)
    await wrapper.get('[data-testid="remote-pull-toggle"]').setValue(false)
    await flushPromises()
    expect(api.update).toHaveBeenCalledWith({ remote_enabled: false, native_cny_enabled: false })
    await wrapper.get(mode).setValue('all')
    await wrapper.get(mode).setValue('selected')
    await flushPromises()
    expect(wrapper.get<HTMLInputElement>(alpha).element.checked).toBe(true)
    expect(wrapper.get<HTMLInputElement>(beta).element.checked).toBe(true)
    await wrapper.get(mode).setValue('off')
    expect(wrapper.find('[data-testid="deepseek-period"]').exists()).toBe(true)
    await wrapper.get(save).trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="deepseek-period"]').exists()).toBe(false)
  })

  it('刷新读到外部策略变更时保留当前选择草稿', async () => {
    listChannels.mockResolvedValue(list)
    const wrapper = await mountPanel(saved)
    await wrapper.get(beta).setValue(true)
    api.get.mockResolvedValueOnce({ ...initial, deepseek_peak: { mode: 'off' } })
    await wrapper.get('[data-testid="refresh-pricing"]').trigger('click')
    await flushPromises()
    expect(wrapper.get<HTMLSelectElement>(mode).element.value).toBe('selected')
    expect(wrapper.get<HTMLInputElement>(alpha).element.checked).toBe(true)
    expect(wrapper.get<HTMLInputElement>(beta).element.checked).toBe(true)
    expect(api.update).not.toHaveBeenCalled()
  })

  it('渠道空列表和分页失败时不能保存指定范围，重试恢复原选择', async () => {
    listChannels.mockResolvedValueOnce({ items: [], total: 0 })
      .mockResolvedValueOnce({ items: list.items.slice(1), total: 2 })
      .mockRejectedValueOnce(new Error('page failed')).mockResolvedValueOnce(list)
    const retry = '[data-testid="deepseek-channel-retry"]'
    const wrapper = await mountPanel(saved)
    expect(wrapper.text()).toContain('admin.settings.pricing.peakScope.empty')
    expect(wrapper.get<HTMLButtonElement>(save).element.disabled).toBe(true)
    await wrapper.get(retry).trigger('click')
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('admin.settings.pricing.peakScope.loadFailed')
    expect(wrapper.find(beta).exists()).toBe(false)
    expect(wrapper.get<HTMLButtonElement>(save).element.disabled).toBe(true)
    await wrapper.get(retry).trigger('click')
    await flushPromises()
    expect(wrapper.get<HTMLInputElement>(alpha).element.checked).toBe(true)
    expect(api.update).not.toHaveBeenCalled()
  })

  it('不静默丢弃缺失渠道，明确移除后可以保存新选择', async () => {
    listChannels.mockResolvedValue({ items: list.items.slice(1), total: 1 })
    api.update.mockImplementation(async patch => ({ ...initial, ...patch }))
    const wrapper = await mountPanel(saved)
    await wrapper.get(beta).setValue(true)
    expect(wrapper.get<HTMLButtonElement>(save).element.disabled).toBe(true)
    await wrapper.get('[data-testid="deepseek-channel-remove-9"]').trigger('click')
    await wrapper.get(save).trigger('click')
    await flushPromises()
    expect(api.update.mock.calls[0][0].deepseek_peak).toEqual({ mode: 'selected', channel_ids: [12] })
  })

  it('保存失败或返回策略不符时保留勾选并且不提示成功', async () => {
    listChannels.mockResolvedValue(list)
    api.update.mockRejectedValueOnce(new Error('save failed')).mockResolvedValueOnce({ ...initial, ...saved })
    const wrapper = await mountPanel(saved)
    await wrapper.get(beta).setValue(true)
    for (let attempt = 0; attempt < 2; attempt++) {
      await wrapper.get(save).trigger('click')
      await flushPromises()
      expect(wrapper.get<HTMLInputElement>(beta).element.checked).toBe(true)
      expect(app.showSuccess).not.toHaveBeenCalled()
    }
    expect(api.update).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('admin.settings.pricing.peakScope.missingReadback')
  })
})
