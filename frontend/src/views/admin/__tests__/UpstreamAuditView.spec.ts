import { afterAll, afterEach, describe, expect, it, vi } from 'vitest'

// Match the runtime-only vue-i18n bundle and the JIT flag in vite.config.ts.
vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
afterAll(() => vi.unstubAllGlobals())

import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh/common'
import en from '@/i18n/locales/en/common'
import zhChannels from '@/i18n/locales/zh/admin/channels'
import enChannels from '@/i18n/locales/en/admin/channels'
import type { AuditAccount, AuditSample } from '@/utils/upstreamAudit'
import UpstreamAuditView from '../UpstreamAuditView.vue'

const { get, put } = vi.hoisted(() => ({ get: vi.fn(), put: vi.fn().mockResolvedValue({}) }))
vi.mock('@/api/client', () => ({ apiClient: { get, put } }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))

const sample: AuditSample = { request_id: 'R', id_status: 'unique', model: 'M', group: 'G', base: '1', rate: '1', charged: '1', at: '2026-12-13T00:00:00Z' }
const account: AuditAccount = { id: 1, name: 'Alpha', platform: 'openai', groups: ['G'], rate: '2', declared: null, samples: [sample] }
const page = (items = [account], current = 1, pages = 1) => ({ data: { items, page: current, pages, page_size: 12, total: items.length } })
let wrapper: VueWrapper
async function show(locale = 'zh') {
  const i18n = createI18n({ legacy: false, locale, messages: { zh: { ...zh, admin: zhChannels }, en: { ...en, admin: enChannels } } })
  wrapper = mount(UpstreamAuditView, { attachTo: document.body, global: { plugins: [i18n], stubs: { teleport: true } } })
  await flushPromises()
}
async function click(label: string) {
  const button = wrapper.findAll('button').find(b => b.text() === label)
  expect(button, label).toBeDefined()
  await button!.trigger('click')
  await flushPromises()
}
const value = (id: string) => (wrapper.get(id).element as HTMLInputElement).value
async function apply(text: string, buy = '', sell = '') {
  await wrapper.get('#bill').setValue(text)
  await wrapper.get('#buy').setValue(buy)
  await wrapper.get('#sell').setValue(sell)
  await click('应用并核验')
}
afterEach(() => {
  wrapper.unmount()
  get.mockReset()
  put.mockClear()
})

describe('UpstreamAuditView', () => {
  it('shows exact bill amounts, threshold decisions and local-only rechecks', async () => {
    get.mockResolvedValue(page())
    await show()
    expect(wrapper.text()).toContain('不能作为到账凭证')
    expect(wrapper.text()).toContain('情景估算')
    expect(wrapper.findAll('option').map(o => o.text())).toEqual(['1%', '5%', '10%', '20%'])
    await click('核验明细')
    await apply('R\t1.0500000001', '10000', '10000')
    expect(wrapper.get('article').text()).toContain('实扣异常')
    expect(wrapper.get('article').text()).toContain('1.0500000001 / 1')
    expect(wrapper.get('article').text()).toContain('5.00000001%')
    await click('核验明细')
    expect(wrapper.get('tbody').text()).toContain('超出阈值')
    expect(wrapper.get('tbody').text()).toContain('0.0500000001')
    expect(wrapper.get('tbody').text()).toContain('1.0500000001')
    await click('取消')
    await wrapper.get('select').setValue('10')
    expect(wrapper.get('article').text()).toContain('已匹配项正常')
    await wrapper.get('input[type=checkbox]').setValue(true)
    expect(wrapper.find('article').exists()).toBe(false)
    expect(wrapper.get('dl').text()).toContain('1.0500000001')
    await wrapper.get('input[type=checkbox]').setValue(false)
    expect(get).toHaveBeenCalledTimes(1)
    get.mockResolvedValue(page([{ ...account, samples: [{ ...sample, rate: '3' }] }]))
    await click('重新核验')
    expect(get).toHaveBeenCalledTimes(2)
    expect(get).toHaveBeenLastCalledWith('/admin/usage/upstream-audit', { params: { page: 1, search: '' } })
    expect(wrapper.get('article').text()).toContain('1.0500000001 / 3')
    await click('核验明细')
    expect(value('#bill')).toBe('R\t1.0500000001')
    await apply('R\t3')
    expect(wrapper.get('article').text()).toContain('已匹配项正常')
  })
  it('excludes unavailable snapshots and ambiguous IDs from chart and verified debits', async () => {
    get.mockResolvedValue(page([{ ...account, samples: [sample, { ...sample, request_id: 'S', rate: null },
      { ...sample, request_id: 'D', id_status: 'duplicate', rate: '3' }, { ...sample, request_id: null, id_status: 'missing', rate: null }] }]))
    await show()
    expect(wrapper.get('polyline').attributes('points').split(' ')).toHaveLength(2)
    expect(wrapper.get('article').text()).toContain('不可核验 3 笔 · 缺 ID 1 · 重号 1 · 缺倍率 2')
    await click('核验明细')
    await apply('R\t1\nD\t20\nS\t20', '10000', '10000')
    expect(wrapper.get('article').text()).toContain('账单中有 2 笔未匹配')
    expect(wrapper.get('dl').text()).toContain('1 / 4')
    expect(wrapper.get('dl').text()).toContain('¥0')
    await click('核验明细')
    expect(wrapper.get('tbody').text()).toContain('缺快照，按 ×1 估算')
    expect(wrapper.get('tbody').text()).toContain('重复 ID')
    expect(wrapper.get('tbody').text()).toContain('缺少 ID')
  })
  it('shows neutral zero profit, validates edits and scopes clearing to account or page', async () => {
    const flat = { ...account, samples: [{ ...sample, base: '0.4', charged: '0.1' }, { ...sample, request_id: 'S', base: '0.4', charged: '0.7' }] }
    get.mockResolvedValue(page([flat, { ...account, id: 2, name: 'Beta' }]))
    await show()
    await click('核验明细')
    await apply('R\t1\n\nR\t2')
    expect(wrapper.get('[role=alert]').text()).toContain('第 3 行')
    await apply('R\t1', '1e6')
    expect(wrapper.get('[role=alert]').text()).toContain('采购价与售价')
    await apply('R\t0.4\nS\t0.4', '10000', '10000')
    const profit = wrapper.findAll('dd')[3]
    expect(profit.text()).toBe('¥0')
    expect(profit.classes()).not.toContain('text-danger-700')
    await wrapper.findAll('article button')[1].trigger('click')
    expect([value('#buy'), value('#bill'), value('#sell')]).toEqual(['10000', '', '10000'])
    await apply('R\t1', '2000', '10000')
    await click('核验明细')
    await click('清空账单')
    expect([value('#bill'), value('#buy'), value('#sell')]).toEqual(['', '10000', '10000'])
    await click('取消')
    expect(wrapper.get('dl').text()).toContain('¥0.8')
    await click('清空全部账单')
    expect(wrapper.get('dl').text()).toContain('0 / 3')
    await wrapper.findAll('article button')[1].trigger('click')
    expect([value('#bill'), value('#buy'), value('#sell')]).toEqual(['', '2000', '10000'])
    await apply('R\t1', '10000', '10000')
    wrapper.unmount()
    await show()
    expect(wrapper.get('dl').text()).toContain('0 / 3')
  })
  it('searches, recovers from empty pages and retries failures in English', async () => {
    get.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(page([], 1))
      .mockResolvedValueOnce(page([account], 1, 2)).mockResolvedValueOnce(page([], 2, 1)).mockResolvedValueOnce(page())
    await show('en')
    expect(wrapper.get('[role=alert]').text()).toContain('offline')
    await click('Retry')
    expect(wrapper.text()).toContain('No matching accounts')
    await wrapper.get('input[type=search]').setValue(' G ')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    await click('Next')
    expect(get.mock.calls.slice(2).map(call => call[1].params)).toEqual([{ page: 1, search: 'G' }, { page: 2, search: 'G' }, { page: 1, search: 'G' }])
    expect(wrapper.text()).not.toContain('Page 2 of 1')
    expect(wrapper.get('article').text()).toContain('Alpha')
    expect(wrapper.text()).toContain('scenario estimates')
  })
})
