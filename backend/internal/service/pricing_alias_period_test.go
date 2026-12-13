//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPricingAliasPeriodUSD(t *testing.T) {
	b, peak := displayAliasPricing(t, false)
	ctx := context.Background()
	require.NoError(t, b.pricingService.UpdateControls(ctx, PricingControls{DeepSeekPeak: &DeepSeekPeakPolicy{Mode: "official"}}))
	for _, tc := range []struct {
		model        string
		valley, peak float64
	}{
		{"deepseek-v4-pro", 0.99, 1.98}, {"vendor/ROLLING-PRO", 0.99, 1.98}, {"rolling-chat", 0.225, 0.45},
	} {
		t.Run(tc.model, func(t *testing.T) {
			for _, p := range []struct {
				at   time.Time
				want float64
			}{{peak, tc.peak}, {peak.Add(2 * time.Hour), tc.valley}} {
				cost, err := b.CalculateTokenCostForRequest(TokenCostRequest{Ctx: ctx, Model: tc.model, PricingAt: p.at, RateMultiplier: 1.5, Tokens: UsageTokens{InputTokens: 1_000_000}})
				require.NoError(t, err)
				require.InDelta(t, p.want, cost.ActualCost, 1e-12)
				require.Equal(t, "USD", cost.PricingCurrency)
			}
		})
	}
}

func TestPricingAliasPeriodOnlyMultipliers(t *testing.T) {
	b, peak := displayAliasPricing(t, true)
	ctx := context.Background()
	fast, flex, ultra := 1.7, 0.5, 3.0
	card := ChannelModelPricing{Models: []string{"rolling-chat"}, Currency: "USD", FastMultiplier: &fast, FlexMultiplier: &flex, UltrafastMultiplier: &ultra, ReasoningEffortMultipliers: map[string]float64{"high": 1.5}}
	for _, source := range []string{"group", "channel"} {
		t.Run(source, func(t *testing.T) {
			r, key := pricingSafetyResolver(t, b, "rolling-chat", source, card)
			cost, err := b.CalculateCostUnified(CostInput{Ctx: ctx, Model: "rolling-chat", GroupID: key.GroupID, Group: key.Group, Resolver: r, PricingAt: peak, RateMultiplier: 1, Tokens: UsageTokens{InputTokens: 1_000_000}, ReasoningEffort: "high"})
			require.NoError(t, err)
			require.Equal(t, "CNY", cost.PricingCurrency)
			// The group-only fixture has no channel; selected scope matches channel 9 only.
			want := 1.5
			if source == "channel" {
				want = 3
			}
			require.InDelta(t, want, cost.ActualCost, 1e-12)
		})
	}
	p, err := b.GetModelPricingWithChannel("rolling-chat", &card)
	require.NoError(t, err)
	require.NotNil(t, p.NativeCard)
	require.Equal(t, fast, *p.FastMultiplier)
	require.Equal(t, flex, *p.FlexMultiplier)
	require.Equal(t, ultra, *p.UltrafastMultiplierOverride)
	require.False(t, b.HasIdentifiedTokenPricing("rolling-pro"), "native mode must not use the USD alias when the native card is absent")
	_, err = b.GetModelPricingWithChannel("rolling-pro", &card)
	require.ErrorIs(t, err, ErrModelPricingUnavailable)
}

func TestPricingAliasPeriodFrozenChannel(t *testing.T) {
	b, peak := displayAliasPricing(t, true)
	ctx := context.Background()
	three, zero := 3e-6, 0.0
	card := ChannelModelPricing{Models: []string{"rolling-chat"}, Currency: "CNY", InputPrice: &three, OutputPrice: &three, CacheReadPrice: &zero, CacheWritePrice: &zero, TimePricing: &ChannelTimePricing{Timezone: "Asia/Shanghai", Periods: []ChannelTimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: 4}}}}
	r, key := pricingSafetyResolver(t, b, "rolling-chat", "channel", card)
	key.Group.RateMultiplier = 1
	deps := inflightEstimateDeps{billing: b, resolver: r}
	req := InflightEstimateRequest{Model: "rolling-chat", Kind: InflightEstimateToken, MaxTokens: 100, PricingAt: peak}
	freeze := func() *LockedRequestPricing {
		_, request, err := deps.prepareRequestBilling(ctx, key, req)
		require.NoError(t, err)
		scope, err := request.ScopeFor(*key.GroupID, "", "")
		require.NoError(t, err)
		q, err := request.PricingFor(scope)
		require.NoError(t, err)
		require.NoError(t, q.Availability())
		return q
	}
	old := freeze()
	before := captureRequestPricingSnapshot(ctx, b)
	require.NoError(t, b.pricingService.UpdateControls(ctx, PricingControls{NativeCNYEnabled: true, DeepSeekPeak: &DeepSeekPeakPolicy{Mode: "off"}}))
	next := freeze()
	require.NotEqual(t, old.Version(), next.Version())
	for _, p := range []struct {
		quote  *LockedRequestPricing
		ctx    context.Context
		period string
		want   float64
	}{{old, before, "peak", 6}, {next, ctx, "offpeak", 12}} {
		require.Equal(t, p.period, p.quote.Period().Label)
		cost, err := p.quote.Calculate(CostInput{Tokens: UsageTokens{OutputTokens: 100}})
		require.NoError(t, err)
		require.InDelta(t, p.want*100/1e6, cost.ActualCost, 1e-12)
		require.InDelta(t, cost.ActualCost, deps.estimateOne(p.ctx, key, req.Model, req, 1, 1), 1e-12)
	}
	require.NotNil(t, card.TimePricing)
}

func TestPricingAliasPeriodMissingNativeCache(t *testing.T) {
	b, peak := displayAliasPricing(t, true)
	for _, tokens := range []UsageTokens{{CacheCreationTokens: 1}, {CacheCreation30mTokens: 1}, {CacheCreation12hTokens: 1}} {
		_, err := b.CalculateCostUnified(CostInput{Ctx: context.Background(), Model: "rolling-chat", Tokens: tokens, RateMultiplier: 1, PricingAt: peak})
		require.ErrorIs(t, err, ErrModelPricingUnavailable, "usage=%+v", tokens)
	}
}

func TestPricingAliasPeriodGroupBadge(t *testing.T) {
	b, peak := displayAliasPricing(t, false)
	r, key := pricingSafetyResolver(t, b, "rolling-chat", "channel", ChannelModelPricing{Models: []string{"rolling-chat"}})
	previous := deepseekGroupPricing.Load()
	t.Cleanup(func() { deepseekGroupPricing.Store(previous) })
	ProvideModelPricingResolver(r.channelService, b)
	selected := AvailableGroupRef{ID: key.Group.ID, Platform: PlatformDeepseek}
	other := PlazaGroup{ID: key.Group.ID + 1, Platform: PlatformDeepseek}
	require.Equal(t, DeepSeekPricingStatePeak, key.Group.DeepSeekPricingStateAt(peak).State)
	require.Equal(t, DeepSeekPricingStatePeak, selected.DeepSeekPricingStateAt(peak).State)
	require.Equal(t, DeepSeekPricingStateNone, other.DeepSeekPricingStateAt(peak).State)
	require.NoError(t, b.pricingService.UpdateControls(context.Background(), PricingControls{DeepSeekPeak: &DeepSeekPeakPolicy{Mode: "off"}}))
	require.Equal(t, DeepSeekPricingStateNone, selected.DeepSeekPricingStateAt(peak).State)
	require.Nil(t, key.Group.DeepSeekPricingStateAt(peak).NextSwitchAt)
}
