//go:build unit

package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDefaultPricingSnapshotRejectsIncompleteAlias(t *testing.T) {
	prices := &PricingService{}
	catalog, err := prices.parsePricingData([]byte(`{
		"rolling":{"alias_of":"base-partial"},
		"base-partial":{"input_cost_per_token":1e-6},
		"free-cache":{"alias_of":"base-complete"},
		"base-complete":{"input_cost_per_token":1e-6,"output_cost_per_token":0,"cache_creation_input_token_cost":0,"cache_read_input_token_cost":0}
	}`))
	require.NoError(t, err)
	prices.pricingData = catalog
	billing := &BillingService{pricingService: prices}
	for _, model := range []string{"base-partial", "rolling", "free-cache"} {
		t.Run(model, func(t *testing.T) {
			p, err := billing.GetModelPricing(model)
			require.NoError(t, err)
			snapshot := p.DefaultPricingSnapshot()
			require.True(t, snapshot.Found)
			require.Equal(t, model == "free-cache", snapshot.SnapshotReady)
			if model == "free-cache" {
				require.Zero(t, snapshot.OutputPrice)
				require.Equal(t, 0.0, *snapshot.CacheWritePrice)
				require.Equal(t, 0.0, *snapshot.CacheReadPrice)
			}
		})
	}
}

func TestPricingExplicitAliasChain(t *testing.T) {
	svc := &PricingService{}
	data, err := svc.parsePricingData([]byte(`{
    "Rolling-Chat":{"alias_of":" FLASH-LATEST "},
    "flash-latest":{"alias_of":"deepseek-flash"},
    "claude-opus-4-6-test":{"alias_of":"deepseek-flash"},
    "sibling":{"alias_of":"flash-latest"},
    "deepseek-flash":{"input_cost_per_token":1.5e-7,"output_cost_per_token":6e-7,"cache_read_input_token_cost":0},
    "partner/rolling-chat":{"input_cost_per_token":7e-6}
  }`))
	require.NoError(t, err)
	svc.pricingData = data
	for _, name := range []string{"rolling-chat", "vendor/ROLLING-chat", "flash-latest", "sibling"} {
		require.Equal(t, "deepseek-flash", svc.canonicalPricingModel(name))
		for _, card := range []*LiteLLMModelPricing{svc.GetIdentifiedModelPricing(name), svc.GetModelPricing(name)} {
			require.NotNil(t, card)
			require.Equal(t, "deepseek-flash", card.AliasOf)
			require.Equal(t, 1.5e-7, card.InputCostPerToken)
			require.Equal(t, 6e-7, card.OutputCostPerToken)
			require.True(t, card.TokenPricePresence.CacheRead)
			require.False(t, card.TokenPricePresence.CacheWrite)
		}
	}
	for _, name := range []string{"partner/ROLLING-chat", "vendor/DEEPSEEK-flash", "rolling-chat-20260101", "unknown"} {
		require.Equal(t, name, svc.canonicalPricingModel(name))
	}
	require.Equal(t, 7e-6, svc.GetModelPricing("partner/ROLLING-chat").InputCostPerToken)
	require.Nil(t, svc.GetIdentifiedModelPricing("rolling-chat-20260101"))
	require.Nil(t, svc.GetModelPricing("claude-opus-4-6-unknown"))
	data["flash-latest"].InputCostPerToken = 9
	for _, name := range []string{"rolling-chat", "sibling", "deepseek-flash"} {
		require.Equal(t, 1.5e-7, data[name].InputCostPerToken)
	}
}

func TestPricingExplicitAliasIndependentPrice(t *testing.T) {
	svc := newPricingServiceWithOverride(t, `{"latest":{"input_cost_per_token":3e-6,"output_cost_per_token":8e-6}}`)
	data, err := svc.parsePricingData([]byte(`{
    "latest":{"alias_of":"model"},
    "linked":{"alias_of":"latest"},
    "zero":{"alias_of":"model","input_cost_per_token":0},
    "image":{"alias_of":"model","output_cost_per_image":0.03},
    "model":{"input_cost_per_token":1e-6,"output_cost_per_token":4e-6}
  }`))
	require.NoError(t, err)
	svc.pricingData = data
	for _, name := range []string{"latest", "zero", "image", "model"} {
		require.Empty(t, data[name].AliasOf)
		require.Equal(t, name, svc.canonicalPricingModel(name))
	}
	require.Equal(t, "latest", data["linked"].AliasOf)
	require.True(t, data["linked"].priceOverrides.input)
	require.Equal(t, 3e-6, data["latest"].InputCostPerToken)
	require.Equal(t, 8e-6, data["linked"].OutputCostPerToken)
	require.Equal(t, 1e-6, data["model"].InputCostPerToken)
	require.Zero(t, data["zero"].InputCostPerToken)
	require.False(t, data["zero"].TokenPricePresence.Output)
	require.True(t, data["image"].TokenPricingAbsent)
}

func TestPricingExplicitAliasCacheOnlyRejectsPreflight(t *testing.T) {
	ps := newPricingServiceWithOverride(t, `{
		"latest":{"cache_read_input_token_cost":0},
		"writer":{"cache_creation_input_token_cost":2e-6}
	}`)
	data, _, err := ps.buildPricingData([]byte(`{
		"target":{"input_cost_per_token":1e-6,"output_cost_per_token":4e-6,"cache_creation_input_token_cost":0,"cache_read_input_token_cost":3e-6},
		"latest":{"alias_of":"target"},
		"writer":{"alias_of":"target"},
		"one-hour":{"alias_of":"target","cache_creation_input_token_cost_above_1hr":0},
		"chain":{"alias_of":"latest"},
		"pure":{"alias_of":"target"}
	}`))
	require.NoError(t, err)
	ps.pricingData = data
	b := &BillingService{pricingService: ps}
	deps := inflightEstimateDeps{billing: b, resolver: NewModelPricingResolver(nil, b)}
	for _, model := range []string{"latest", "writer", "one-hour", "chain", "pure"} {
		t.Run(model, func(t *testing.T) {
			price, err := b.GetModelPricing(model)
			require.NoError(t, err)
			_, req, err := deps.prepareRequestBilling(context.Background(), &APIKey{}, InflightEstimateRequest{Model: model, Kind: InflightEstimateToken})
			require.NoError(t, err)
			_, err = req.ScopeFor(0, "", "")
			if model == "pure" {
				require.NoError(t, err)
				require.True(t, price.DefaultPricingSnapshot().SnapshotReady)
				require.Equal(t, 3e-6, price.CacheReadPricePerToken)
				return
			}
			require.ErrorIs(t, err, ErrModelPricingUnavailable)
			require.False(t, price.DefaultPricingSnapshot().SnapshotReady)
		})
	}
	require.Empty(t, data["latest"].AliasOf)
	require.True(t, data["latest"].TokenPricePresence.CacheRead)
	require.Zero(t, data["latest"].CacheReadInputTokenCost)
	require.Equal(t, 2e-6, data["writer"].CacheCreationInputTokenCost)
	require.Equal(t, "latest", data["chain"].AliasOf)
}

func TestPricingExplicitAliasRejectsInvalidChain(t *testing.T) {
	for _, target := range []string{"missing", "a", "b", "gpt-5.4-20260101", " "} {
		data, err := (&PricingService{}).parsePricingData([]byte(`{
      "gpt-5.4":{"input_cost_per_token":1e-6},
      "a":{"alias_of":"b"},
      "b":{"alias_of":"` + target + `"}
    }`))
		require.Error(t, err, "target %q", target)
		require.Nil(t, data)
	}
}

func TestPricingExplicitAliasResolvesMergedCatalog(t *testing.T) {
	svc := newPricingServiceWithOverride(t, `{"override-model":{"input_cost_per_token":9e-6}}`)
	svc.cfg.Pricing.FallbackFile = filepath.Join(t.TempDir(), "fallback.json")
	require.NoError(t, os.WriteFile(svc.cfg.Pricing.FallbackFile, []byte(`{
    "fallback-link":{"alias_of":"base"},
    "base":{"input_cost_per_token":1e-6}
  }`), 0600))
	data, _, err := svc.buildPricingData([]byte(`{
    "base":{"input_cost_per_token":2e-6},
    "top":{"alias_of":"fallback-link"},
    "extra":{"alias_of":"override-model"}
  }`))
	require.NoError(t, err)
	require.Equal(t, "base", data["top"].AliasOf)
	require.Equal(t, 2e-6, data["top"].InputCostPerToken)
	require.Equal(t, 9e-6, data["extra"].InputCostPerToken)

	// 热重载时的跨层循环也必须拒绝，旧快照仍可用。
	svc.pricingData = data
	path := filepath.Join(t.TempDir(), "catalog.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"base":{"alias_of":"fallback-link"}}`), 0600))
	require.Error(t, svc.loadPricingData(path))
	require.Equal(t, 2e-6, svc.GetIdentifiedModelPricing("top").InputCostPerToken)
}
