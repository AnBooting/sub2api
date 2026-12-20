import { mount, RouterLinkStub } from '@vue/test-utils'
import { nextTick } from 'vue'
import { afterEach, describe, expect, it, vi } from 'vitest'
import AuthLayout from '@/components/layout/AuthLayout.vue'
import { setClassic } from '@/composables/useInterface'
import HomeView from '../HomeView.vue'

const { app, auth } = vi.hoisted(() => ({
  app: {
    siteName: 'Custom Gateway',
    siteLogo: '/brand.svg',
    cachedPublicSettings: {} as Record<string, unknown>,
    publicSettingsLoaded: true,
    fetchPublicSettings: vi.fn(),
  },
  auth: { isAuthenticated: false, isAdmin: false, checkAuth: vi.fn() },
}))
vi.mock('@/stores', () => ({ useAppStore: () => app, useAuthStore: () => auth }))
vi.mock('@/stores/app', () => ({ useAppStore: () => app }))
vi.mock('vue-i18n', async (original) => ({
  ...(await original<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key }),
}))

const global = {
  stubs: { RouterLink: RouterLinkStub, LocaleSwitcher: true, HomeScene: true, DeveloperResources: true },
}

afterEach(() => {
  setClassic(false)
  app.cachedPublicSettings = {}
  auth.isAuthenticated = auth.isAdmin = false
  vi.clearAllMocks()
})

describe('Classic public interface', () => {
  it('switches the home in place, preserving brand, visitor access and the scene picker', async () => {
    app.cachedPublicSettings = {
      site_subtitle: 'One API',
      model_plaza_enabled: true,
      model_plaza_require_auth: true,
      doc_url: 'javascript:alert(1)',
    }
    const wrapper = mount(HomeView, { global })
    expect(wrapper.find('.gateway-home').exists()).toBe(true)
    setClassic(true)
    await nextTick()
    expect(wrapper.get('.terminal-window').text()).toContain('/v1/messages')
    expect(wrapper.get('h1').text()).toBe(app.siteName)
    expect(wrapper.get('header img').attributes('src')).toBe(app.siteLogo)
    expect(wrapper.get('main').text()).toContain('One API')
    expect(wrapper.findAll('main h3')).toHaveLength(3)
    expect(wrapper.find('a[href^="javascript:"]').exists()).toBe(false)
    expect(wrapper.findAllComponents(RouterLinkStub).map((link) => link.props('to'))).toEqual([
      '/login',
      '/login',
    ])
    expect(wrapper.find('.gateway-home').exists()).toBe(false)
    expect(wrapper.get('[data-interface="classic"]').attributes('aria-pressed')).toBe('true')
    setClassic(false)
    await nextTick()
    expect(wrapper.find('.gateway-home').exists()).toBe(true)
    expect(auth.checkAuth).toHaveBeenCalledOnce()
    wrapper.unmount()
  })

  it('keeps compact home with the original centered brand and admin destination', () => {
    setClassic(true)
    app.cachedPublicSettings = { compact_home_enabled: true, model_plaza_enabled: true }
    auth.isAuthenticated = auth.isAdmin = true
    const wrapper = mount(HomeView, { global })
    const compact = wrapper.get('[data-testid="compact-home"]')
    expect(compact.get('main img').attributes('src')).toBe(app.siteLogo)
    expect(compact.find('.terminal-window').exists()).toBe(false)
    expect(compact.find('[data-interface="classic"]').exists()).toBe(true)
    expect(compact.findAllComponents(RouterLinkStub).map((link) => link.props('to'))).toEqual([
      '/model-plaza',
      '/admin/dashboard',
      '/admin/dashboard',
    ])
    wrapper.unmount()
  })

  it('gives custom HTML priority over the classic and compact layouts', () => {
    setClassic(true)
    app.cachedPublicSettings = { compact_home_enabled: true, home_content: '<main>Custom</main>' }
    const wrapper = mount(HomeView, { global })
    expect(wrapper.text()).toBe('Custom')
    wrapper.unmount()
  })

  it.each([true, false])('keeps authentication content mounted when switching (login=%s)', async (login) => {
    app.cachedPublicSettings = { site_subtitle: 'Custom subtitle' }
    const wrapper = mount(AuthLayout, {
      props: { login },
      global,
      slots: { default: '<form><input /><button>SSO</button></form>', footer: '<a>Register</a>' },
    })
    const form = wrapper.get('form').element
    setClassic(true)
    await nextTick()
    expect(wrapper.get('.card-glass form').element).toBe(form)
    expect(wrapper.find('.login-intro').exists()).toBe(false)
    expect(wrapper.get('h1').text()).toBe(app.siteName)
    expect(wrapper.text()).toContain('Custom subtitle')
    expect(wrapper.text()).toContain('Register')
    expect(wrapper.find('[data-interface="classic"]').exists()).toBe(true)
    setClassic(false)
    await nextTick()
    expect(wrapper.get('.auth-panel form').element).toBe(form)
    expect(wrapper.find('.login-intro').exists()).toBe(login)
    expect(app.fetchPublicSettings).toHaveBeenCalledOnce()
    wrapper.unmount()
  })
})
