import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh'
import UserDashboard from '@/views/user/DashboardView.vue'
import AdminDashboard from '@/views/admin/DashboardView.vue'

vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
afterAll(() => vi.unstubAllGlobals())
enableAutoUnmount(afterEach)

const api = vi.hoisted(() => ({
  getDashboardStats: vi.fn(), getDashboardSnapshotV2: vi.fn(),
  query: vi.fn(), getMyPlatformQuotas: vi.fn(), getSnapshotV2: vi.fn(),
  getUserUsageTrend: vi.fn(), getUserSpendingRanking: vi.fn()
}))
const auth = vi.hoisted(() => ({ user: { balance: 1234.56 }, isSimpleMode: false, refreshUser: vi.fn() }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: vi.fn() }) }))
vi.mock('@/api/usage', () => ({ usageAPI: api }))
vi.mock('@/api/user', () => ({ getMyPlatformQuotas: api.getMyPlatformQuotas }))
vi.mock('@/api/admin', () => ({ adminAPI: { dashboard: api } }))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('vue-chartjs', () => ({ Line: { template: '<canvas />' }, Doughnut: { template: '<canvas />' } }))

function options() {
  const pinia = createPinia()
  setActivePinia(pinia)
  return { global: {
    plugins: [pinia, createI18n({ legacy: false, locale: 'zh', messages: { zh } })],
    stubs: {
      AppLayout: { props: { portal: Boolean }, template: '<main :data-portal="portal"><slot /></main>' },
      RouterLink: { props: ['to'], template: '<a :href="to"><slot /></a>' },
      Icon: true, LoadingSpinner: true, DateRangePicker: true, Select: true,
      TokenUsageTrend: true, UserDashboardCharts: true
    }
  } }
}

beforeEach(() => {
  vi.resetAllMocks()
  auth.isSimpleMode = false
  api.getDashboardStats.mockResolvedValue({ total_requests: 24 })
  api.getDashboardSnapshotV2.mockResolvedValue({ models: [], trend: [], groups: [] })
  api.query.mockResolvedValue({ items: [] })
  api.getMyPlatformQuotas.mockResolvedValue({ platform_quotas: [] })
  api.getUserUsageTrend.mockResolvedValue({ trend: [] })
  api.getUserSpendingRanking.mockResolvedValue({ ranking: [] })
})
afterEach(() => vi.restoreAllMocks())

describe('Portal dashboards', () => {
  it('renders four-digit balances as Credit, not an invalid numeric placeholder', async () => {
    const w = mount(UserDashboard, options())
    await flushPromises()
    expect(w.text()).toContain('1234.56 Credit')
  })

  it('keeps large Credit amounts readable in the admin overview and responsive distribution rows', async () => {
    api.getSnapshotV2.mockResolvedValueOnce({
      stats: { total_actual_cost: 2431.56, today_actual_cost: 1234.56 },
      trend: [], models: [{ model: 'm1', total_tokens: 1000, requests: 10, actual_cost: 1512.5, cost: 2012.5 }]
    })
    const w = mount(AdminDashboard, options())
    await flushPromises()
    expect(w.text()).toContain('2431.56 Credit')
    expect(w.text()).toContain('1234.56 Credit')
    const row = w.get('.model-table tbody tr')
    expect(row.get('button').attributes('aria-expanded')).toBe('false')
    expect(row.text()).toContain('1512.50 Credit')
    expect(row.text()).toContain('2012.50 Credit')
    expect(row.findAll('td[data-label]')).toHaveLength(5)
  })

  it('uses only the most recent range after an earlier response arrives late', async () => {
    let resolveOld!: (data: { items: unknown[] }) => void
    const row = { id: 2, model: 'new-model', created_at: '2026-12-01T08:00:00Z', input_tokens: 1, output_tokens: 0, actual_cost: 0, total_cost: 0 }
    api.query.mockReturnValueOnce(new Promise(resolve => { resolveOld = resolve }))
      .mockResolvedValueOnce({ items: [row] })
    const w = mount(UserDashboard, options())
    await flushPromises()
    const charts = w.getComponent({ name: 'UserDashboardCharts' })
    charts.vm.$emit('update:startDate', '2026-12-01')
    charts.vm.$emit('update:endDate', '2026-12-02')
    await flushPromises()
    expect(api.query).toHaveBeenLastCalledWith({ start_date: '2026-12-01', end_date: '2026-12-02', page: 1, page_size: 5 })
    expect(w.get('table').text()).toContain('new-model')
    resolveOld({ items: [{ ...row, model: 'old-model' }] })
    await flushPromises()
    expect(w.get('table').text()).not.toContain('old-model')
    expect(w.get('table').text()).toContain('new-model')
  })

  it('keeps user services available on an initial failure and retries the overview', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    api.getDashboardStats.mockRejectedValueOnce(new Error('offline'))
    const w = mount(UserDashboard, options())
    await flushPromises()
    expect(w.find('[role=alert] button').exists()).toBe(true)
    expect(w.get('main').attributes('data-portal')).toBe('true')
    await w.get('[role=alert] button').trigger('click')
    await flushPromises()
    expect(api.getDashboardStats).toHaveBeenCalledTimes(2)
    expect(w.find('[role=alert]').exists()).toBe(false)
    expect(w.text()).toContain(zh.dashboard.noUsageRecords)
  })

  it('does not report failed usage as empty or show a simple-mode link; renders actual and standard Credit on recovery', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    auth.isSimpleMode = true
    api.query.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ items: [{
      id: 1, model: 'm1', created_at: '2026-12-01T08:00:00Z', input_tokens: 2, output_tokens: 5, actual_cost: 0.007, total_cost: 0.014
    }] })
    const w = mount(UserDashboard, options())
    await flushPromises()
    expect(w.text()).not.toContain(zh.dashboard.noUsageRecords)
    expect(w.find('[role=alert] button').exists()).toBe(true)
    await w.get('[role=alert] button').trigger('click')
    await flushPromises()
    expect(w.get('table').text()).toContain('0.0070 Credit')
    expect(w.get('table').text()).toContain('0.0140 Credit')
    expect(w.find('a[href="/usage"]').exists()).toBe(false)
  })

  it('restores the admin overview after the first snapshot failed', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    api.getSnapshotV2.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({
      stats: { total_api_keys: 37, total_requests: 0, today_requests: 0 }, trend: [], models: []
    })
    const w = mount(AdminDashboard, options())
    await flushPromises()
    expect(w.find('[role=alert] button').exists()).toBe(true)
    expect(w.get('main').attributes('data-portal')).toBe('true')
    await w.get('[role=alert] button').trigger('click')
    await flushPromises()
    expect(api.getSnapshotV2).toHaveBeenCalledTimes(2)
    expect(w.find('[role=alert]').exists()).toBe(false)
    expect(w.text()).toContain('37')
  })
})

it('keeps group details reachable without presenting unknown trend totals as zero', async () => {
  api.getDashboardSnapshotV2.mockResolvedValueOnce({
    section_errors: { trend: 'usage_stats_incomplete', models: 'failed' },
    groups: [{ group_id: 1, group_name: 'Team', requests: 9, total_tokens: 30, actual_cost: 1, cost: 2 }],
  })
  const opts = options()
  opts.global.stubs.UserDashboardCharts = false
  const view = mount(UserDashboard, opts)
  await flushPromises()
  const charts = view.getComponent({ name: 'UserDashboardCharts' })
  expect(charts.findAll('button strong').map(item => item.text())).toEqual(['—', '—', '—'])
  expect(charts.find('[data-testid="usage-stats-incomplete"]').exists()).toBe(true)
  expect(charts.get('[role="alert"]').text()).toBe(zh.dashboard.chartFailed)
  await charts.findAll('button').find(item => item.text() === zh.dashboard.group)!.trigger('click')
  expect(charts.get('table').text()).toContain('Team')
  expect(charts.find('[role="alert"]').exists()).toBe(false)
})
