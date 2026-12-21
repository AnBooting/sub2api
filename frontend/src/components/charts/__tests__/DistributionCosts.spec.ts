import { mount } from '@vue/test-utils'
import { expect, it, vi } from 'vitest'
import EndpointDistributionChart from '../EndpointDistributionChart.vue'
import GroupDistributionChart from '../GroupDistributionChart.vue'
import ModelDistributionChart from '../ModelDistributionChart.vue'
import UserBreakdownSubTable from '../UserBreakdownSubTable.vue'

vi.mock('vue-i18n', async original => ({
  ...await original<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))
vi.mock('vue-chartjs', () => ({ Doughnut: { template: '<canvas />' } }))

const row = { requests: 1, total_tokens: 10, actual_cost: 0.0000123, account_cost: 0.0000234, cost: 1234.56 }
const tokens = { input_tokens: 8, output_tokens: 2 }

it('distinguishes missing account costs from verified zeroes in group and endpoint rows', () => {
  const usage = { requests: 1, total_tokens: 10, actual_cost: 0, cost: 0 }
  const groups = mount(GroupDistributionChart, { props: { groupStats: [
    { ...usage, group_id: 1, group_name: 'a' },
    { ...usage, group_id: 2, group_name: 'b', account_cost: 0 },
  ] } })
  const endpoints = mount(EndpointDistributionChart, { props: { endpointStats: [
    { ...usage, endpoint: '/v1/messages' },
    { ...usage, endpoint: '/v1/responses', account_cost: 0 },
  ] } })
  for (const chart of [groups, endpoints]) {
    expect(chart.findAll('tbody tr').map(tr => tr.findAll('td')[4].text())).toEqual([
      'admin.dashboard.unavailable', '$0.0000',
    ])
    chart.unmount()
  }
})

it.each([
  ['model', () => mount(ModelDistributionChart, { props: { modelStats: [
    { ...row, ...tokens, model: 'm', cache_creation_tokens: 0, cache_read_tokens: 0 },
  ] } })],
  ['group', () => mount(GroupDistributionChart, { props: { groupStats: [
    { ...row, group_id: 1, group_name: 'g' },
  ] } })],
  ['endpoint', () => mount(EndpointDistributionChart, { props: { endpointStats: [
    { ...row, endpoint: '/v1/messages' },
  ] } })],
  ['user', () => mount(UserBreakdownSubTable, { props: { items: [
    { ...row, ...tokens, user_id: 1, email: 'a@example.com', cache_tokens: 0 },
  ] } })],
] as const)('keeps small Credit and USD costs and large Credit totals in each %s row', (_, render) => {
  const wrapper = render()
  expect(wrapper.get('tbody tr').findAll('td').slice(-3).map(cell => cell.text())).toEqual([
    '0.0000123 Credit', '$0.0000234', '1234.56 Credit',
  ])
  wrapper.unmount()
})
