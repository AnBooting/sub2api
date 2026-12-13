//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVertexLockedQuoteAndSettlement(t *testing.T) {
	const upstream = "gemini-3.7-flash"
	for _, tc := range []struct {
		name string
		mode BillingMode
		want float64
	}{
		{"catalog", "", 0.0011},
		{"manual", BillingModeToken, 0.001},
		{"request", BillingModePerRequest, 0.25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLockedCacheStorageFixture(t, true)
			f.account.Platform = PlatformGemini
			f.account.Type = AccountTypeServiceAccount
			f.account.Credentials = map[string]any{"project_id": "p1", "location": "us"}
			f.group.RateMultiplier = 2
			switch tc.mode {
			case "":
				f.group.ModelPricing = nil
				f.billing.pricingService.pricingData["client-model"].TokenPricePresence = completeTokenPricePresence()
			case BillingModePerRequest:
				price := 0.25
				f.group.ModelPricing[0].BillingMode = tc.mode
				f.group.ModelPricing[0].PerRequestPrice = &price
			}
			ctx := f.lockedContext(t, upstream)
			bundle := GatewayRequestBillingFromContext(ctx)
			storage := lockedCacheStorageTokenHours * lockedCacheStoragePrice
			for _, tokens := range []int{1000, 0} {
				amount, err := f.svc.QuoteGeminiCachedContentLockedCost(ctx, bundle, f.account, "client-model", upstream, tokens, lockedCacheStorageTokenHours)
				require.NoError(t, err)
				want := storage
				if tokens > 0 {
					want += tc.want
				}
				require.InDelta(t, want*2, amount, 1e-12)
				result := geminiCachedContentWriteResult(upstream, tokens, lockedCacheStorageTokenHours)
				result.UpstreamPriceMultiplier = 1.1
				cost, _, _, err := f.svc.calculateLockedSharedGatewayUsageCost(ctx, bundle, result, f.account)
				require.NoError(t, err)
				require.InDelta(t, amount, cost.ActualCost, 1e-12)
			}
		})
	}
}
