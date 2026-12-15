//go:build integration

package repository

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

// Supply an isolated scheduler snapshot, never an upstream connection. Price
// resolution, reservations, settlement, deduplication and logging are production paths.
type pricingWalletSnapshot struct {
	service.SchedulerCache
	account *service.Account
}

func (s pricingWalletSnapshot) GetSnapshot(context.Context, service.SchedulerBucket) ([]*service.Account, bool, error) {
	return []*service.Account{s.account}, true, nil
}

func TestPricingWalletLockedAlias(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	user := mustCreateUser(t, client, &service.User{Balance: 3})
	group := mustCreateGroup(t, client, &service.Group{Name: fmt.Sprintf("price-check-%d", user.ID), Platform: service.PlatformDeepseek, RateMultiplier: 1.5})
	key := mustCreateApiKey(t, client, &service.APIKey{UserID: user.ID, User: user, GroupID: &group.ID, Group: group})
	account := mustCreateAccount(t, client, &service.Account{Name: group.Name, Platform: group.Platform, Type: service.AccountTypeAPIKey})
	cfg := &config.Config{}
	cfg.Default.RateMultiplier = 1
	cfg.Billing.InflightReservation.Enabled = true
	cfg.Pricing.DataDir = t.TempDir()
	remote := false
	cfg.Pricing.RemoteEnabled = &remote
	// Synthetic cache write rate is explicit, not inferred from a provider price list.
	const catalog = `{
   "deepseek-v4-pro":{"input_cost_per_token":6.6e-7,"output_cost_per_token":1.98e-6,"cache_read_input_token_cost":2.2e-8,"cache_creation_input_token_cost":1e-6},
   "rolling-pro":{"alias_of":"deepseek-v4-pro"},
   "incomplete-chat":{"input_cost_per_token":1e-6,"output_cost_per_token":2e-6,"cache_read_input_token_cost":0}
 }`
	require.NoError(t, os.WriteFile(filepath.Join(cfg.Pricing.DataDir, "model_pricing.json"), []byte(catalog), 0600))
	prices := service.NewPricingService(cfg, nil)
	require.NoError(t, prices.Initialize())
	t.Cleanup(prices.Stop)
	billing := service.NewBillingService(cfg, prices)
	rdb := testRedis(t)
	cache := NewBillingCache(rdb)
	users := NewUserRepository(client, integrationDB)
	reservations := service.NewBillingCacheService(cache, users, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(reservations.Stop)
	zeroUser := mustCreateUser(t, client, &service.User{})
	zeroKey := mustCreateApiKey(t, client, &service.APIKey{UserID: zeroUser.ID, User: zeroUser, GroupID: &group.ID, Group: group})
	require.ErrorIs(t, reservations.CheckFinancialEligibility(ctx, zeroUser, zeroKey, group, nil, group.Platform), service.ErrInsufficientBalance)
	var balance float64
	var logs int
	require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT balance, (SELECT count(*) FROM usage_logs WHERE user_id = $1)
		FROM users WHERE id = $1`, zeroUser.ID).Scan(&balance, &logs))
	require.Zero(t, balance)
	require.Zero(t, logs)
	require.NoError(t, reservations.CheckFinancialEligibility(ctx, user, key, group, nil, group.Platform))
	scheduler := service.NewSchedulerSnapshotService(pricingWalletSnapshot{account: account}, nil, nil, nil, cfg)
	gateway := service.NewGatewayService(nil, nil, NewUsageLogRepository(client, integrationDB), NewUsageBillingRepository(client, integrationDB), users, nil, nil, nil, cfg, scheduler,
		nil, billing, nil, reservations, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, service.NewModelPricingResolver(nil, billing), nil, nil, nil)
	req := service.InflightEstimateRequest{Model: "rolling-pro", Kind: service.InflightEstimateToken, BodyBytes: 4_000_000, MaxTokens: 1_000, PricingAt: time.Date(2026, 10, 12, 2, 0, 0, 0, time.UTC)}
	for _, model := range []string{"incomplete-chat", "unknown-price-check", "deepseek-pro-latest"} {
		invalid := req
		invalid.Model = model
		preview, _, err := gateway.PrepareRequestBilling(ctx, key, invalid)
		require.NoError(t, err)
		_, err = service.WithGatewayRequestBillingAccount(preview, group.ID, account.ID)
		require.ErrorIs(t, err, service.ErrModelPricingUnavailable, model)
	}
	checkBalance := func(want float64) {
		t.Helper()
		var got float64
		require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance FROM users WHERE id=$1", user.ID).Scan(&got))
		require.InDelta(t, want, got, 1e-8)
	}
	checkBalance(3)
	_, amountKey := billingInflightKeys(user.ID)
	// One million input, 1000 output, group factor 1.5. Change the policy
	// mid-request: the first bill keeps its peak quote, the second uses base.
	for i, tc := range []struct{ cost, balance float64 }{{1.98594, 1.01406}, {0.99297, 0.02109}} {
		locked, bundle, err := gateway.PrepareRequestBilling(ctx, key, req)
		require.NoError(t, err)
		require.NoError(t, gateway.ValidateNativePricingRequest(locked, key, req))
		locked, err = service.WithGatewayRequestBillingAccount(locked, group.ID, account.ID)
		require.NoError(t, err)
		model, err := bundle.UpstreamModelFor(group.ID, account.ID)
		require.NoError(t, err)
		estimate, ok := gateway.EstimateInflightReservation(locked, key, req)
		require.True(t, ok)
		require.InDelta(t, tc.cost, estimate, 1e-8)
		release, err := reservations.ReserveInflightBalance(locked, user, group, nil, estimate)
		require.NoError(t, err)
		require.NotNil(t, release)
		reserved, err := rdb.HGetAll(ctx, amountKey).Result()
		require.NoError(t, err)
		require.Len(t, reserved, 1)
		for _, amount := range reserved {
			value, err := strconv.ParseFloat(amount, 64)
			require.NoError(t, err)
			require.InDelta(t, tc.cost, value, 1e-8)
		}
		if i == 0 {
			_, err = reservations.ReserveInflightBalance(locked, user, group, nil, estimate)
			require.ErrorIs(t, err, service.ErrInsufficientBalance)
			checkBalance(3)
			require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT count(*) FROM usage_logs WHERE user_id=$1", user.ID).Scan(&logs))
			require.Zero(t, logs)
			t.Log("zero balance and oversubscribed reservation rejected; no usage or debit")
			require.NoError(t, prices.UpdateControls(ctx, service.PricingControls{DeepSeekPeak: &service.DeepSeekPeakPolicy{Mode: "off"}}))
		}
		for attempt := 0; attempt < 2; attempt++ {
			result := &service.ForwardResult{Model: req.Model, UpstreamModel: model, RequestID: fmt.Sprintf("retry-%d", attempt), Usage: service.ClaudeUsage{InputTokens: 1_000_000, OutputTokens: 1_000}}
			require.NoError(t, gateway.RecordUsage(locked, &service.RecordUsageInput{Result: result, APIKey: key, User: user, Account: account, PricingAt: req.PricingAt}))
			checkBalance(tc.balance)
		}
		release()
		remaining, err := rdb.HGetAll(ctx, amountKey).Result()
		require.NoError(t, err)
		require.Empty(t, remaining)
		var count int
		var charged float64
		require.NoError(t, integrationDB.QueryRowContext(ctx, `SELECT count(*), COALESCE(sum(l.actual_cost),0) FROM usage_logs l
   JOIN usage_billing_dedup d USING (api_key_id,request_id) WHERE l.api_key_id=$1 AND l.request_id=$2`, key.ID, bundle.RequestID()).Scan(&count, &charged))
		require.Equal(t, 1, count)
		require.InDelta(t, tc.cost, charged, 1e-8)
		t.Logf("request %d: reservation=%.5f charged=%.5f remaining=%.5f rows=%d", i+1, estimate, charged, tc.balance, count)
	}
}
