import { enableAutoUnmount, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { setClassic } from '@/composables/useInterface'
import SubscriptionProgressMini from '../SubscriptionProgressMini.vue'
const store = vi.hoisted(() => ({ activeSubscriptions: [] as unknown[], hasActiveSubscriptions: true, fetchActiveSubscriptions: vi.fn().mockResolvedValue(undefined) }))
vi.mock('@/stores', () => ({ useSubscriptionStore: () => store }))
vi.mock('@/utils/featureFlags', () => ({ FeatureFlags: { subscription: 'subscription' }, isFeatureFlagEnabled: () => true }))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
  // 组件用到 @/utils/billingCredits → @/i18n，后者在模块加载时就会调用 createI18n。
  createI18n: () => ({ global: { locale: { value: 'en' }, setLocaleMessage: () => {} } }),
}))
enableAutoUnmount(afterEach)
beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(new Date(2026, 8, 22, 12)) })
afterEach(() => vi.useRealTimers())
afterEach(() => setClassic(false))
it('keeps the subscription trigger visible when switching from the blue header to classic glass', async () => {
  store.activeSubscriptions = [{ id: 1, group_id: 1, group: { name: 'Plan' } }]
  const w = mount(SubscriptionProgressMini, { global: { stubs: { Icon: true, RouterLink: true } } })
  const trigger = w.get('button')
  expect(trigger.classes()).toContain('text-on-signal')
  await trigger.trigger('click')
  const menu = w.get('.dropdown').html()
  setClassic(true)
  await nextTick()
  expect(trigger.classes()).toContain('text-tax-plum-600')
  expect(trigger.classes()).toContain('dark:text-tax-plum-400')
  expect(trigger.find('.text-on-signal').exists()).toBe(false)
  expect(w.get('.dropdown').html()).toBe(menu)
  setClassic(false)
  await nextTick()
  expect(trigger.classes()).toContain('text-on-signal')
})

describe('quota usage in the customer Credit unit', () => {
  it('shows the usage and the limit as Credit instead of a bare dollar amount', async () => {
    store.activeSubscriptions = [{
      id: 1,
      group_id: 1,
      expires_at: '2026-09-30T00:00:00Z',
      group: { name: 'Plan', daily_limit_usd: 100 },
      daily_usage_usd: 30,
    }]
    const w = mount(SubscriptionProgressMini, { global: { stubs: { Icon: true, RouterLink: true } } })
    await w.get('button').trigger('click')
    expect(w.text()).toContain('30.00 Credit/100.00 Credit')
    expect(w.text()).not.toContain('$30')
  })
})

describe('subscription expiry calendar labels', () => {
  it.each([
    [new Date(2026, 8, 22, 18), 'expiresToday'],
    [new Date(2026, 8, 23, 18), 'expiresTomorrow'],
    [new Date(2026, 8, 22, 12), 'expired'],
    [new Date(2026, 8, 25, 12), 'daysRemaining'],
  ])('labels %s as %s', async (expires, label) => {
    store.activeSubscriptions = [{ id: 1, group_id: 1, expires_at: expires.toISOString(), group: { name: 'Plan' } }]
    const w = mount(SubscriptionProgressMini, { global: { stubs: { Icon: true, RouterLink: true } } })
    await w.get('button').trigger('click')
    expect(w.text()).toContain('subscriptionProgress.' + label)
  })
})
