//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompositeFreezeUsesEachAccountPlatformBeforeAccountMapping(t *testing.T) {
	const public = "deepseek-flash"
	id := poolAttemptGroupID
	ctx := WithCompositeCandidatePlatforms(context.Background(), []string{PlatformDeepseek, PlatformOpenAI})
	channels := newPoolAttemptChannelService(t, Channel{
		ID: 1, Status: StatusActive, GroupIDs: []int64{id}, BillingModelSource: BillingModelSourceRequested,
		ModelMapping: map[string]map[string]string{PlatformOpenAI: {public: "deepseek-pro"}},
	})
	svc := crossFamilyOpenAIService(t)
	svc.channelService = channels
	svc.resolver = NewModelPricingResolver(channels, svc.billingService)
	snap := &inflightSnapshotCacheStub{byBucket: make(map[string][]Account)}
	for _, a := range []Account{
		{ID: 1, Platform: PlatformDeepseek, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"model_mapping": map[string]any{public: "deepseek-chat"}}},
		{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"model_mapping": map[string]any{"deepseek-pro": "deepseek-final"}}},
	} {
		snap.set(id, a.Platform, []Account{a})
	}
	svc.schedulerSnapshot = NewSchedulerSnapshotService(snap, nil, nil, nil, svc.cfg)
	key := &APIKey{GroupID: &id, Group: &Group{ID: id, Platform: PlatformComposite, RateMultiplier: 1}}
	_, bundle, err := svc.PrepareRequestBilling(ctx, key, InflightEstimateRequest{Kind: InflightEstimateToken, Model: public})
	require.NoError(t, err)
	for accountID, want := range map[int64]string{1: "deepseek-chat", 2: "deepseek-final"} {
		got, err := bundle.UpstreamModelFor(id, accountID)
		require.NoError(t, err)
		require.Equal(t, want, got, "account %d", accountID)
	}
	_, err = bundle.UpstreamModelFor(id, 3)
	require.ErrorIs(t, err, ErrModelPricingUnavailable)
}

func TestGroupChainSnapshotDoesNotFollowClaudeFallbackOutsidePlan(t *testing.T) {
	const public = "client-model"
	primaryID, backupID, outsideID := int64(401), int64(402), int64(403)
	primary := &Group{ID: primaryID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, RateMultiplier: 1}
	backup := &Group{ID: backupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, RateMultiplier: 1,
		ClaudeCodeOnly: true, FallbackGroupID: &outsideID}
	outside := &Group{ID: outsideID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true, RateMultiplier: 1}
	snap := &inflightSnapshotCacheStub{byBucket: make(map[string][]Account)}
	for _, group := range []*Group{primary, backup, outside} {
		snap.set(group.ID, group.Platform, []Account{{ID: group.ID + 10, Platform: group.Platform,
			Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}})
	}
	base := crossFamilyOpenAIService(t)
	svc := &GatewayService{cfg: base.cfg, billingService: base.billingService, groupRepo: &genericPoolTestGroupRepo{group: outside},
		schedulerSnapshot: NewSchedulerSnapshotService(snap, nil, nil, nil, base.cfg)}
	for _, role := range []string{APIKeyGroupRoleNormal, APIKeyGroupRoleHA} {
		t.Run(role, func(t *testing.T) {
			key := &APIKey{GroupID: &primaryID, Group: primary, Groups: []APIKeyGroupLink{
				{GroupID: primaryID, Role: APIKeyGroupRoleNormal, Group: primary},
				{GroupID: backupID, Role: role, Position: 1, Group: backup},
			}}
			_, bundle, err := svc.PrepareRequestBilling(context.Background(), key, InflightEstimateRequest{Kind: InflightEstimateToken, Model: public})
			require.NoError(t, err)
			for _, id := range []int64{primaryID, backupID} {
				model, err := bundle.UpstreamModelFor(id, id+10)
				require.NoError(t, err)
				require.Equal(t, public, model)
				_, err = bundle.UpstreamModelFor(id, outsideID+10)
				require.ErrorIs(t, err, ErrModelPricingUnavailable)
			}
			require.Equal(t, &outsideID, backup.FallbackGroupID, "the original group must not be changed")
		})
	}
}
