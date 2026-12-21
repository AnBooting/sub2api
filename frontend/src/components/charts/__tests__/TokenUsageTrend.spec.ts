import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import { Line } from 'vue-chartjs'
import TokenUsageTrend from '../TokenUsageTrend.vue'

const messages: Record<string, string> = {
  'admin.dashboard.tokenUsageTrend': 'Token Usage Trend',
  'admin.dashboard.noDataAvailable': 'No data available',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => messages[key] ?? key,
    }),
  }
})

vi.mock('vue-chartjs', () => ({
  Line: {
    props: ['data', 'options'],
    template: '<div class="chart-data">{{ JSON.stringify(data) }}</div>',
  },
}))

describe('TokenUsageTrend', () => {
  it.each([
    [1200.1234, 2000, 'Actual: 1200.1234 Credit | Standard: 2000.0000 Credit'],
    [0.0000123, 0.0000345, 'Actual: 0.0000123 Credit | Standard: 0.0000345 Credit'],
    [null, 0, 'Actual: — | Standard: 0.0000 Credit'],
  ] as const)('formats %s actual and %s standard in the chart tooltip', (actual_cost, cost, expected) => {
    const point = { date: '2026-12-01', requests: 1, input_tokens: 4, output_tokens: 1, cache_creation_tokens: 0, cache_read_tokens: 0, total_tokens: 5, actual_cost, cost }
    const wrapper = mount(TokenUsageTrend, { props: { trendData: [point] } })
    const options = wrapper.getComponent(Line).props('options')
    expect(options.plugins.tooltip.callbacks.footer([{ dataIndex: 0 }])).toBe(expected)
    wrapper.unmount()
  })

  it('removes probe reads and prompt tokens only from the usage-page hit rate', () => {
    const point = { date: '2026-12-14', requests: 2, input_tokens: 800, output_tokens: 100, cache_creation_tokens: 100, cache_read_tokens: 600, probe_prompt_tokens: 500, probe_read_tokens: 100, cost: 2, actual_cost: 1 }
    const wrapper = mount(TokenUsageTrend, { props: { excludeProbes: true, trendData: [point, { ...point, probe_prompt_tokens: 1500, probe_read_tokens: 600 }] } })
    const datasets = JSON.parse(wrapper.get('.chart-data').text()).datasets
    expect(datasets.find((ds: any) => ds.label === 'Cache Hit Rate').data).toEqual([50, null])
    expect(datasets.find((ds: any) => ds.label === 'Cache Read').data).toEqual([600, 600])
    expect(datasets.find((ds: any) => ds.label === 'Input').data).toEqual([800, 800])
  })
  it('calculates cache hit rate against all prompt tokens', () => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        trendData: [
          {
            date: '2026-05-08',
            requests: 1,
            input_tokens: 500,
            output_tokens: 100,
            cache_creation_tokens: 0,
            cache_read_tokens: 1500,
            cost: 0.01,
            actual_cost: 0.005,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    const hitRateDataset = chartData.datasets.find(
      (ds: any) => ds.label === 'Cache Hit Rate'
    )
    // Hit rate = 1500 / (500 + 1500 + 0) * 100 = 75%
    expect(hitRateDataset.data[0]).toBe(75)
  })

  it('returns 0 hit rate when all prompt tokens are zero', () => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        trendData: [
          {
            date: '2026-05-08',
            requests: 0,
            input_tokens: 0,
            output_tokens: 0,
            cache_creation_tokens: 0,
            cache_read_tokens: 0,
            cost: 0,
            actual_cost: 0,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    const hitRateDataset = chartData.datasets.find(
      (ds: any) => ds.label === 'Cache Hit Rate'
    )
    expect(hitRateDataset.data[0]).toBe(0)
  })

  it('includes cache_creation_tokens in denominator for Anthropic models', () => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        trendData: [
          {
            date: '2026-05-08',
            requests: 1,
            input_tokens: 200,
            output_tokens: 50,
            cache_creation_tokens: 300,
            cache_read_tokens: 500,
            cost: 0.02,
            actual_cost: 0.01,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    const hitRateDataset = chartData.datasets.find(
      (ds: any) => ds.label === 'Cache Hit Rate'
    )
    // Hit rate = 500 / (200 + 500 + 300) * 100 = 50%
    expect(hitRateDataset.data[0]).toBe(50)
  })
})
