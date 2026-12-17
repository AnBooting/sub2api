import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

// 与 Vite 生产环境的运行时 JIT 配置一致，验证实际语言包和插值。
vi.hoisted(() => { vi.stubGlobal('__INTLIFY_JIT_COMPILATION__', true) })
afterAll(() => vi.unstubAllGlobals())

import { enableAutoUnmount, flushPromises, mount, RouterLinkStub } from '@vue/test-utils'
import { nextTick, reactive } from 'vue'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import { getModelPlaza, type ModelPlazaResponse } from '@/api/modelPlaza'
import ModelPlazaView from '@/views/ModelPlazaView.vue'

vi.mock('@/components/layout/AppLayout.vue', () => ({
  default: { template: '<main data-embedded><slot /></main>' }
}))
vi.mock('vue-router', () => ({ useRoute: () => ({ query: { embedded: '1' } }) }))
vi.mock('@/api/modelPlaza', () => ({ getModelPlaza: vi.fn() }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    cachedPublicSettings: { site_name: 'My portal', site_logo: '/custom.svg' },
    fetchPublicSettings: vi.fn()
  })
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => auth }))

const auth = reactive({ isAuthenticated: false, user: { id: 1 } })
const getPlaza = vi.mocked(getModelPlaza)
enableAutoUnmount(afterEach)
beforeEach(() => {
  auth.isAuthenticated = false
  auth.user.id = 1
  getPlaza.mockReset()
})

function mountView() {
  const i18n = createI18n({ legacy: false, locale: 'zh', messages: { en, zh } })
  const wrapper = mount(ModelPlazaView, {
    global: { plugins: [i18n], stubs: { RouterLink: RouterLinkStub, teleport: true } }
  })
  return { wrapper, i18n }
}

describe('ModelPlazaView', () => {
  it('falls back to a branded standalone page for guests, with localized prices and admin notes', async () => {
    getPlaza
      .mockResolvedValueOnce({ description: '**计价说明**', groups: [] })
      .mockResolvedValueOnce({ description: '**Pricing**', groups: [] })
    const { wrapper, i18n } = mountView()
    await flushPromises()
    expect(wrapper.find('[data-embedded]').exists()).toBe(false)
    expect(wrapper.get('img').attributes('src')).toBe('/custom.svg')
    expect(wrapper.text()).toContain('My portal')
    expect(wrapper.get('h1').text()).toBe('模型广场')
    expect(wrapper.get('.plaza-description strong').text()).toBe('计价说明')
    expect(wrapper.get('details').text()).toContain('不一定是最低价')
    expect(wrapper.get('details').text()).toContain('Credit')
    expect(wrapper.findAllComponents(RouterLinkStub).map(link => link.props('to'))).toContainEqual({
      path: '/login', query: { redirect: '/model-plaza' }
    })
    i18n.global.locale.value = 'en'
    await flushPromises()
    expect(wrapper.get('h1').text()).toBe('Model Plaza')
    expect(wrapper.get('.plaza-description strong').text()).toBe('Pricing')
    expect(wrapper.get('details').text()).toContain('not necessarily the lowest price')
  })

  it('drops stale quotes on account changes and sign-out even if cancelled responses arrive late', async () => {
    auth.isAuthenticated = true
    let late!: (response: ModelPlazaResponse) => void
    getPlaza
      .mockResolvedValueOnce({ description: 'First account', groups: [] })
      .mockImplementationOnce(() => new Promise(resolve => { late = resolve }))
      .mockResolvedValueOnce({ description: 'Guest prices', groups: [] })
    const { wrapper } = mountView()
    await flushPromises()
    expect(wrapper.get('[data-embedded]').text()).toContain('First account')
    auth.user.id = 2
    await nextTick()
    expect(wrapper.text()).not.toContain('First account')
    expect(wrapper.get('[role="status"]').text()).toContain('加载中')
    auth.isAuthenticated = false
    await flushPromises()
    expect(wrapper.find('[data-embedded]').exists()).toBe(false)
    expect(getPlaza.mock.calls[1][0]?.signal?.aborted).toBe(true)
    late({ description: 'Private quote', groups: [] })
    await flushPromises()
    expect(wrapper.text()).not.toContain('Private quote')
    expect(wrapper.text()).toContain('Guest prices')
  })

  it('shows an accessible error without prices if the server declines the request', async () => {
    getPlaza.mockRejectedValueOnce(new Error('Unavailable'))
    const { wrapper } = mountView()
    await flushPromises()
    expect(wrapper.get('[role="alert"]').text()).toContain('加载模型广场失败')
    expect(wrapper.find('article').exists()).toBe(false)
  })
})
