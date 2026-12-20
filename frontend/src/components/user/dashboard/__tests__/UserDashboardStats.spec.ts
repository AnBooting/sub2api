import { describe, it, expect, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'

// t() 回显 key；带参数时附上 JSON，便于断言计数
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
    }),
  }
})

import UserDashboardStats from '../UserDashboardStats.vue'
import { configureBillingCredits } from '@/utils/billingCredits'
import type { UserDashboardStats as UserStatsType, PlatformDashboardStats } from '@/api/usage'
import type { PlatformQuotaItem } from '@/types'

function makeStats(over: Partial<UserStatsType> = {}): UserStatsType {
  return {
    total_api_keys: 1,
    active_api_keys: 1,
    total_requests: 0,
    total_input_tokens: 0,
    total_output_tokens: 0,
    total_cache_creation_tokens: 0,
    total_cache_read_tokens: 0,
    total_tokens: 0,
    total_cost: 0,
    total_actual_cost: 0,
    wallet_cost_24h: 0,
    wallet_cost_7d: 0,
    wallet_cost_30d: 0,
    today_requests: 0,
    today_input_tokens: 0,
    today_output_tokens: 0,
    today_cache_creation_tokens: 0,
    today_cache_read_tokens: 0,
    today_tokens: 0,
    today_cost: 0,
    today_actual_cost: 0,
    average_duration_ms: 0,
    rpm: 0,
    tpm: 0,
    by_platform: [],
    ...over,
  }
}

function usage(platform: string, cost: number): PlatformDashboardStats {
  return {
    platform,
    total_requests: 1,
    total_tokens: 10,
    total_actual_cost: cost,
    today_requests: 1,
    today_tokens: 10,
    today_actual_cost: cost,
  }
}

function quota(over: Partial<PlatformQuotaItem> & { platform: string }): PlatformQuotaItem {
  return {
    daily_limit_usd: null,
    weekly_limit_usd: null,
    monthly_limit_usd: null,
    daily_usage_usd: 0,
    weekly_usage_usd: 0,
    monthly_usage_usd: 0,
    ...over,
  } as PlatformQuotaItem
}

function mountStats(stats: UserStatsType | null, platformQuotas: PlatformQuotaItem[] | null = null, isSimple = false) {
  return mount(UserDashboardStats, {
    props: { stats, balance: 0, isSimple, platformQuotas },
    global: { stubs: { Icon: true, RouterLink: true } },
  })
}

/** 渲染出的平台卡片，按 DOM 顺序返回 data-platform */
function cardPlatforms(w: VueWrapper): string[] {
  return w.findAll('[data-testid="platform-card"]').map((c) => c.attributes('data-platform') ?? '')
}

describe('钱包消耗与预计可用时间', () => {
  it('keeps verified today and the 24h wallet while hiding incomplete totals and forecasts', async () => {
    const w = mountStats(makeStats({
      total_requests: null, total_tokens: null, total_actual_cost: null, total_cost: null, average_duration_ms: null,
      today_requests: 12, today_tokens: 200, today_actual_cost: 3.25,
      wallet_cost_24h: 3.25, wallet_cost_7d: null, wallet_cost_30d: null,
      by_platform: [{ ...usage('openai', 3.25), total_actual_cost: null, total_tokens: null, total_requests: null }],
    }))
    await w.setProps({ balance: 13 })
    const cards = w.get('.usage-cards').text()
    expect(cards).toContain('dashboard.todayRequests12')
    expect(cards).toContain('3.2500 Credit')
    expect(cards).toContain('dashboard.totalTokensusageStatsIncomplete.short')
    expect(cards).not.toContain('0ms')
    const platform = w.get('[data-platform="openai"]').text()
    expect(platform).toContain('3.2500 Credit')
    expect(platform).toContain('usageStatsIncomplete.short')
    const wallet = w.get('.wallet-history')
    expect(wallet.findAll('button').map(b => b.get('strong').text())).toEqual(['3.25 Credit', 'usageStatsIncomplete.short', 'usageStatsIncomplete.short'])
    expect(wallet.text()).not.toContain('dashboard.walletNoSpend')
    expect(wallet.text()).not.toContain('dashboard.walletDaily')
    await wallet.findAll('button')[0].trigger('click')
    expect(wallet.text()).toContain('dashboard.walletDays:{"count":4}')
    w.unmount()
  })

  it('distinguishes unavailable current metrics from a verified zero', () => {
    const w = mountStats(makeStats({
      today_requests: null, today_tokens: null, today_actual_cost: null, today_cost: null, rpm: null, tpm: null,
    }))
    const cards = w.get('.usage-cards').text()
    expect(cards).toContain('dashboard.todayRequestsusageStatsIncomplete.short')
    expect(cards).toContain('dashboard.todayTokensusageStatsIncomplete.short')
    expect(cards).toContain('dashboard.performanceusageStatsIncomplete.short')
    expect(cards).toContain('dashboard.totalTokens0')
    w.unmount()
  })

  it('shows balance and platform quotas without inventing usage when the summary is unavailable', async () => {
    const wrapper = mountStats(null, [quota({ platform: 'gemini', daily_limit_usd: 10, daily_usage_usd: 2.5 })])
    await wrapper.setProps({ balance: 6 })
    expect(wrapper.get('.wallet').text()).toContain('6.00')
    const platform = wrapper.get('[data-platform="gemini"]')
    expect(platform.text()).toContain('2.50 Credit / 10.00 Credit')
    expect(platform.text()).not.toContain('$')
    expect(platform.text()).not.toContain('dashboard.todayCost')
    expect(wrapper.text()).not.toContain('dashboard.todayRequests')
    expect(wrapper.find('.wallet-history').exists()).toBe(false)
  })

  it('uses the selected wallet window and available balance without subtracting holds twice', async () => {
    const w = mountStats(makeStats({ wallet_cost_24h: 12, wallet_cost_7d: 14, wallet_cost_30d: 30, total_actual_cost: 500 }))
    await w.setProps({ balance: 6, frozenBalance: 4 })
    const panel = w.get('.wallet-history')
    const periods = panel.findAll('button')
    expect(periods.map(b => b.get('strong').text())).toEqual(['12.00 Credit', '14.00 Credit', '30.00 Credit'])
    expect(periods[1].attributes('aria-pressed')).toBe('true')
    expect(panel.text()).toContain('dashboard.walletDays:{"count":3}')
    expect(panel.text()).toContain('2.00 Credit')
    await periods[0].trigger('click')
    expect(panel.text()).toContain('dashboard.walletHours:{"count":12}')
    await periods[2].trigger('click')
    expect(panel.text()).toContain('dashboard.walletDays:{"count":6}')
    w.unmount()
  })

  it('distinguishes no recent spend from an exhausted balance and respects simple mode', async () => {
    const w = mountStats(makeStats())
    expect(w.get('.wallet-history').text()).toContain('dashboard.walletEmpty')
    await w.setProps({ balance: 2 })
    expect(w.get('.wallet-history').text()).toContain('dashboard.walletNoSpend')
    await w.setProps({ isSimple: true })
    expect(w.find('.wallet-history').exists()).toBe(false)
    w.unmount()
  })
})

describe('UserDashboardStats 按平台拆分', () => {
  it('keeps small quota usage, limits and remaining amounts distinct from zero', () => {
    const w = mountStats(makeStats(), [
      quota({ platform: 'openai', daily_limit_usd: 0.004, daily_usage_usd: 0.001 }),
    ])
    const card = w.get('[data-platform="openai"]').text()
    expect(card).toContain('0.001000 Credit / 0.004000 Credit')
    expect(card).toContain('dashboard.quotaLeft · 0.003000 Credit')
    w.unmount()
  })

  it('keeps large balances, actual spend, standard cost and remaining quotas distinct', async () => {
    const w = mountStats(makeStats({ total_actual_cost: 12, total_cost: 120 }), [
      quota({ platform: 'openai', daily_limit_usd: 10, daily_usage_usd: 2.5, weekly_limit_usd: 15, weekly_usage_usd: 16 }),
    ])
    await w.setProps({ balance: 1356.5 })
    expect(w.get('.wallet').text()).toContain('1356.50 Credit')
    expect(w.get('.usage-cards').text()).toContain('12.0000 Credit')
    expect(w.get('.usage-cards').text()).toContain('120.0000 Credit')
    const card = w.get('[data-platform="openai"]').text()
    expect(card).toContain('dashboard.quotaLeft · 7.50 Credit')
    expect(card).toContain('dashboard.quotaLeft · 0.00 Credit')
    w.unmount()
  })

  it.each([false, true])('keeps 100 balance and 38.5 historic consumption as Credit in native-CNY mode=%s', async (enabled) => {
    configureBillingCredits(enabled)
    const wrapper = mountStats(makeStats({ total_actual_cost: 38.5, today_actual_cost: 38.5 }))
    await wrapper.setProps({ balance: 100 })
    expect(wrapper.text()).toContain('100.00 Credit')
    expect(wrapper.text()).toContain('38.5000 Credit')
    expect(wrapper.text()).not.toContain('$38.5')
    configureBillingCredits(false)
    wrapper.unmount()
  })
  it('只有用量的平台才产生卡片；三档全空的限额记录不产生卡片', () => {
    const w = mountStats(
      makeStats({ total_actual_cost: 0.03, today_actual_cost: 0.03, by_platform: [usage('grok', 0.03)] }),
      [
        quota({ platform: 'anthropic' }),
        quota({ platform: 'openai' }),
        quota({ platform: 'gemini' }),
        quota({ platform: 'grok' }),
      ]
    )
    expect(cardPlatforms(w)).toEqual(['grok'])
    expect(w.text()).toContain('dashboard.platformCount:{"count":1}')
    expect(w.html()).not.toContain('dashboard.platformQuota.title')
  })

  it('配置了限额但没有用量的平台也产生卡片，并渲染配额区', () => {
    const w = mountStats(
      makeStats({ total_actual_cost: 0.03, today_actual_cost: 0.03, by_platform: [usage('grok', 0.03)] }),
      [quota({ platform: 'openai', daily_limit_usd: 10, daily_usage_usd: 2.5 }), quota({ platform: 'anthropic' })]
    )
    // 固定顺序：openai 排在 grok 前
    expect(cardPlatforms(w)).toEqual(['openai', 'grok'])
    expect(w.text()).toContain('dashboard.platformQuota.title')
    expect(w.text()).toContain('dashboard.platformCount:{"count":2}')
  })

  it('同一平台既有用量又有限额只产生一张卡片', () => {
    const w = mountStats(
      makeStats({ total_actual_cost: 1, today_actual_cost: 1, by_platform: [usage('openai', 1)] }),
      [quota({ platform: 'openai', daily_limit_usd: 10, daily_usage_usd: 1 })]
    )
    expect(cardPlatforms(w)).toEqual(['openai'])
    expect(w.text()).toContain('dashboard.platformQuota.title')
  })

  it('限额为 0 的平台视为已配置，渲染禁用态', () => {
    const w = mountStats(makeStats(), [quota({ platform: 'gemini', weekly_limit_usd: 0 })])
    expect(cardPlatforms(w)).toEqual(['gemini'])
    expect(w.text()).toContain('dashboard.platformQuota.disabled')
    expect(w.text()).toContain('dashboard.platformCount:{"count":1}')
  })

  it('固定顺序之外的平台也产生卡片，并排在固定顺序之后', () => {
    const w = mountStats(
      makeStats({ total_actual_cost: 0.5, today_actual_cost: 0, by_platform: [usage('kimi', 0.3), usage('anthropic', 0.2)] })
    )
    expect(cardPlatforms(w)).toEqual(['anthropic', 'kimi'])
    expect(w.text()).toContain('Kimi')
  })

  it('TypeSafe 使用 Jev 标签并位于未知平台之前', () => {
    const w = mountStats(
      makeStats({ total_actual_cost: 0.5, today_actual_cost: 0, by_platform: [usage('kimi', 0.3), usage('typesafe', 0.2)] })
    )
    expect(cardPlatforms(w)).toEqual(['typesafe', 'kimi'])
    expect(w.text()).toContain('TypeSafe / Jev')
  })

  it('总值大于各平台之和时追加"其他"卡片，且不计入平台计数', () => {
    const w = mountStats(
      makeStats({ total_actual_cost: 1.0, today_actual_cost: 0, by_platform: [usage('anthropic', 0.4)] })
    )
    expect(cardPlatforms(w)).toEqual(['anthropic', '__other__'])
    expect(w.text()).toContain('dashboard.platformOther')
    expect(w.text()).toContain('dashboard.platformCount:{"count":1}')
  })

  it('没有任何用量也没有配置限额时不渲染整块', () => {
    const w = mountStats(makeStats(), [quota({ platform: 'anthropic' }), quota({ platform: 'openai' })])
    expect(w.html()).not.toContain('dashboard.platformBreakdown')
    expect(cardPlatforms(w)).toEqual([])
  })

  it('简易模式不渲染整块', () => {
    const w = mountStats(makeStats({ by_platform: [usage('openai', 1)] }), null, true)
    expect(w.html()).not.toContain('dashboard.platformBreakdown')
  })
})
