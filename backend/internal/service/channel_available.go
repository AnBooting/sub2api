package service

import (
	"context"
	"fmt"
	"maps"
	"slices"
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
	GroupScopeModels   map[int64][]SupportedModel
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
	at := DeepSeekDisplayAt(ctx)
	policy := requestDeepSeekPeakPolicy(ctx, s.pricingService)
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

		supported, groupScopeModels := channelDisplayModels(ctx, s.pricingService, policy, ch, groupByID, at)

		out = append(out, AvailableChannel{
			ID:                 ch.ID,
			Name:               ch.Name,
			Description:        ch.Description,
			Status:             ch.Status,
			BillingModelSource: ch.BillingModelSource,
			RestrictModels:     ch.RestrictModels,
			Groups:             groups,
			SupportedModels:    supported,
			GroupScopeModels:   groupScopeModels,
		})
	}

	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// 可用渠道和模型广场按同一请求快照报价。仅选中部分分组时，同一渠道最多需要两份报价。
func channelDisplayModels[T any](ctx context.Context, ps *PricingService, policy DeepSeekPeakPolicy, ch *Channel, activeGroups map[int64]T, at time.Time) ([]SupportedModel, map[int64][]SupportedModel) {
	supported := ch.SupportedModels()
	if ps == nil {
		return supported, nil
	}
	var groupScopeModels map[int64][]SupportedModel
	if policy.Mode == "selected" && !policy.applies(ch.ID, 0, true) {
		var scoped []SupportedModel
		for _, gid := range ch.GroupIDs {
			if _, active := activeGroups[gid]; !active || !policy.applies(0, gid, true) {
				continue
			}
			if groupScopeModels == nil {
				groupScopeModels = make(map[int64][]SupportedModel)
				scoped = slices.Clone(supported)
				fillGlobalPricingForScope(ctx, ps, policy, scoped, ch.ID, gid, at)
			}
			groupScopeModels[gid] = scoped
		}
	}
	fillGlobalPricingForScope(ctx, ps, policy, supported, ch.ID, 0, at)
	return supported, groupScopeModels
}

func fillGlobalPricingForScope(ctx context.Context, ps *PricingService, policy DeepSeekPeakPolicy, models []SupportedModel, channelID, groupID int64, at time.Time) {
	for i := range models {
		m := &models[i]
		model := ps.canonicalPricingModel(m.Name)
		manual := !pricingNeedsFallback(m.Pricing)
		customTime := m.Pricing != nil && m.Pricing.TimePricing != nil
		deepSeek := isDeepSeekModel(model)
		usePeak := deepSeek && policy.applies(channelID, groupID, manual || customTime)
		if !manual && ps.RequiresNativeCNY(model) {
			price, err := ps.nativePricingForPeakAt(ctx, model, at, policy.applies(channelID, groupID, customTime))
			if err != nil || price == nil || price.NativeCard == nil {
				m.Pricing = nil
				continue
			}
			// 原币卡已按渠道和时点定价，不能再次乘峰谷倍率。
			rates := price.NativeCard.ratesAt(0, at)
			p := displayPricingCopy(m.Pricing)
			p.Currency, p.BillingMode = "CNY", BillingModeToken
			p.InputPrice, p.OutputPrice = nativePerToken(rates.Input), nativePerToken(rates.Output)
			p.CacheWritePrice, p.CacheReadPrice = nativePerToken(rates.CacheWrite), nativePerToken(rates.CacheRead)
			if price.NativeCard.deepSeek && !price.NativeCard.peakDisabled {
				p.TimePricing = nil
			}
			m.Pricing = p
			continue
		}

		var overrides tokenPriceOverrides
		if !manual {
			lp := ps.GetModelPricing(model)
			if lp == nil {
				continue
			}
			m.Pricing = synthesizePricingFromLiteLLM(lp, m.Pricing)
			if deepSeek && m.Pricing.BillingMode == BillingModeToken {
				overrides = lp.priceOverrides
				input, output, read := deepSeekUSDBaseRates(model)
				if !overrides.input {
					m.Pricing.InputPrice = &input
				}
				if !overrides.output {
					m.Pricing.OutputPrice = &output
				}
				if !overrides.cacheRead {
					m.Pricing.CacheReadPrice = &read
				}
			}
		}
		if usePeak && (m.Pricing.BillingMode == "" || m.Pricing.BillingMode == BillingModeToken) {
			if manual {
				m.Pricing = displayPricingCopy(m.Pricing)
			}
			m.Pricing.TimePricing = nil
			scaleDisplayPrices(m.Pricing, deepseekPeakMultiplierWithCalendar(at, requestDeepseekCalendar(ctx, ps, at)), overrides)
		}
	}
}

func displayPricingCopy(original *ChannelModelPricing) *ChannelModelPricing {
	if original == nil {
		return &ChannelModelPricing{}
	}
	p := original.Clone()
	return &p
}

// Clone 的单价指针与原卡共享，只替换指针，不就地修改金额或倍率。
func scaleDisplayPrices(p *ChannelModelPricing, multiplier float64, overrides tokenPriceOverrides) {
	scale := func(prices ...**float64) {
		for _, price := range prices {
			if *price != nil {
				value := **price * multiplier
				*price = &value
			}
		}
	}
	if !overrides.input {
		scale(&p.InputPrice)
	}
	if !overrides.output {
		scale(&p.OutputPrice)
	}
	if !overrides.cacheRead {
		scale(&p.CacheReadPrice)
	}
	// 与 scaleDeepSeekTokenPricing 一致，显式 12h 写入单价不乘峰谷倍率。
	scale(&p.CacheWritePrice, &p.CacheWrite1hPrice, &p.ImageInputPrice, &p.ImageOutputPrice)
	for i := range p.Intervals {
		tier := &p.Intervals[i]
		scale(&tier.InputPrice, &tier.OutputPrice, &tier.CacheWritePrice, &tier.CacheWrite1hPrice, &tier.CacheReadPrice)
	}
}

func pricingNeedsFallback(p *ChannelModelPricing) bool {
	// 手填人民币卡即使不完整，也不能用目录价替代。
	if p == nil {
		return true
	}
	if hasManualTokenRates(p) || p.PerRequestPrice != nil {
		return false
	}
	for i := range p.Intervals {
		if p.Intervals[i].PerRequestPrice != nil {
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
// 目录明确声明的零价与缺失单价分开展示。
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

	p := displayPricingCopy(existing)
	p.BillingMode = mode
	p.ImageOutputPrice = nonZeroPtr(lp.OutputCostPerImageToken)
	p.InputPrice = displayTokenRate(lp.InputCostPerToken, lp.TokenPricePresence.Input || lp.priceOverrides.input)
	p.OutputPrice = displayTokenRate(lp.OutputCostPerToken, lp.TokenPricePresence.Output || lp.priceOverrides.output)
	if mode == BillingModeImage || mode == BillingModePerRequest {
		p.PerRequestPrice = nonZeroPtr(lp.OutputCostPerImage)
		return p
	}
	p.Currency = "USD"
	p.CacheWritePrice = displayTokenRate(lp.CacheCreationInputTokenCost, lp.TokenPricePresence.CacheWrite)
	p.CacheWrite1hPrice = nonZeroPtr(lp.CacheCreationInputTokenCostAbove1hr)
	p.CacheReadPrice = displayTokenRate(lp.CacheReadInputTokenCost, lp.TokenPricePresence.CacheRead || lp.priceOverrides.cacheRead)
	return p
}

func displayTokenRate(value float64, explicit bool) *float64 {
	if explicit {
		return &value
	}
	return nonZeroPtr(value)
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
