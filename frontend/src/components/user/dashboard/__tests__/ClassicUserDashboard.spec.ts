import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { nextTick } from 'vue'
import { i18n, initI18n } from '@/i18n'
import { setClassic } from '@/composables/useInterface'
import DashboardView from '@/views/user/DashboardView.vue'

const api = vi.hoisted(() => ({
  getDashboardStats: vi.fn(), getDashboardSnapshotV2: vi.fn(), query: vi.fn(),
}))
const auth = vi.hoisted(() => ({
  user: { balance: 12.25, frozen_balance: 2.5 }, isSimpleMode: false, refreshUser: vi.fn(),
}))
vi.mock('@/api/usage', () => ({ usageAPI: api }))
vi.mock('@/api/user', () => ({ getMyPlatformQuotas: async () => ({ platform_quotas: [] }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
vi.mock('@/composables/useBatchImageAccess', () => ({
  useBatchImageAccess: () => ({ canUseBatchImage: { value: true } }),
}))
vi.mock('vue-chartjs', () => ({
  Doughnut: { name: 'Doughnut', props: ['data'], template: '<canvas />' },
  Line: { name: 'Line', props: ['data'], template: '<canvas />' },
}))

const summary = {
  active_api_keys: 1, total_api_keys: 2, today_requests: 3, total_requests: 4,
  today_actual_cost: 1.5, today_cost: 2, total_actual_cost: 4, total_cost: 5,
  today_tokens: 19, today_input_tokens: 12, today_output_tokens: 2, today_cache_read_tokens: 4, today_cache_creation_tokens: 1,
  total_tokens: 20, total_input_tokens: 13, total_output_tokens: 2, total_cache_read_tokens: 4, total_cache_creation_tokens: 1,
  rpm: 0, tpm: 0, average_duration_ms: 1200,
  by_platform: [{ platform: 'openai', total_actual_cost: 4, today_actual_cost: 1.5, total_requests: 4, total_tokens: 20 }],
}
const point = {
  requests: 4, input_tokens: 13, output_tokens: 2, cache_read_tokens: 4, cache_creation_tokens: 1,
  total_tokens: 20, actual_cost: 4, cost: 5,
}
const trend = [{ ...point, date: '2026-11-01' }]
const models = [{ ...point, model: 'model-one' }]
const t = i18n.global.t

async function mountPage() {
  const page = mount(DashboardView, {
    global: {
      plugins: [i18n],
      stubs: {
        AppLayout: { template: '<main><slot /></main>' }, RouterLink: RouterLinkStub,
        Select: true, DateRangePicker: true, Icon: true,
      },
    },
  })
  await flushPromises()
  return page
}

describe('Classic personal dashboard', () => {
  beforeAll(initI18n)
  beforeEach(() => {
    setClassic(true)
    auth.isSimpleMode = false
    auth.user = { balance: 12.25, frozen_balance: 2.5 }
    api.getDashboardStats.mockResolvedValue(summary)
    api.getDashboardSnapshotV2.mockResolvedValue({ trend, models })
    api.query.mockResolvedValue({ items: [{ ...point, id: 1, model: 'recent-one', created_at: '2026-11-01T09:00:00Z', actual_cost: 0.1, total_cost: 0.2 }] })
  })
  afterEach(() => {
    setClassic(false)
    vi.clearAllMocks()
  })

  it('shows the original cards, model token distribution, token trend, and quick actions using shared data', async () => {
    const page = await mountPage()
    expect(page.find('.gateway-dashboard').exists()).toBe(false)
    expect(page.findAll('.classic-stats > .card')).toHaveLength(8)
    expect(page.find('.portal-metrics').exists()).toBe(false)
    expect(page.find('.wallet-history').exists()).toBe(false)
    expect(page.get('.classic-stats').text()).toContain('12.25 Credit')
    expect(page.get('.classic-stats').text()).toContain('2.5000 Credit')
    expect(page.get('.classic-stats').text()).toContain('1.5000 Credit / 2.0000 Credit')
    expect(page.get('.classic-stats').text()).toContain('1.20s')
    expect(page.findAll('[data-platform="openai"]')).toHaveLength(1)
    expect(page.getComponent({ name: 'Doughnut' }).props('data').datasets[0].data).toEqual([20])
    expect(page.getComponent({ name: 'Line' }).props('data').datasets[0].data).toEqual([13])
    expect(page.get('tbody').findAll('td').map(cell => cell.text())).toEqual(['model-one', '4', '20', '4.0000 Credit', '5.0000 Credit'])
    expect(page.get('.classic-recent').text()).toContain('0.1000 Credit / 0.2000 Credit')
    expect(page.get('.classic-recent').text()).toContain('20 tokens')
    expect(page.text()).not.toContain('$')
    expect(page.get('nav').findAllComponents(RouterLinkStub).map(link => link.props('to'))).toEqual(['/keys', '/usage', '/batch-image', '/redeem'])
    setClassic(false)
    await nextTick()
    expect(page.find('.gateway-dashboard').exists()).toBe(true)
    expect(page.find('.classic-stats').exists()).toBe(false)
    expect(api.getDashboardSnapshotV2).toHaveBeenCalledTimes(1)
    page.unmount()
  })

  it('preserves the recorded charge and standard cost in both recent usage lists', async () => {
    api.query.mockResolvedValueOnce({ items: [{
      ...point, id: 1, model: 'small-cost', created_at: '2026-11-01T09:00:00Z',
      actual_cost: 0.00001234, total_cost: 0.00001987,
    }] })
    const page = await mountPage()
    expect(page.get('.classic-recent').text()).toContain('0.00001234 Credit / 0.00001987 Credit')
    setClassic(false)
    await nextTick()
    const recent = page.getComponent({ name: 'UserDashboardRecentUsage' })
    expect(recent.text()).toContain('0.00001234 Credit / 0.00001987 Credit')
    page.unmount()
  })

  it.each(['.classic-stats', '.portal-metrics'])('keeps small nonzero balances and usage visible in %s', async selector => {
    setClassic(selector === '.classic-stats')
    auth.user = { balance: 0.004, frozen_balance: 0.0000123 }
    api.getDashboardStats.mockResolvedValueOnce({ ...summary, today_actual_cost: 0.0000234, today_cost: 0.0000345 })
    const page = await mountPage()
    const cards = page.get(selector).text()
    expect(cards).toContain('0.004000 Credit')
    expect(cards).toContain('0.0000123 Credit')
    expect(cards).toContain('0.0000234 Credit / 0.0000345 Credit')
    page.unmount()
  })

  it('shows small charges in the portal range totals and model distribution', async () => {
    setClassic(false)
    const costs = { actual_cost: 0.0000123, cost: 0.0000345 }
    api.getDashboardSnapshotV2.mockResolvedValueOnce({
      trend: [{ ...trend[0], ...costs }], models: [{ ...models[0], ...costs }],
    })
    const page = await mountPage()
    const board = page.getComponent({ name: 'UserDashboardCharts' })
    expect(board.get('[aria-label="' + t('dashboard.trendTitle') + '"]').text()).toContain('0.0000123 Credit')
    expect(board.get('tbody').text()).toContain('0.0000123 Credit')
    expect(board.get('tbody').text()).toContain('0.0000345 Credit')
    page.unmount()
  })

  it('preserves verified zeroes, hides missing summaries, and isolates unavailable chart sections', async () => {
    api.getDashboardStats.mockResolvedValueOnce({ ...summary, total_actual_cost: null, total_cost: null, total_tokens: null, average_duration_ms: null, by_platform: [] })
    api.getDashboardSnapshotV2.mockResolvedValueOnce({ models, section_errors: { trend: 'usage_stats_incomplete' } })
      .mockResolvedValueOnce({ trend, section_errors: { models: 'failed' } })
    const page = await mountPage()
    const cards = page.get('.classic-stats').text()
    expect(cards).toContain(t('usageStatsIncomplete.short'))
    expect(cards).not.toContain('0.0000 Credit')
    expect(cards).not.toContain('0ms')
    expect(cards).toContain('0 RPM')
    expect(page.findComponent({ name: 'Line' }).exists()).toBe(false)
    expect(page.findComponent({ name: 'Doughnut' }).exists()).toBe(true)
    expect(page.find('[data-testid="usage-stats-incomplete"]').exists()).toBe(true)
    page.getComponent({ name: 'Select' }).vm.$emit('update:modelValue', 'hour')
    await flushPromises()
    expect(api.getDashboardSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({ granularity: 'hour' }))
    expect(page.findComponent({ name: 'Line' }).exists()).toBe(true)
    expect(page.findComponent({ name: 'Doughnut' }).exists()).toBe(false)
    expect(page.get('[role="alert"]').text()).toContain(t('dashboard.chartFailed'))
    expect(api.query).toHaveBeenCalledTimes(1)
    page.unmount()
  })

  it('keeps the verified balance and recent usage when summaries and charts are unavailable', async () => {
    const report = vi.spyOn(console, 'error').mockImplementation(() => {})
    api.getDashboardStats.mockRejectedValueOnce(new Error('stats failed'))
    api.getDashboardSnapshotV2.mockRejectedValueOnce({ code: 'USAGE_STATS_INCOMPLETE' })
    const page = await mountPage()
    expect(page.get('[role="alert"]').text()).toContain(t('usage.statsUnavailable'))
    expect(page.get('.classic-stats').text()).toContain('12.25 Credit')
    expect(page.find('[data-testid="usage-stats-incomplete"]').exists()).toBe(true)
    expect(page.find('canvas').exists()).toBe(false)
    expect(page.get('.classic-recent').text()).toContain('recent-one')
    page.unmount()
    report.mockRestore()
  })

  it('binds the chosen range to recent records and hides restricted simple-mode links', async () => {
    auth.isSimpleMode = true
    const page = await mountPage()
    const picker = page.getComponent({ name: 'DateRangePicker' })
    picker.vm.$emit('update:startDate', '2026-11-01')
    picker.vm.$emit('update:endDate', '2026-11-02')
    await flushPromises()
    expect(api.query).toHaveBeenLastCalledWith({ start_date: '2026-11-01', end_date: '2026-11-02', page: 1, page_size: 5 })
    expect(page.get('.classic-recent').text()).toContain('2026-11-01')
    expect(page.findAllComponents(RouterLinkStub).map(link => link.props('to'))).toEqual(['/keys'])
    expect(page.text()).not.toContain('12.25 Credit')
    await page.get('button.btn-secondary').trigger('click')
    await flushPromises()
    expect(api.getDashboardStats).toHaveBeenCalledTimes(2)
    page.unmount()
  })
})
