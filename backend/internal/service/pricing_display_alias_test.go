//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func displayAliasPricing(t *testing.T, native bool) (*BillingService, time.Time) {
	t.Helper()
	b := newNativeBillingTest(t)
	ps := b.pricingService
	data, err := ps.parsePricingData([]byte(`{
		"rolling-chat":{"alias_of":"flash-latest"},
		"flash-latest":{"alias_of":"deepseek-flash"},
		"deepseek-flash":{"input_cost_per_token":7e-6,"output_cost_per_token":8e-6,"cache_creation_input_token_cost":0,"cache_read_input_token_cost":0},
		"rolling-pro":{"alias_of":"pro-latest"},
		"pro-latest":{"alias_of":"deepseek-v4-pro"},
		"deepseek-v4-pro":{"input_cost_per_token":7e-6,"output_cost_per_token":8e-6,"cache_creation_input_token_cost":0,"cache_read_input_token_cost":0}
	}`))
	require.NoError(t, err)
	ps.pricingData = data
	require.NoError(t, ps.UpdateControls(context.Background(), PricingControls{
		NativeCNYEnabled: native, DeepSeekPeak: &DeepSeekPeakPolicy{Mode: "selected", ChannelIDs: []int64{9}},
	}))
	return b, time.Date(2026, 10, 12, 10, 0, 0, 0, deepSeekLocation)
}

func TestPricingDisplayAliasUSDAndDefault(t *testing.T) {
	b, peak := displayAliasPricing(t, false)
	ps := b.pricingService
	for _, tc := range []struct {
		id   int64
		want float64
	}{{9, 1.32}, {10, 0.66}} {
		models := []SupportedModel{{Name: "rolling-pro"}, {Name: "deepseek-v4-pro"}}
		fillGlobalPricingFallback(ps, models, tc.id, peak)
		for _, m := range models {
			require.NotNil(t, m.Pricing)
			require.InDelta(t, tc.want, *m.Pricing.InputPrice*1e6, 1e-12)
			require.InDelta(t, tc.want*3, *m.Pricing.OutputPrice*1e6, 1e-12)
			require.Zero(t, *m.Pricing.CacheWritePrice)
		}
	}
	p, err := b.getModelPricingAt("rolling-pro", peak)
	require.NoError(t, err)
	snapshot := p.DefaultPricingSnapshot()
	require.False(t, snapshot.NativeCNY)
	require.InDelta(t, 0.66, snapshot.InputPrice*1e6, 1e-12)
	require.Equal(t, 7e-6, ps.pricingData["rolling-pro"].InputCostPerToken)
}

func TestPricingDisplayAliasOfficialSingleTier(t *testing.T) {
	b, peak := displayAliasPricing(t, false)
	ctx := context.Background()
	require.NoError(t, b.pricingService.UpdateControls(ctx, PricingControls{DeepSeekPeak: &DeepSeekPeakPolicy{Mode: "official"}}))
	plaza := &ModelPlazaService{billingService: b, resolver: NewModelPricingResolver(nil, b)}
	for _, model := range []string{"rolling-pro", "deepseek-v4-pro"} {
		for _, at := range []time.Time{peak, peak.Add(2 * time.Hour)} {
			t.Run(model+"/"+at.Format("15:04"), func(t *testing.T) {
				ref := plaza.lookupOfficialPricing(ctx, model, map[string]*PlazaOfficialPricing{}, at)
				require.NotNil(t, ref)
				require.Empty(t, ref.Intervals)
				require.Nil(t, ref.CacheWrite1hPrice)
				for _, tc := range []struct {
					tokens UsageTokens
					rate   *float64
				}{
					{UsageTokens{InputTokens: 1_000_000}, ref.InputPrice},
					{UsageTokens{OutputTokens: 1_000_000}, ref.OutputPrice},
					{UsageTokens{CacheReadTokens: 1_000_000}, ref.CacheReadPrice},
					{UsageTokens{CacheCreationTokens: 1_000_000}, ref.CacheWritePrice},
				} {
					require.NotNil(t, tc.rate)
					quote, err := b.CalculateTokenCostForRequest(TokenCostRequest{
						Ctx: ctx, Model: model, PricingAt: at, RateMultiplier: 1, Tokens: tc.tokens,
					})
					require.NoError(t, err)
					require.InDelta(t, quote.ActualCost, *tc.rate*1e6, 1e-10, "%+v", tc.tokens)
				}
			})
		}
	}
}

func TestPricingDisplayAliasOverride(t *testing.T) {
	ps := newPricingServiceWithOverride(t, `{"deepseek-flash":{"input_cost_per_token":3e-6,"cache_read_input_token_cost":0}}`)
	data, err := ps.parsePricingData([]byte(`{
		"rolling-chat":{"alias_of":"deepseek-flash"},
		"deepseek-flash":{"input_cost_per_token":7e-6,"output_cost_per_token":8e-6}
	}`))
	require.NoError(t, err)
	ps.pricingData = data
	models := []SupportedModel{{Name: "rolling-chat"}}
	fillGlobalPricingFallback(ps, models, 9, time.Date(2026, 10, 12, 10, 0, 0, 0, deepSeekLocation))
	p := models[0].Pricing
	require.NotNil(t, p)
	require.Equal(t, 3e-6, *p.InputPrice)
	require.Zero(t, *p.CacheReadPrice)
	require.InDelta(t, 1.2, *p.OutputPrice*1e6, 1e-12)
}

func TestPricingDisplayAliasManualAndTime(t *testing.T) {
	b, peak := displayAliasPricing(t, true)
	input, zero, write := 3e-6, 0.0, 5e-6
	original := &ChannelModelPricing{
		Models: []string{"rolling-chat"}, Currency: "USD", BillingMode: BillingModeToken,
		InputPrice: &input, OutputPrice: &input, CacheReadPrice: &zero, CacheWritePrice: &zero, CacheWrite1hPrice: &write,
		Intervals:   []PricingInterval{{InputPrice: &input, CacheWrite1hPrice: &write, CacheReadPrice: &zero}},
		TimePricing: &ChannelTimePricing{Timezone: "UTC", Periods: []ChannelTimePricingPeriod{{StartTime: "00:00", EndTime: "07:00", Multiplier: 4}}},
	}
	for _, at := range []time.Time{peak, peak.Add(2 * time.Hour)} {
		models := []SupportedModel{{Name: "rolling-chat", Pricing: original}}
		fillGlobalPricingFallback(b.pricingService, models, 9, at)
		got := models[0].Pricing
		require.NotSame(t, original, got)
		require.Equal(t, "USD", got.Currency)
		require.Nil(t, got.TimePricing)
		require.Zero(t, *got.CacheReadPrice)
		require.Zero(t, *got.Intervals[0].CacheReadPrice)
		if at.Equal(peak) {
			require.Equal(t, 6e-6, *got.InputPrice)
			require.Equal(t, 10e-6, *got.CacheWrite1hPrice)
			require.Equal(t, 10e-6, *got.Intervals[0].CacheWrite1hPrice)
		} else {
			require.Equal(t, 3e-6, *got.InputPrice)
		}
	}
	models := []SupportedModel{{Name: "rolling-chat", Pricing: original}}
	fillGlobalPricingFallback(b.pricingService, models, 10, peak)
	require.NotNil(t, models[0].Pricing.TimePricing)
	require.Equal(t, 3e-6, *models[0].Pricing.InputPrice)
	require.Equal(t, 5e-6, *original.Intervals[0].CacheWrite1hPrice)
}

func TestPricingDisplayAliasNativePreview(t *testing.T) {
	b, peak := displayAliasPricing(t, true)
	ps := b.pricingService
	fast, flex := 3.0, 0.5
	original := &ChannelModelPricing{
		Models: []string{"rolling-chat"}, FastMultiplier: &fast, FlexMultiplier: &flex,
		ReasoningEffortMultipliers: map[string]float64{"high": 1.5},
		TimePricing:                &ChannelTimePricing{Timezone: "UTC", Periods: []ChannelTimePricingPeriod{{StartTime: "00:00", EndTime: "07:00", Multiplier: 4}}},
	}
	for _, id := range []int64{9, 10} {
		models := []SupportedModel{{Name: "rolling-chat", Pricing: original}, {Name: "rolling-pro"}}
		fillGlobalPricingFallback(ps, models, id, peak)
		require.Nil(t, models[1].Pricing, "missing native card must not use the USD catalog")
		p := models[0].Pricing
		require.NotNil(t, p)
		require.Equal(t, "CNY", p.Currency)
		require.Equal(t, original.Models, p.Models)
		require.Equal(t, fast, *p.FastMultiplier)
		require.Equal(t, flex, *p.FlexMultiplier)
		require.Equal(t, 1.5, p.ReasoningEffortMultipliers["high"])
		p.ReasoningEffortMultipliers["high"] = 9
		require.Equal(t, 1.5, original.ReasoningEffortMultipliers["high"])
		require.Nil(t, p.CacheWritePrice)
		if id == 9 {
			require.Equal(t, 2e-6, *p.InputPrice)
			require.Equal(t, 8e-6, *p.OutputPrice)
			require.Nil(t, p.TimePricing)
		} else {
			require.Equal(t, 1e-6, *p.InputPrice)
			require.Equal(t, original.TimePricing, p.TimePricing)
			require.NotSame(t, original.TimePricing, p.TimePricing)
		}
	}
	price, err := ps.nativePricingForChannelAt("rolling-chat", peak, 9, false)
	require.NoError(t, err)
	preview := price.DefaultPricingSnapshot()
	require.True(t, preview.NativeCNY)
	require.False(t, preview.SnapshotReady)
	require.Nil(t, preview.CacheWritePrice)
	require.Equal(t, 2e-6, preview.InputPrice)
	body, err := json.Marshal(preview)
	require.NoError(t, err)
	require.Contains(t, string(body), `"native_cny":true`)
}

func TestPricingDisplayAliasNativeGroupCurrency(t *testing.T) {
	b, peak := displayAliasPricing(t, true)
	fast := 1.5
	group := &Group{ID: 10, Platform: PlatformDeepseek, ModelPricing: []ChannelModelPricing{{
		Models: []string{"rolling-chat"}, Currency: "USD", FastMultiplier: &fast,
	}}}
	plaza := &ModelPlazaService{billingService: b, resolver: NewModelPricingResolver(nil, b)}
	m := &PlazaModel{Name: "rolling-chat", Platform: PlatformDeepseek}
	plaza.fillDisplayPricingAt(context.Background(), m, group, peak)
	require.NotNil(t, m.Pricing)
	require.Equal(t, "CNY", m.Pricing.Currency)
	require.Equal(t, 1e-6, *m.Pricing.InputPrice)
	require.Equal(t, fast, *m.Pricing.FastMultiplier)
}

func TestPricingAliasFrozenFastPolicy(t *testing.T) {
	b := newTestBillingService()
	prices := &PricingService{}
	catalog, err := prices.parsePricingData([]byte(`{
		"gpt-5.5":{"alias_of":"gpt-5.4"},
		"gpt-5.4":{"input_cost_per_token":1e-6,"output_cost_per_token":4e-6,"cache_creation_input_token_cost":0,"cache_read_input_token_cost":0}
	}`))
	require.NoError(t, err)
	prices.pricingData = catalog
	b.pricingService = prices
	ctx := context.Background()
	r := NewModelPricingResolver(nil, b)
	resolved := r.Resolve(ctx, PricingInput{Model: "gpt-5.5"})
	require.Equal(t, 2e-6, resolved.BasePricing.InputPricePerTokenPriority)
	// A later catalog change cannot supersede the model chosen by the quote.
	prices.pricingData = nil
	cost, err := b.CalculateCostUnified(CostInput{Ctx: ctx, Model: "gpt-5.5", ServiceTier: "priority",
		Tokens: UsageTokens{InputTokens: 100}, Resolver: r, Resolved: resolved, RateMultiplier: 1})
	require.NoError(t, err)
	require.InDelta(t, 2e-4, cost.ActualCost, 1e-12)
}

func TestPricingDisplayAliasPlazaSingleInstant(t *testing.T) {
	b, peak := displayAliasPricing(t, true)
	fast := 2.5
	ch := plazaPricedChannel(9, "ch", []int64{10}, PlatformDeepseek, "rolling-chat")
	ch.ModelPricing[0].InputPrice, ch.ModelPricing[0].OutputPrice = nil, nil
	ch.ModelPricing[0].FastMultiplier = &fast
	groups := []Group{{ID: 10, Platform: PlatformDeepseek, RateMultiplier: 1}}
	s := newPlazaServiceWithBillingAt([]Channel{ch}, groups, map[int64]string{10: PlatformDeepseek}, b.pricingService, peak)
	reads := 0
	s.pricingAt = func() time.Time {
		reads++
		return peak
	}
	got, err := s.ListGroups(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, reads)
	require.Len(t, got, 1)
	require.Len(t, got[0].Models, 1)
	m := got[0].Models[0]
	require.Equal(t, "rolling-chat", m.Name)
	require.NotNil(t, m.Pricing)
	require.Equal(t, "CNY", m.Pricing.Currency)
	require.Equal(t, 2e-6, *m.Pricing.InputPrice)
	require.Equal(t, fast, *m.Pricing.FastMultiplier)
	require.NotNil(t, m.OfficialPricing)
	require.Equal(t, 1e-6, *m.OfficialPricing.InputPrice, "official reference has no selected channel")
}
