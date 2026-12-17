import { mount, flushPromises } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { apiClient } from '@/api/client'
import CyberEventsView from '../CyberEventsView.vue'

vi.mock('@/api/client', () => ({ apiClient: { get: vi.fn(), post: vi.fn(), put: vi.fn() } }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: vi.fn() }) }))
vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/common/BaseDialog.vue', () => ({ default: { template: '<div role="dialog"><slot /></div>' } }))
vi.mock('../settings/OpenAIFastPolicyUserSelector.vue', () => ({ default: { template: `<button @click="$emit('update:modelValue',[5,8])">选择两人</button>` } }))

const get = vi.mocked(apiClient.get)
const post = vi.mocked(apiClient.post)
const put = vi.mocked(apiClient.put)
let status: string
let evidence: boolean
beforeEach(() => {
  vi.resetAllMocks()
  status = 'pending'
  evidence = true
  get.mockImplementation(async (url) => {
    const event = { id: 71, user_id: 5, email: 'user@example.test', balance: '100.00000000', metadata: {model:'example'},
      restriction: 'none', status, evidence_state: evidence ? 'context' : 'failed', created_at: '2026-12-13T01:00:00Z',
      amount: status === 'charged' ? '10.00000001' : null, handled_by: 42, handled_at: status === 'charged' ? '2026-12-13T01:10:00Z' : null }
    if (url.endsWith('/settings')) return {data:{enabled:true, allowlist:[], cache_turns:false, persistent_key:true}}
    if (url.endsWith('/71')) return {data:{event, evidence:evidence ? {messages:[{role:'user',text:'<script>alert(1)</script>'}],latest:0} : undefined}}
    return {data:{items:[event],total:1,stats:{pending:1}}}
  })
})
async function open() {
  const view = mount(CyberEventsView, { global: { stubs: { RouterLink: true } } })
  await flushPromises()
  const button = (text: string) => view.findAll('button').find(b => b.text() === text)
  expect(view.find('[role="dialog"]').exists()).toBe(false)
  expect(get).toHaveBeenCalledTimes(1)
  await button('详情')!.trigger('click')
  await flushPromises()
  return {view, button}
}
describe('Cyber 安全事件', () => {
  it('手动打开和二次确认，精确预览，冲突刷新已处置结果', async () => {
    const {view, button} = await open()
    expect(view.find('script').exists()).toBe(false)
    expect(view.text()).toContain('<script>alert(1)</script>')
    expect(view.find('textarea').exists()).toBe(false)
    await button('扣除用户余额')!.trigger('click')
    const amount = view.get<HTMLInputElement>('[aria-label="扣除金额"]')
    expect(amount.element.value).toBe('')
    await view.get('textarea').setValue('已核实')
    await view.get('[role="dialog"] input[type="checkbox"]').setValue(true)
    for (const value of ['0', '-1', '101', '1e-2', '0.000000001']) {
      await amount.setValue(value)
      expect(button('下一步：核对金额')!.attributes('disabled')).toBeDefined()
    }
    await amount.setValue('10.00000001')
    expect(view.text()).toContain('89.99999999')
    await button('下一步：核对金额')!.trigger('click')
    expect(post).not.toHaveBeenCalled()
    status = 'charged'
    post.mockRejectedValueOnce({status:409})
    await button('确认扣除用户余额')!.trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledTimes(1)
    expect(post).toHaveBeenCalledWith('/admin/cyber-events/71/decision',{action:'charge',reason:'已核实',amount:'10.00000001',confirmed:true})
    expect(view.text()).toContain('处置未执行')
    expect(view.text()).toContain('管理员 #42')
    expect(button('扣除用户余额')).toBeUndefined()
    view.unmount()
  })
  it('仅记录事件和取证失败事件均不显示扣款按钮', async () => {
    for (status of ['record','pending']) {
      evidence = status === 'record'
      const {view,button} = await open()
      expect(button('扣除用户余额')).toBeUndefined()
      expect(!!button('标记误判')).toBe(status === 'pending')
      view.unmount()
      get.mockClear()
    }
  })
  it('退款限定原额，取消和未确认均不提交', async () => {
    status = 'charged'
    const {view,button} = await open()
    await button('误判并全额退款')!.trigger('click')
    await button('取消')!.trigger('click')
    await button('误判并全额退款')!.trigger('click')
    expect(view.find('[aria-label="扣除金额"]').exists()).toBe(false)
    await view.get('textarea').setValue('误判复核')
    expect(button('下一步：核对金额')!.attributes('disabled')).toBeDefined()
    await view.get('[role="dialog"] input[type="checkbox"]').setValue(true)
    await button('下一步：核对金额')!.trigger('click')
    expect(view.text()).toContain('110.00000001')
    expect(post).not.toHaveBeenCalled()
    status = 'refunded'
    await button('确认误判并全额退款')!.trigger('click')
    await flushPromises()
    expect(post).toHaveBeenCalledWith('/admin/cyber-events/71/decision',{action:'refund',reason:'误判复核',amount:'',confirmed:true})
    expect(button('误判并全额退款')).toBeUndefined()
    view.unmount()
  })
  it('独立保存多用户白名单', async () => {
    const view = mount(CyberEventsView, { global: { stubs: { RouterLink: true } } })
    await flushPromises()
    const click = async (name:string) => { await view.findAll('button').find(b => b.text() === name)!.trigger('click'); await flushPromises() }
    await click('事件设置与白名单')
    await click('选择两人')
    put.mockResolvedValueOnce({data:{enabled:true,allowlist:[5,8],cache_turns:false,persistent_key:true}})
    await click('单独保存 Cyber 设置')
    expect(put).toHaveBeenCalledWith('/admin/cyber-events/settings',{enabled:true,allowlist:[5,8],cache_turns:false})
    view.unmount()
  })
})
