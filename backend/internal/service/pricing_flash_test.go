//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestFlashPricingExactOverridesAndAutofill(t *testing.T) {
	ps := newPricingServiceWithOverride(t, `{
		"deepseek-v4-flash-vision-exp":{"litellm_provider":"deepseek","input_cost_per_token":1e-6,"output_cost_per_token":2e-6,"cache_read_input_token_cost":0,"cache_creation_input_token_cost":0},
		"deepseek-v4.1-flash-1017":{"cache_read_input_token_cost":0},
		"deepseek-v4-flash":{"cache_creation_input_token_cost":4e-6},
		"deepseek-v4.1-flash":{"litellm_provider":"deepseek","input_cost_per_token":1e-6,"output_cost_per_token":2e-6,"cache_read_input_token_cost":0}
	}`)
	data, _, err := ps.buildPricingData([]byte(`{
		"deepseek-flash":{"litellm_provider":"deepseek","input_cost_per_token":1.5e-7,"output_cost_per_token":6e-7,"cache_read_input_token_cost":3e-9},
		"rolling":{"alias_of":"deepseek-flash"}
	}`))
	require.NoError(t, err)
	ps.pricingData = data
	b := NewBillingService(&config.Config{}, ps)
	peak := time.Date(2026, 12, 14, 10, 0, 0, 0, deepSeekLocation)
	manual := b.ModelDefaultPricingAt("deepseek-v4-flash-vision-exp", peak)
	require.True(t, manual.SnapshotReady)
	require.Equal(t, 1e-6, manual.InputPrice)
	require.Zero(t, *manual.CacheReadPrice)
	resolver := NewModelPricingResolver(nil, b)
	for _, model := range []string{"deepseek-v4.1-flash-1017", "deepseek-v4-flash", "deepseek-v4.1-flash"} {
		resolved := resolver.Resolve(context.Background(), PricingInput{Model: model, PricingAt: peak})
		require.ErrorIs(t, requestResolvedPricingAvailability(b, model, resolved), ErrModelPricingUnavailable, model)
		require.False(t, b.ModelDefaultPricingAt(model, peak).SnapshotReady, model)
	}
	for _, model := range []string{"vendor/DeepSeek-V4.1-Flash-1214", "rolling"} {
		resolved := resolver.Resolve(context.Background(), PricingInput{Model: model, PricingAt: peak})
		require.NoError(t, requestResolvedPricingAvailability(b, model, resolved))
		snapshot := b.ModelDefaultPricingAt(model, peak)
		require.True(t, snapshot.SnapshotReady)
		require.Equal(t, 3e-7, snapshot.InputPrice)
		require.Equal(t, 6e-9, *snapshot.CacheReadPrice)
	}
	require.NoError(t, ps.UpdateControls(context.Background(), PricingControls{DeepSeekPeak: &DeepSeekPeakPolicy{Mode: "all"}}))
	require.Equal(t, 1.5e-7, b.ModelDefaultPricingAt("deepseek-flash", peak).InputPrice)
}

func TestFlashPricingNativePreview(t *testing.T) {
	b := newNativeBillingTest(t)
	peak := time.Date(2026, 12, 14, 10, 0, 0, 0, deepSeekLocation)
	const model = "deepseek-v4.1-flash"
	require.True(t, b.HasIdentifiedTokenPricing(model))
	preview := b.ModelDefaultPricingAt(model, peak)
	require.True(t, preview.NativeCNY)
	require.Nil(t, preview.CacheWritePrice)
	require.False(t, preview.SnapshotReady)
	require.Equal(t, 2e-6, preview.InputPrice)
	require.False(t, b.ModelDefaultPricingAt(model+"-unknown", peak).Found)
}
