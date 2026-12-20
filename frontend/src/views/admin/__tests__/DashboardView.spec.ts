import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

import zh from '@/i18n/locales/zh/admin/overview'
import en from '@/i18n/locales/en/admin/overview'
import type { DashboardStats } from '@/types'
import DashboardView from '../DashboardView.vue'

const { getSnapshotV2, getUserUsageTrend, getUserSpendingRanking, getUserBreakdown } = vi.hoisted(() => ({
  getUserBreakdown: vi.fn(),
  getSnapshotV2: vi.fn(),
  getUserUsageTrend: vi.fn(),
  getUserSpendingRanking: vi.fn()
}))

vi.mock('@/api/admin/dashboard', () => ({ getUserBreakdown }))

vi.mock('vue-chartjs', () => ({
  Doughnut: { template: '<div />' },
  Line: { name: 'Line', props: ['data', 'options'], template: '<div class="line-chart" />' }
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    dashboard: {
      getSnapshotV2,
      getUserUsageTrend,
      getUserSpendingRanking
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: vi.fn()
  })
}))

const push = vi.hoisted(() => vi.fn())
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      locale: { value: 'en' },
      t: (key: string, params?: { date?: string }) => params?.date ? `${key} ${params.date}` : key
    })
  }
})

const createDashboardStats = (): DashboardStats => ({
  total_users: 0,
  today_new_users: 0,
  active_users: 0,
  hourly_active_users: 0,
  stats_updated_at: '',
  stats_stale: false,
  total_api_keys: 0,
  active_api_keys: 0,
  total_accounts: 0,
  normal_accounts: 0,
  error_accounts: 0,
  ratelimit_accounts: 0,
  overload_accounts: 0,
  total_requests: 0,
  total_input_tokens: 0,
  total_output_tokens: 0,
  total_cache_creation_tokens: 0,
  total_cache_read_tokens: 0,
  total_tokens: 0,
  total_cost: 0,
  total_actual_cost: 0,
  total_account_cost: 0,
  today_requests: 0,
  today_input_tokens: 0,
  today_output_tokens: 0,
  today_cache_creation_tokens: 0,
  today_cache_read_tokens: 0,
  today_tokens: 0,
  today_cost: 0,
  today_actual_cost: 0,
  today_account_cost: 0,
  average_duration_ms: 0,
  uptime: 0,
  rpm: 0,
  tpm: 0
})

describe('admin DashboardView', () => {
  afterEach(() => vi.useRealTimers())

  beforeEach(() => {
    push.mockReset()
    getUserBreakdown.mockReset().mockResolvedValue({ users: [] })
    setActivePinia(createPinia())

    getSnapshotV2.mockReset()
    getUserUsageTrend.mockReset()
    getUserSpendingRanking.mockReset()

    getSnapshotV2.mockResolvedValue({
      stats: createDashboardStats(),
      trend: [],
      models: []
    })
    getUserUsageTrend.mockResolvedValue({
      trend: [],
      start_date: '',
      end_date: '',
      granularity: 'hour'
    })
    getUserSpendingRanking.mockResolvedValue({
      ranking: [],
      total_actual_cost: 0,
      total_requests: 0,
      total_tokens: 0,
      start_date: '',
      end_date: ''
    })
  })

  it('keeps safe cards and labels unavailable totals and charts instead of displaying zero', async () => {
    getSnapshotV2.mockResolvedValue({
      stats: {
        ...createDashboardStats(),
        total_api_keys: 17,
        today_tokens: 321,
        total_tokens: null,
        total_actual_cost: null,
        average_duration_ms: null,
        usage_availability: { total: false, today: true, hourly: true, performance: true }
      },
      unavailable_sections: ['trend', 'models']
    })
    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, DateRangePicker: true, Select: true, ModelDistributionChart: true,
      TokenUsageTrend: true
    } } })
    await flushPromises()
    expect(wrapper.text()).toContain('17')
    expect(wrapper.text()).toContain('321')
    expect(wrapper.find('[data-testid="usage-partial-notice"]').text()).toContain('admin.dashboard.partialUsage')
    expect(wrapper.find('[data-testid="total-tokens"]').text()).toBe('admin.dashboard.unavailable')
    expect(wrapper.find('[data-testid="charts-unavailable"]').exists()).toBe(true)
    expect(wrapper.findComponent({ name: 'TokenUsageTrend' }).exists()).toBe(false)
    expect(wrapper.findComponent({ name: 'ModelDistributionChart' }).exists()).toBe(false)
    expect(getUserUsageTrend).not.toHaveBeenCalled()
    expect(getUserSpendingRanking).not.toHaveBeenCalled()

    getSnapshotV2.mockResolvedValue({ trend: [], models: [] })
    const picker = wrapper.findComponent({ name: 'DateRangePicker' })
    picker.vm.$emit('update:startDate', '2026-10-28')
    picker.vm.$emit('update:endDate', '2026-10-29')
    picker.vm.$emit('change', { startDate: '2026-10-28', endDate: '2026-10-29', preset: null })
    await flushPromises()
    expect(wrapper.find('[data-testid="charts-unavailable"]').exists()).toBe(false)
    expect(wrapper.findComponent({ name: 'TokenUsageTrend' }).exists()).toBe(true)
    expect(getUserUsageTrend).toHaveBeenCalledTimes(1)
    expect(getUserSpendingRanking).toHaveBeenCalledTimes(1)
  })

  it('identifies a day accepted from retained records without claiming complete historical coverage', async () => {
    getSnapshotV2.mockResolvedValueOnce({ stats: {
      ...createDashboardStats(),
      usage_availability: { total: false, today: true, hourly: true, performance: true },
      today_tokens: 52, today_requests: 17,
      verified_totals: {
        start_date: '2026-11-02', end_date: '2026-12-14', timezone: 'Asia/Shanghai',
        accepted_date: '2026-11-02', total_requests: 432, total_tokens: 765, total_cost: 12,
        total_actual_cost: 8, total_account_cost: 3.25, average_duration_ms: 291
      }
    } })
    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, DateRangePicker: true, Select: true, ModelDistributionChart: true, TokenUsageTrend: true
    } } })
    await flushPromises()
    const notice = wrapper.get('[data-testid="usage-partial-notice"]').text()
    expect(notice).toContain('admin.dashboard.intervalCoverage')
    expect(notice).toContain('2026-11-02 → 2026-12-14 (Asia/Shanghai)')
    expect(notice).toContain('admin.dashboard.acceptedDay 2026-11-02')
    expect(notice).not.toContain('admin.dashboard.partialUsage')
    expect(wrapper.text()).not.toContain('admin.dashboard.verified')
    expect(wrapper.text()).toContain('admin.dashboard.intervalTotal 432')
    expect(wrapper.text()).toContain('admin.dashboard.intervalTokens')
    expect(wrapper.text()).toContain('admin.dashboard.intervalAvgResponse')
    expect(wrapper.get('[data-testid="total-tokens"]').text()).toBe('765')
    expect(wrapper.text()).toContain('291ms')
    expect(wrapper.text()).toContain('52')
    expect(zh.dashboard.acceptedDay).toContain('{date} 按现存明细核定，未推算缺失请求')
    expect(en.dashboard.acceptedDay).toContain('{date}')
    wrapper.unmount()
  })

  it('shows the verified interval separately from today and restores full totals on refresh', async () => {
    getSnapshotV2.mockResolvedValueOnce({
      stats: {
        ...createDashboardStats(),
        usage_availability: { total: false, today: true, hourly: true, performance: true },
        today_requests: 39, today_tokens: 321, today_account_cost: 1.25,
        total_requests: null, total_tokens: null, total_cost: null, total_actual_cost: null,
        total_account_cost: null, average_duration_ms: null,
        verified_totals: {
          start_date: '2026-11-02', end_date: '2026-12-14', timezone: 'Asia/Shanghai',
          total_requests: 432, total_tokens: 765, total_cost: 12, total_actual_cost: 8,
          total_account_cost: 3.25, average_duration_ms: 291
        }
      }
    }).mockResolvedValueOnce({
      stats: { ...createDashboardStats(), total_requests: 654, total_tokens: 987, average_duration_ms: 413 }
    })
    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, DateRangePicker: true, Select: true, ModelDistributionChart: true, TokenUsageTrend: true
    } } })
    await flushPromises()
    const notice = wrapper.get('[data-testid="usage-partial-notice"]').text()
    expect(notice).toContain('2026-11-02 → 2026-12-14 (Asia/Shanghai)')
    expect(notice).toContain('admin.dashboard.verifiedCoverage')
    expect(notice).not.toContain('admin.dashboard.acceptedDay')
    expect(wrapper.text()).toContain('admin.dashboard.verifiedTotal 432')
    expect(wrapper.text()).toContain('admin.dashboard.verifiedTokens')
    expect(wrapper.get('[data-testid="total-tokens"]').text()).toBe('765')
    expect(wrapper.text()).toContain('admin.dashboard.verifiedAvgResponse')
    expect(wrapper.text()).toContain('291ms')
    expect(wrapper.text()).toContain('321')
    expect(wrapper.findAll('[title="admin.dashboard.accountCost"]').map(node => node.text())).toEqual(['$1.25', '$3.25'])
    expect(wrapper.text()).toContain('8.00 Credit')
    expect(wrapper.text()).toContain('12.00 Credit')
    await wrapper.findAll('button').find(button => button.text() === 'common.refresh')!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="usage-partial-notice"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('admin.dashboard.verified')
    expect(wrapper.text()).toContain('common.total 654')
    expect(wrapper.get('[data-testid="total-tokens"]').text()).toBe('987')
    expect(wrapper.text()).toContain('413ms')
    wrapper.unmount()
  })

  it('keeps verified models and user trends when the overall trend is unavailable', async () => {
    getSnapshotV2.mockResolvedValue({
      stats: { ...createDashboardStats(), today_account_cost: undefined, rpm: undefined },
      unavailable_sections: ['trend'],
      models: [{ model: 'verified-model', requests: 2, total_tokens: 5 }]
    })
    getUserUsageTrend.mockResolvedValue({
      trend: [{ date: '2026-01-01', user_id: 2, username: 'test-user', requests: 2, tokens: 5, cost: 1, actual_cost: 1 }]
    })
    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, DateRangePicker: true, Select: true, ModelDistributionChart: true, TokenUsageTrend: true
    } } })
    await flushPromises()
    expect(wrapper.getComponent({ name: 'ModelDistributionChart' }).props('modelStats')).toEqual([
      { model: 'verified-model', requests: 2, total_tokens: 5 }
    ])
    expect(wrapper.findComponent({ name: 'TokenUsageTrend' }).exists()).toBe(false)
    expect(wrapper.getComponent({ name: 'Line' }).props('data').datasets[0].data).toEqual([5])
    expect(wrapper.get('[title="admin.dashboard.accountCost"]').text()).toBe('admin.dashboard.unavailable')
    expect(wrapper.text()).toContain('admin.dashboard.unavailableRPM')
    expect(wrapper.text()).toContain('0 TPM')
    expect(getUserSpendingRanking).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('ignores an older snapshot that reports a gap after the current range loads', async () => {
    let finishOlder!: (value: { unavailable_sections: string[] }) => void
    getSnapshotV2
      .mockResolvedValueOnce({ stats: createDashboardStats(), trend: [], models: [] })
      .mockReturnValueOnce(new Promise(resolve => { finishOlder = resolve }))
      .mockResolvedValueOnce({ trend: [{ date: '2026-12-16', requests: 7 }], models: [] })

    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, DateRangePicker: true, Select: true, ModelDistributionChart: true, TokenUsageTrend: true
    } } })
    await flushPromises()
    const picker = wrapper.getComponent({ name: 'DateRangePicker' })
    for (const date of ['2026-12-15', '2026-12-16']) {
      picker.vm.$emit('update:startDate', date)
      picker.vm.$emit('update:endDate', date)
      picker.vm.$emit('change', { startDate: date, endDate: date, preset: null })
      await flushPromises()
    }

    finishOlder({ unavailable_sections: ['trend', 'models'] })
    await flushPromises()
    expect(wrapper.find('[data-testid="charts-unavailable"]').exists()).toBe(false)
    expect(wrapper.getComponent({ name: 'TokenUsageTrend' }).props('trendData')).toEqual([{ date: '2026-12-16', requests: 7 }])
    expect(getUserSpendingRanking).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('preserves the chronological order of repeated local hours from the server', async () => {
    const labels = ['01:00', '02:00', '01:00 (2)', '02:00 (2)', '03:00'].map(hour => `2026-10-25 ${hour}`)
    getUserUsageTrend.mockResolvedValue({
      trend: labels.map((date, i) => ({ date, user_id: 1, username: 'viewer', tokens: i + 1 }))
    })
    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, DateRangePicker: true, Select: true, ModelDistributionChart: true, TokenUsageTrend: true
    } } })
    await flushPromises()
    const data = wrapper.getComponent({ name: 'Line' }).props('data')
    expect(data.labels).toEqual(labels)
    expect(data.datasets[0].data).toEqual([1, 2, 3, 4, 5])
    wrapper.unmount()
  })

  it('opens only intersecting calendar dates when a rolling interval ends at midnight', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date(2026, 11, 20, 0, 0, 0))
    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, DateRangePicker: true, Select: true, ModelDistributionChart: true, TokenUsageTrend: true
    } } })
    await flushPromises()
    wrapper.getComponent({ name: 'ModelDistributionChart' }).vm.$emit('ranking-click', { user_id: 2 })
    expect(push).toHaveBeenCalledWith({
      path: '/admin/usage', query: { user_id: '2', start_date: '2026-12-19', end_date: '2026-12-19' }
    })
    wrapper.unmount()
  })

  it('switches metrics and ignores a stale tokens response', async () => {
    let resolveTokens!: (value: any) => void
    getUserUsageTrend.mockImplementationOnce(() => new Promise(resolve => { resolveTokens = resolve }))
    getUserUsageTrend.mockResolvedValueOnce({ trend: [{ date: '2026-01-01', user_id: 2, username: 'spender', email: '', requests: 1, tokens: 10, cost: 5, actual_cost: 5 }] })
    const wrapper = mount(DashboardView, {
      global: { stubs: {
        AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
        Icon: true, DateRangePicker: true, Select: true, ModelDistributionChart: true,
        TokenUsageTrend: true
      } }
    })
    await flushPromises()
    expect(getUserUsageTrend).toHaveBeenCalledWith(expect.objectContaining({ metric: 'tokens', limit: 12 }))
    await wrapper.findAll('button').find(button => button.text() === 'admin.dashboard.actualSpending')!.trigger('click')
    expect(getUserUsageTrend).toHaveBeenCalledWith(expect.objectContaining({ metric: 'actual_cost', limit: 12 }))
    await flushPromises()
    const chart = wrapper.findComponent({ name: 'Line' })
    expect(chart.props('data').datasets[0].data).toEqual([5])
    expect(chart.props('options').scales.y.ticks.callback(5)).toBe('$5.00')
    resolveTokens({ trend: [{ date: '2026-01-01', user_id: 1, username: 'tokens', email: '', requests: 1, tokens: 100, cost: 1, actual_cost: 1 }] })
    await flushPromises()
    expect(chart.props('data').datasets[0].data).toEqual([5])
  })

  it('shares one exact rolling interval across requests and renews it on refresh', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-20T12:56:54.334Z'))
    getSnapshotV2.mockImplementation(() => {
      vi.setSystemTime(new Date(Date.now() + 3000))
      return { stats: createDashboardStats(), trend: [], models: [{ model: 'model-a', requests: 1, total_tokens: 5 }] }
    })
    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, Select: true, TokenUsageTrend: true
    } } })
    await flushPromises()

    const interval = wrapper.get('[data-testid="rolling-window"]').text()
    for (const instant of ['2026-12-19T12:56:54.334Z', '2026-12-20T12:56:54.334Z']) {
      const date = new Date(instant)
      expect(interval).toContain(date.toLocaleTimeString('en-GB', { hourCycle: 'h23' }))
      expect(interval).toContain(date.toTimeString().match(/GMT[+-]\d{4}/)![0])
    }
    expect(wrapper.findAll('.panel-header')[1].text()).not.toContain('→')
    const range = { start_time: '2026-12-19T12:56:54.334Z', end_time: '2026-12-20T12:56:54.334Z' }
    expect(getSnapshotV2).toHaveBeenCalledWith(expect.objectContaining({ ...range, granularity: 'hour' }))
    await wrapper.get('.model-table tbody button').trigger('click')
    for (const request of [getSnapshotV2, getUserUsageTrend, getUserSpendingRanking, getUserBreakdown]) {
      expect(request.mock.calls[0][0]).toMatchObject(range)
      expect(request.mock.calls[0][0].start_date).toBeUndefined()
      expect(request.mock.calls[0][0].end_date).toBeUndefined()
    }
    await wrapper.findAll('button').find(button => button.text() === 'admin.dashboard.actualSpending')!.trigger('click')
    expect(getUserUsageTrend).toHaveBeenLastCalledWith(expect.objectContaining({ ...range, metric: 'actual_cost' }))

    vi.setSystemTime(new Date('2026-12-21T12:00:01.500Z'))
    await wrapper.findAll('button').find(button => button.text() === 'common.refresh')!.trigger('click')
    await flushPromises()
    const renewed = { start_time: '2026-12-20T12:00:01.500Z', end_time: '2026-12-21T12:00:01.500Z' }
    expect(wrapper.get('.model-table tbody button').attributes('aria-expanded')).toBe('false')
    await wrapper.get('.model-table tbody button').trigger('click')
    for (const request of [getSnapshotV2, getUserUsageTrend, getUserSpendingRanking, getUserBreakdown]) {
      expect(request).toHaveBeenLastCalledWith(expect.objectContaining(renewed))
    }
    wrapper.unmount()
  })

  it('renews the last seven days as exactly 168 hours across daylight saving changes', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-03-10T15:30:00.123Z'))
    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, Select: true, TokenUsageTrend: true, ModelDistributionChart: true
    } } })
    await flushPromises()
    await wrapper.get('.date-picker-trigger').trigger('click')
    await wrapper.findAll('.date-picker-preset').find(button => button.text() === 'dates.last7Days')!.trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    await flushPromises()
    expect(getSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({
      start_time: '2026-03-03T15:30:00.123Z', end_time: '2026-03-10T15:30:00.123Z', granularity: 'day'
    }))
    vi.setSystemTime(new Date('2026-03-10T16:00:00.234Z'))
    await wrapper.findAll('button').find(button => button.text() === 'common.refresh')!.trigger('click')
    await flushPromises()
    for (const request of [getSnapshotV2, getUserUsageTrend, getUserSpendingRanking]) {
      expect(request).toHaveBeenLastCalledWith(expect.objectContaining({
        start_time: '2026-03-03T16:00:00.234Z', end_time: '2026-03-10T16:00:00.234Z'
      }))
    }
    wrapper.unmount()
  })

  it('uses calendar days for manual dates even when they match the rolling preset', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date(2026, 11, 20, 17, 30))
    const wrapper = mount(DashboardView, { global: { stubs: {
      AppLayout: { template: '<div><slot /></div>' }, LoadingSpinner: true,
      Icon: true, Select: true, TokenUsageTrend: true, ModelDistributionChart: true
    } } })
    await flushPromises()
    await wrapper.get('.date-picker-trigger').trigger('click')
    await wrapper.get('input[type=date]').setValue('2026-12-18')
    await wrapper.get('input[type=date]').setValue('2026-12-19')
    await wrapper.get('.date-picker-apply').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="rolling-window"]').exists()).toBe(false)
    expect(wrapper.get('.date-picker-trigger').text()).not.toContain('dates.last24Hours')
    vi.setSystemTime(new Date(2026, 11, 21, 0, 1))
    await wrapper.findAll('button').find(button => button.text() === 'common.refresh')!.trigger('click')
    await flushPromises()

    for (const request of [getSnapshotV2, getUserUsageTrend, getUserSpendingRanking]) {
      for (const [params] of request.mock.calls.slice(1)) {
        expect(params).toMatchObject({ start_date: '2026-12-19', end_date: '2026-12-20' })
        expect(params.start_time).toBeUndefined()
        expect(params.end_time).toBeUndefined()
      }
    }

    await wrapper.get('.date-picker-trigger').trigger('click')
    await wrapper.findAll('.date-picker-preset').find(button => button.text() === 'dates.last24Hours')!.trigger('click')
    await wrapper.get('.date-picker-apply').trigger('click')
    await flushPromises()
    expect(getSnapshotV2).toHaveBeenLastCalledWith(expect.objectContaining({
      start_time: new Date(2026, 11, 20, 0, 1).toISOString(), end_time: new Date(2026, 11, 21, 0, 1).toISOString()
    }))
    wrapper.unmount()
  })
})
