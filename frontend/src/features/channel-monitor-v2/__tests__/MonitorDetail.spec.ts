import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import type { MonitorMatrixRow } from '@/api/channelMonitorV2'
import MonitorDetail from '../MonitorDetail.vue'
import MonitorTrendChart from '../MonitorTrendChart.vue'

vi.mock('vue-i18n', async importOriginal => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key, locale: { value: 'zh' } }),
}))
vi.mock('vue-chartjs', () => ({ Line: { name: 'Line', props: ['data', 'options'], template: '<canvas />' } }))

const start = '2026-12-15T00:00:00Z'
const end = '2026-12-15T00:04:00Z'
const coverage = {
  requested_start: start, requested_end: end, coverage_start: start, data_through: end,
  computed_at: end, bucket_seconds: 60, aggregation_lag_seconds: 0, coverage_complete: true,
}
const latency = { sample_count: 0, p50_ms: null, p95_ms: null, avg_ms: null }
const metrics = {
  success_requests: 0, error_requests: 0, request_count: 0, has_samples: false, token_count: 0, rpm: 0, tpm: 0,
  error_rate: 0, success_rate: 0, cache_rate: 0, cache_rate_available: false, output_tps: null, cache_rate_numerator: 0, cache_rate_denominator: 0,
  ttft: latency, duration: latency,
}
const health: MonitorMatrixRow['health'] = { overall: 'healthy', ttft: 'healthy', error_rate: 'healthy', minimum_sample: 20 }
const nano: MonitorMatrixRow = {
  platform: 'gemini', group_id: 1, group_name: 'Nano', metrics: { ...metrics, error_rate: 0.02, success_rate: 0.98, request_count: 100, has_samples: true, cache_rate_available: true, cache_rate: 0.52, output_tps: 25 }, health,
  buckets: [
    { bucket_start: start, metrics: { ...metrics, success_rate: 1, request_count: 1, has_samples: true, cache_rate_available: true, cache_rate: 0.75, output_tps: 30 }, health },
    { bucket_start: '2026-12-15T00:01:00Z', metrics: { ...metrics, error_rate: 0.15, success_rate: 0.85, request_count: 20, has_samples: true }, health: { ...health, overall: 'critical' } },
    { bucket_start: '2026-12-15T00:03:00Z', metrics: { ...metrics, success_rate: 1, request_count: 1, has_samples: true, cache_rate_available: true, output_tps: 20 }, health },
  ],
}
const empty: MonitorMatrixRow = { platform: 'openai', group_id: 2, group_name: 'Image', metrics, health: { ...health, overall: 'unknown' }, buckets: [] }

function renderDetail() {
  return mount(MonitorDetail, {
    props: { rows: [nano, empty], coverage, groupBy: 'platform_group' },
  })
}

describe('MonitorDetail', () => {
  it('uses rates with redacted counts and never connects samples or infers a recovery across gaps', () => {
    const view = renderDetail()
    expect(view.get('dd').text()).toBe('98.00%')
    expect(view.getComponent({ name: 'Line' }).props('data').datasets[0].data).toEqual([100, 85, null, 100])
    expect(view.findAll('li').map(li => li.text())).toEqual([expect.stringContaining('channelMonitorV2.detail.healthy → channelMonitorV2.detail.critical')])
  })

  it('plots actual cache hits and output speed independently of redacted fleet throughput', async () => {
    const view = renderDetail()
    const line = () => view.getComponent({ name: 'Line' })
    const buttons = view.findAll('dl button')
    expect(view.findAll('dd')[2].text()).toContain('52.00%')
    await buttons[2].trigger('click')
    expect(line().props('data').datasets[0].data).toEqual([75, null, null, 0])
    await buttons[3].trigger('click')
    expect(line().props('data').datasets[0].data).toEqual([30, null, null, 20])
    expect(line().props('options').scales.y.ticks.callback(30)).toContain('tok/s')
    await buttons[1].trigger('click')
    expect(view.find('canvas').exists()).toBe(false)
  })

  it('keeps the cache line and switches the right axis without averaging across a gap', async () => {
    const view = mount(MonitorTrendChart, { props: { trend: nano.buckets, coverage } })
    await view.get('button[aria-pressed="false"]').trigger('click')
    const line = view.getComponent({ name: 'Line' })
    expect(line.props('data').datasets[1].data).toEqual([75, null, null, 0])
    expect(line.props('data').datasets[2].data).toEqual([30, null, null, 20])
    expect(line.props('options').scales.yRight.ticks.callback(30)).toContain('tok/s')
  })

  it('keeps the selected group through refresh, shows no fabricated success, and switches when filtered out', async () => {
    const view = renderDetail()
    await view.findAll('button')[1].trigger('click')
    expect(view.get('dd').text()).toBe('—')
    expect(view.find('canvas').exists()).toBe(false)
    await view.setProps({ rows: [{ ...empty, group_name: 'Image 2' }, nano] })
    expect(view.findAll('h2')[1].text()).toBe('Image 2')
    await view.setProps({ rows: [nano] })
    expect(view.get('dd').text()).toBe('98.00%')
  })
})
