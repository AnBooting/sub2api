import type { UserPricingInterval } from '@/api/channels'
import type { ModelPlazaGroup, PlazaModel } from '@/api/modelPlaza'
import { BILLING_MODE_IMAGE, BILLING_MODE_VIDEO } from '@/constants/channel'
import { resolveIntervalPrices } from '@/utils/pricing'

export function mediaRates(group: ModelPlazaGroup) {
  return {
    imageRateIndependent: group.image_rate_independent,
    imageRateMultiplier: group.image_rate_multiplier,
    videoRateIndependent: group.video_rate_independent,
    videoRateMultiplier: group.video_rate_multiplier
  }
}

export function independentRate(model: PlazaModel, rates: {
  imageRateIndependent?: boolean
  imageRateMultiplier?: number | null
  videoRateIndependent?: boolean
  videoRateMultiplier?: number | null
}) {
  if (model.pricing?.billing_mode === BILLING_MODE_VIDEO && rates.videoRateIndependent) {
    return Math.max(0, rates.videoRateMultiplier ?? 1)
  }
  if (model.pricing?.billing_mode === BILLING_MODE_IMAGE && rates.imageRateIndependent) {
    return rates.imageRateMultiplier ?? 1
  }
}

/** 上下文档位按下限升序展示(后端已升序,此处兜底)。 */
export function sortByContext(intervals: UserPricingInterval[]): UserPricingInterval[] {
  return [...intervals].sort((a, b) => a.min_tokens - b.min_tokens)
}

/** token 模式的阶梯定价(内联进输入/输出/缓存列)。 */
export function tokenIntervals(m: PlazaModel): UserPricingInterval[] {
  return sortByContext(m.pricing?.intervals ?? []).map(iv => resolveIntervalPrices(iv, m.pricing!))
}

/** 按次/按图/按秒模式的阶梯定价(仅保留配了按次价的档位)。 */
export function requestIntervals(m: PlazaModel): UserPricingInterval[] {
  return (m.pricing?.intervals ?? []).filter((iv) => iv.per_request_price != null)
}

export function requestUnit(model: PlazaModel) {
  switch (model.pricing?.billing_mode) {
    case BILLING_MODE_IMAGE:
      return { label: 'modelPlaza.table.perImage', unit: 'modelPlaza.table.perUnitImage' }
    case BILLING_MODE_VIDEO:
      return { label: 'modelPlaza.table.perSecond', unit: 'availableChannels.pricing.unitPerSecond' }
    default:
      return { label: 'modelPlaza.table.perRequest', unit: 'modelPlaza.table.perUnitRequest' }
  }
}

/**
 * 档位标签:优先后端/管理员给出的 tier_label,否则按区间生成统一形态——
 * 有上限为「≤上限」,末档为「>下限」;档位升序排列,相邻的 ≤100K / ≤200K 即表示 (100K,200K]。
 */
export function tierLabel(iv: UserPricingInterval): string {
  if (iv.tier_label) return iv.tier_label
  const { min_tokens: min, max_tokens: max } = iv
  return max == null ? `>${formatTokenCount(min)}` : `≤${formatTokenCount(max)}`
}

function formatTokenCount(n: number): string {
  if (n >= 1_000_000) return `${trimZero(n / 1_000_000)}M`
  if (n >= 1_000) return `${trimZero(n / 1_000)}K`
  return String(n)
}

function trimZero(n: number): string {
  return String(Math.round(n * 100) / 100)
}
