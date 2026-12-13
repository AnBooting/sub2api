//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestOpenAIImageBillingFreezesPassthroughMapping(t *testing.T) {
	ctx := context.Background()
	groupID := int64(52)
	key := &APIKey{GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI}}
	account := Account{ID: 12, Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true,
		Extra:       map[string]any{"openai_passthrough": true, "openai_responses_supported": true},
		Credentials: map[string]any{"model_mapping": map[string]any{"gpt-image-1": "gpt-image-2"}},
	}
	snap := &inflightSnapshotCacheStub{byBucket: make(map[string][]Account)}
	snap.set(groupID, PlatformOpenAI, []Account{account})
	cfg := &config.Config{RunMode: config.RunModeStandard}
	svc := &OpenAIGatewayService{cfg: cfg, schedulerSnapshot: NewSchedulerSnapshotService(snap, nil, nil, nil, cfg)}
	image := svc.inflightEstimateDeps(InflightEstimateRequest{Kind: InflightEstimateImage})
	mappings, err := image.accountMappingSnapshot(ctx, key, "gpt-image-1")
	require.NoError(t, err)
	require.Equal(t, "gpt-image-2", mappings[account.ID].Model)
	text := svc.inflightEstimateDeps(InflightEstimateRequest{Kind: InflightEstimateToken})
	mappings, err = text.accountMappingSnapshot(ctx, key, "gpt-image-1")
	require.NoError(t, err)
	require.Equal(t, "gpt-image-1", mappings[account.ID].Model)
}
