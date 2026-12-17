//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func TestClaudeCodeOnlyFallbackFreezesSchedulingAccountsUnderPrimaryPrice(t *testing.T) {
	primaryID, fallbackID := int64(101), int64(102)
	price, zero := 2e-6, 0.0
	primary := &Group{ID: primaryID, Platform: PlatformAnthropic, Hydrated: true, Status: StatusActive,
		ClaudeCodeOnly: true, FallbackGroupID: &fallbackID, RateMultiplier: 3,
		ModelPricing: []ChannelModelPricing{{Models: []string{"public"}, InputPrice: &price, OutputPrice: &price, CacheReadPrice: &zero, CacheWritePrice: &zero}},
	}
	fallback := &Group{ID: fallbackID, Platform: PlatformOpenAI, Hydrated: true, Status: StatusActive, RateMultiplier: 9}
	key := &APIKey{GroupID: &primaryID, Group: primary}
	snap := &inflightSnapshotCacheStub{byBucket: make(map[string][]Account)}
	snap.set(primaryID, PlatformAnthropic, []Account{{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}})
	snap.set(fallbackID, PlatformOpenAI, []Account{{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{"public": "gpt-5.4"}},
	}})
	cfg := &config.Config{RunMode: config.RunModeStandard}
	svc := &GatewayService{cfg: cfg, groupRepo: &genericPoolTestGroupRepo{group: fallback}, billingService: NewBillingService(cfg, nil),
		schedulerSnapshot: NewSchedulerSnapshotService(snap, nil, nil, nil, cfg)}
	req := InflightEstimateRequest{Kind: InflightEstimateToken, Model: "public"}
	for _, tc := range []struct {
		name             string
		ctx              context.Context
		account, blocked int64
		model            string
	}{
		{"fallback", context.Background(), 2, 1, "gpt-5.4"},
		{"claude code", SetClaudeCodeClient(context.Background(), true), 1, 2, "public"},
		{"forced", context.WithValue(context.Background(), ctxkey.ForcePlatform, PlatformAnthropic), 1, 2, "public"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, bundle, err := svc.PrepareRequestBilling(tc.ctx, key, req)
			require.NoError(t, err)
			require.NoError(t, svc.ValidateRequestPricing(ctx, key, req))
			require.Equal(t, primaryID, *bundle.RequestedGroupID())
			model, err := bundle.UpstreamModelFor(primaryID, tc.account)
			require.NoError(t, err)
			require.Equal(t, tc.model, model)
			scope, err := bundle.ScopeFor(primaryID, model, "")
			require.NoError(t, err)
			require.Equal(t, "public", scope.BillingModel)
			quote, err := bundle.PricingFor(scope)
			require.NoError(t, err)
			require.Equal(t, 3.0, quote.BaseMultiplier())
			_, err = WithGatewayRequestBillingAccount(ctx, primaryID, tc.account)
			require.NoError(t, err)
			_, err = WithGatewayRequestBillingAccount(ctx, primaryID, tc.blocked)
			require.ErrorIs(t, err, ErrModelPricingUnavailable)
			_, err = WithGatewayRequestBillingAccount(ctx, fallbackID, tc.account)
			require.ErrorIs(t, err, ErrModelPricingUnavailable)
		})
	}
	primary.ModelPricing = nil
	ctx, _, err := svc.PrepareRequestBilling(context.Background(), key, req)
	require.NoError(t, err)
	require.ErrorIs(t, svc.ValidateRequestPricing(ctx, key, req), ErrModelPricingUnavailable)
}
