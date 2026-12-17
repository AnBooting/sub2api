import { beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import DashboardView from '../DashboardView.vue'
import { i18n, initI18n } from '@/i18n'

const api = vi.hoisted(() => ({
  getDashboardStats: vi.fn().mockResolvedValue({ total_actual_cost: 20 }),
  getDashboardSnapshotV2: vi.fn(),
  query: vi.fn().mockResolvedValue({ items: [] }),
}))
vi.mock('@/api/usage', () => ({ usageAPI: api }))
vi.mock('@/api/user', () => ({ getMyPlatformQuotas: async () => ({ platform_quotas: [] }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ user: { balance: 3 }, refreshUser: async () => {} }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/user/dashboard/UserDashboardStats.vue', () => ({ default: { template: '<div />' } }))
vi.mock('@/components/user/dashboard/UserDashboardRecentUsage.vue', () => ({ default: { template: '<div class="recent" />' } }))
vi.mock('@/components/user/dashboard/UserDashboardCharts.vue', () => ({ default: {
  name: 'UserDashboardCharts', props: ['trend', 'failed', 'groups'], template: '<div />',
} }))

describe('Personal dashboard range', () => {
  beforeAll(initI18n)

  it('updates both requests and ignores the earlier response after a range change', async () => {
    let finish!: (data: unknown) => void
    api.getDashboardSnapshotV2.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
      .mockResolvedValueOnce({ trend: [{ requests: 9 }], models: [], groups: [{ group_name: 'Team', requests: 9 }] })
    const view = mount(DashboardView, { global: { plugins: [i18n] } })
    await flushPromises()
    const charts = view.getComponent({ name: 'UserDashboardCharts' })
    charts.vm.$emit('update:startDate', '2026-10-01')
    charts.vm.$emit('update:endDate', '2026-10-07')
    charts.vm.$emit('update:granularity', 'hour')
    await flushPromises()
    const dates = { start_date: '2026-10-01', end_date: '2026-10-07' }
    expect(api.getDashboardSnapshotV2).toHaveBeenLastCalledWith({ ...dates, granularity: 'hour', include_group_stats: true })
    expect(api.query).toHaveBeenLastCalledWith({ ...dates, page: 1, page_size: 5 })
    finish({ trend: [{ requests: 99 }], models: [] })
    await flushPromises()
    expect(charts.props('trend')).toEqual([{ requests: 9 }])
    expect(charts.props('groups')).toEqual([{ group_name: 'Team', requests: 9 }])
    view.unmount()
  })

  it('reports an unavailable snapshot separately from a successful empty range', async () => {
    const log = vi.spyOn(console, 'error').mockImplementation(() => {})
    api.getDashboardSnapshotV2.mockRejectedValueOnce(new Error('usage_stats_incomplete'))
      .mockResolvedValueOnce({ trend: [], models: [] })
    const view = mount(DashboardView, { global: { plugins: [i18n] } })
    await flushPromises()
    const charts = view.getComponent({ name: 'UserDashboardCharts' })
    expect(charts.props('failed')).toBe(true)
    expect(view.find('.recent').exists()).toBe(true)
    charts.vm.$emit('refresh')
    await flushPromises()
    expect(charts.props('failed')).toBe(false)
    expect(view.find('.recent').exists()).toBe(true)
    view.unmount()
    log.mockRestore()
  })
})
