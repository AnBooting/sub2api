package service

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"
)

// AvailableGroupRef 渠道视图中关联分组的简要信息。
//
// 用户侧「可用渠道」页面据此展示：专属分组 vs 公开分组（IsExclusive）、
// 订阅 vs 标准（SubscriptionType）、默认倍率（RateMultiplier）与高峰倍率规则。
// 用户专属倍率不在这里暴露，前端自己通过 /groups/rates 拉取，和 API 密钥页面保持一致。
type AvailableGroupRef struct {
	ID                 int64
	Name               string
	I18n               GroupI18n
	Platform           string
	SubscriptionType   string
	RateMultiplier     float64
	PeakRateEnabled    bool
	PeakStart          string
	PeakEnd            string
	PeakRateMultiplier float64
	IsExclusive        bool
}

// AvailableChannel 可用渠道视图：用于「可用渠道」页面展示渠道基础信息 +
// 关联的分组 + 推导出的支持模型列表（无通配符）。
type AvailableChannel struct {
	ID                 int64
	Name               string
	Description        string
	Status             string
	BillingModelSource string
	RestrictModels     bool
	Groups             []AvailableGroupRef
	SupportedModels    []SupportedModel
}

// ListAvailable 返回所有渠道的可用视图：每个渠道附带关联分组信息与支持模型列表。
//
// 支持模型通过 (*Channel).SupportedModels() 计算（mapping ∪ pricing 并联）。
// 对于渠道未配置定价的模型，进一步用 PricingService 的全局 LiteLLM 数据合成
// 一份展示用定价，让用户看到默认价格而非"未配置"。
//
// 关联分组信息通过 groupRepo.ListActive 查询后按 ID 映射；渠道 GroupIDs 中未在活跃列表中
// 的分组（已停用或删除）会被忽略。
//
// 前置条件：s.groupRepo 必须非 nil（由 wire DI 保证）。直接 nil-deref 用于 fail-fast，
// 避免静默掩盖注入缺失。
func (s *ChannelService) ListAvailable(ctx context.Context) ([]AvailableChannel, error) {
	channels, err := s.repo.ListAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}

	groups, err := s.groupRepo.ListActive(ctx)
	if err != nil {
		return nil, fmt.Errorf("list active groups: %w", err)
	}
	groupByID := make(map[int64]AvailableGroupRef, len(groups))
	for i := range groups {
		g := groups[i]
		groupByID[g.ID] = AvailableGroupRef{
			ID:                 g.ID,
			Name:               g.Name,
			I18n:               g.I18n,
			Platform:           g.Platform,
			SubscriptionType:   g.SubscriptionType,
			RateMultiplier:     g.RateMultiplier,
			PeakRateEnabled:    g.PeakRateEnabled,
			PeakStart:          g.PeakStart,
			PeakEnd:            g.PeakEnd,
			PeakRateMultiplier: g.PeakRateMultiplier,
			IsExclusive:        g.IsExclusive,
		}
	}

	out := make([]AvailableChannel, 0, len(channels))
	for i := range channels {
		ch := &channels[i]
		groups := make([]AvailableGroupRef, 0, len(ch.GroupIDs))
		for _, gid := range ch.GroupIDs {
			if ref, ok := groupByID[gid]; ok {
				groups = append(groups, ref)
			}
		}
		sort.SliceStable(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })

		ch.normalizeBillingModelSource()

		supported := ch.SupportedModels()
		fillGlobalPricingFallback(s.pricingService, supported, ch.ID, time.Now())

		out = append(out, AvailableChannel{
			ID:                 ch.ID,
			Name:               ch.Name,
			Description:        ch.Description,
			Status:             ch.Status,
			BillingModelSource: ch.BillingModelSource,
			RestrictModels:     ch.RestrictModels,
			Groups:             groups,
			SupportedModels:    supported,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// 可用渠道与模型广场共用：补齐未配置的目录价，按渠道范围显示当前 DeepSeek 单价。
// 只修改展示副本，不修改计费价卡。
func fillGlobalPricingFallback(pricingService *PricingService, models []SupportedModel, channelID int64, at time.Time) {
	if pricingService == nil {
		return
	}
	policy := pricingService.deepSeekPeakPolicy()
	for i := range models {
		original := models[i].Pricing
		customTime := original != nil && original.TimePricing != nil && isDeepSeekModel(models[i].Name)
		fallback := pricingNeedsFallback(original)
		if fallback {
			if pricingService.RequiresNativeCNY(models[i].Name) {
				if price, err := pricingService.nativePricingForChannelAt(models[i].Name, at, channelID, customTime); err == nil {
					rates := price.NativeCard.ratesAt(0, at)
					models[i].Pricing = &ChannelModelPricing{Currency: "CNY", BillingMode: BillingModeToken, InputPrice: nativePerToken(rates.Input), OutputPrice: nativePerToken(rates.Output), CacheWritePrice: nativePerToken(rates.CacheWrite), CacheReadPrice: nativePerToken(rates.CacheRead)}
					if customTime && price.NativeCard.peakDisabled {
						models[i].Pricing.TimePricing = original.TimePricing
					}
				} else {
					models[i].Pricing = nil
				}
				continue
			}
			if lp := pricingService.GetModelPricing(models[i].Name); lp != nil {
				models[i].Pricing = synthesizePricingFromLiteLLM(lp, original)
				if customTime {
					models[i].Pricing.TimePricing = original.TimePricing
				}
			}
		}
		p := models[i].Pricing
		if p == nil || (p.BillingMode != "" && p.BillingMode != BillingModeToken) || !isDeepSeekModel(models[i].Name) {
			continue
		}
		if fallback && p.Currency == "USD" {
			input, output, cacheRead := deepSeekUSDBaseRates(models[i].Name, at)
			p.InputPrice, p.OutputPrice, p.CacheReadPrice = &input, &output, &cacheRead
		}
		if !policy.applies(channelID, !fallback || customTime) {
			continue
		}
		multiplier := deepseekPeakMultiplierWithCalendar(at, pricingService.deepseekCalendarAt(at))
		// Clone retains pointers to the stored prices: replace them, never edit them.
		display := p.Clone()
		display.TimePricing = nil
		scale := func(prices ...**float64) {
			for _, price := range prices {
				if *price != nil {
					value := **price * multiplier
					*price = &value
				}
			}
		}
		scale(&display.InputPrice, &display.OutputPrice, &display.CacheWritePrice, &display.CacheWrite1hPrice, &display.CacheReadPrice, &display.ImageInputPrice, &display.ImageOutputPrice)
		for j := range display.Intervals {
			tier := &display.Intervals[j]
			scale(&tier.InputPrice, &tier.OutputPrice, &tier.CacheWritePrice, &tier.CacheWrite1hPrice, &tier.CacheReadPrice)
		}
		models[i].Pricing = &display
	}
}

// pricingNeedsFallback 判定一个 ChannelModelPricing 是否需要走全局回落。
// 价格全部缺失（无 flat 字段且无任何带价 interval）即视为未配置。
func pricingNeedsFallback(p *ChannelModelPricing) bool {
	if p == nil {
		return true
	}
	if p.InputPrice != nil || p.OutputPrice != nil ||
		p.CacheWritePrice != nil || p.CacheWrite1hPrice != nil || p.CacheReadPrice != nil ||
		p.ImageOutputPrice != nil || p.PerRequestPrice != nil {
		return false
	}
	for _, iv := range p.Intervals {
		if iv.InputPrice != nil || iv.OutputPrice != nil ||
			iv.CacheWritePrice != nil || iv.CacheWrite1hPrice != nil || iv.CacheReadPrice != nil ||
			iv.PerRequestPrice != nil {
			return false
		}
	}
	return true
}

// synthesizePricingFromLiteLLM 把 LiteLLM 的定价数据转成 ChannelModelPricing 形态，
// 仅用于展示。
//
// 计费模式优先级：
//  1. 渠道已选 BillingMode（admin 在 UI 里选了 image / per_request 但没填价的场景，
//     按选定模式合成对应字段）
//  2. LiteLLM mode="image_generation" → image
//  3. 默认 token
//
// LiteLLM 中字段 0 视为未配置，不带入展示。
func synthesizePricingFromLiteLLM(lp *LiteLLMModelPricing, existing *ChannelModelPricing) *ChannelModelPricing {
	if lp == nil {
		return existing
	}

	mode := BillingModeToken
	switch {
	case existing != nil && existing.BillingMode != "":
		mode = existing.BillingMode
	case lp.Mode == "image_generation":
		mode = BillingModeImage
	}

	if mode == BillingModeImage || mode == BillingModePerRequest {
		return &ChannelModelPricing{
			BillingMode:                mode,
			PerRequestPrice:            nonZeroPtr(lp.OutputCostPerImage),
			ImageOutputPrice:           nonZeroPtr(lp.OutputCostPerImageToken),
			InputPrice:                 nonZeroPtr(lp.InputCostPerToken),
			OutputPrice:                nonZeroPtr(lp.OutputCostPerToken),
			ReasoningEffortMultipliers: reasoningEffortMultipliersFromPricing(existing),
		}
	}
	return &ChannelModelPricing{
		BillingMode:                mode,
		Currency:                   "USD",
		InputPrice:                 nonZeroPtr(lp.InputCostPerToken),
		OutputPrice:                nonZeroPtr(lp.OutputCostPerToken),
		CacheWritePrice:            nonZeroPtr(lp.CacheCreationInputTokenCost),
		CacheWrite1hPrice:          nonZeroPtr(lp.CacheCreationInputTokenCostAbove1hr),
		CacheReadPrice:             nonZeroPtr(lp.CacheReadInputTokenCost),
		ImageOutputPrice:           nonZeroPtr(lp.OutputCostPerImageToken),
		ReasoningEffortMultipliers: reasoningEffortMultipliersFromPricing(existing),
	}
}

func reasoningEffortMultipliersFromPricing(pricing *ChannelModelPricing) map[string]float64 {
	if pricing == nil {
		return nil
	}
	return maps.Clone(pricing.ReasoningEffortMultipliers)
}

func nonZeroPtr(v float64) *float64 {
	if v == 0 {
		return nil
	}
	return &v
}
