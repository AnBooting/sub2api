//go:build integration

package repository

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func longUsageModel(base string, length int) string {
	return base + strings.Repeat("x", length-len(base))
}

type longModelBillingCase struct {
	name          string
	model         string
	originalModel string
	upstreamModel string
	mappedModel   string
	billingSource string
}

func longModelBillingCases() []longModelBillingCase {
	longOriginal := longUsageModel("client-alias-", 101)
	longUpstream := longUsageModel("provider-model-", 200)
	longModel := longUsageModel("client-model-", 200)
	return []longModelBillingCase{
		{
			name:  "long_original_mapped_to_priced_model",
			model: "claude-sonnet-4", originalModel: longOriginal,
			mappedModel: "claude-sonnet-4", billingSource: service.BillingModelSourceChannelMapped,
		},
		{
			name:  "long_upstream_with_priced_result_model",
			model: "claude-sonnet-4", originalModel: "claude-sonnet-4",
			upstreamModel: longUpstream, mappedModel: "claude-sonnet-4",
			billingSource: service.BillingModelSourceChannelMapped,
		},
		{
			name:  "long_result_model_mapped_to_priced_model",
			model: longModel, originalModel: longModel,
			mappedModel: "claude-sonnet-4", billingSource: service.BillingModelSourceChannelMapped,
		},
	}
}

func TestGatewayUsageBilling_PersistsLongModelNames(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	f := newBatchBillingFixture(t, client, 10)
	repo := NewUsageBillingRepository(client, integrationDB)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	svc := service.NewGatewayService(nil, nil, NewUsageLogRepository(client, integrationDB), repo,
		nil, nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, nil, nil, nil,
		&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	for _, tc := range longModelBillingCases() {
		t.Run(tc.name, func(t *testing.T) {
			requestID := uuid.NewString()
			err := svc.RecordUsage(ctx, &service.RecordUsageInput{
				Result: &service.ForwardResult{
					RequestID: requestID, Model: tc.model, UpstreamModel: tc.upstreamModel,
					Usage: service.ClaudeUsage{InputTokens: 1000, OutputTokens: 200},
				},
				OriginalModel: tc.originalModel, ChannelMappedModel: tc.mappedModel, BillingModelSource: tc.billingSource,
				APIKey:  &service.APIKey{ID: f.keyA, Group: &service.Group{RateMultiplier: 1}},
				User:    &service.User{ID: f.userID},
				Account: &service.Account{ID: f.accountP, Platform: service.PlatformAnthropic},
			})
			require.NoError(t, err)

			var stored, requested string
			var upstream *string
			var charged float64
			err = integrationDB.QueryRowContext(ctx,
				"SELECT model, requested_model, upstream_model, actual_cost FROM usage_logs WHERE request_id = $1 AND api_key_id = $2",
				requestID, f.keyA).Scan(&stored, &requested, &upstream, &charged)
			require.NoError(t, err)
			require.Equal(t, tc.model, stored)
			require.Equal(t, tc.originalModel, requested)
			if tc.upstreamModel == "" {
				require.Nil(t, upstream)
			} else {
				require.Equal(t, tc.upstreamModel, *upstream)
			}
			require.Positive(t, charged)
		})
	}
	var balance, logged float64
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT balance FROM users WHERE id = $1", f.userID).Scan(&balance))
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT COALESCE(SUM(actual_cost), 0) FROM usage_logs WHERE api_key_id = $1", f.keyA).Scan(&logged))
	require.InDelta(t, 10-balance, logged, 1e-8)
}

func TestOpenAIGatewayUsageBilling_PersistsLongModelNames(t *testing.T) {
	ctx := context.Background()
	client := testEntClient(t)
	f := newBatchBillingFixture(t, client, 10)
	repo := NewUsageBillingRepository(client, integrationDB)
	cfg := &config.Config{RunMode: config.RunModeStandard}
	cfg.Default.RateMultiplier = 1
	svc := service.NewOpenAIGatewayService(nil, NewUsageLogRepository(client, integrationDB), repo, nil,
		nil, nil, nil, cfg, nil, nil, service.NewBillingService(cfg, nil), nil, nil, nil,
		&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil)

	for _, tc := range longModelBillingCases() {
		t.Run(tc.name, func(t *testing.T) {
			requestID := uuid.NewString()
			err := svc.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
				Result: &service.OpenAIForwardResult{
					RequestID: requestID, Model: tc.model, UpstreamModel: tc.upstreamModel,
					Usage: service.OpenAIUsage{InputTokens: 1000, OutputTokens: 200},
				},
				OriginalModel: tc.originalModel, ChannelMappedModel: tc.mappedModel, BillingModelSource: tc.billingSource,
				APIKey:  &service.APIKey{ID: f.keyA, Group: &service.Group{RateMultiplier: 1}},
				User:    &service.User{ID: f.userID},
				Account: &service.Account{ID: f.accountP, Platform: service.PlatformOpenAI},
			})
			require.NoError(t, err)

			var stored, requested string
			var upstream *string
			var charged float64
			err = integrationDB.QueryRowContext(ctx,
				"SELECT model, requested_model, upstream_model, actual_cost FROM usage_logs WHERE request_id = $1 AND api_key_id = $2",
				requestID, f.keyA).Scan(&stored, &requested, &upstream, &charged)
			require.NoError(t, err)
			require.Equal(t, tc.model, stored)
			require.Equal(t, tc.originalModel, requested)
			if tc.upstreamModel == "" {
				require.Nil(t, upstream)
			} else {
				require.Equal(t, tc.upstreamModel, *upstream)
			}
			require.Positive(t, charged)
		})
	}
	var balance, logged float64
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT balance FROM users WHERE id = $1", f.userID).Scan(&balance))
	require.NoError(t, integrationDB.QueryRowContext(ctx,
		"SELECT COALESCE(SUM(actual_cost), 0) FROM usage_logs WHERE api_key_id = $1", f.keyA).Scan(&logged))
	require.InDelta(t, 10-balance, logged, 1e-8)
}
