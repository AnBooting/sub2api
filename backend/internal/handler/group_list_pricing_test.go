//go:build unit

package handler

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGroupListPricingInstant(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		now := timezone.Now()
		time.Sleep(time.Until(time.Date(now.Year(), now.Month(), now.Day()+1, 10, 0, 0, 0, now.Location())))
		g := service.Group{ID: 1, SubscriptionType: service.SubscriptionTypeSubscription, PeakRateEnabled: true, PeakStart: "10:00", PeakEnd: "11:00", PeakRateMultiplier: 2}
		ch := []service.AvailableGroupRef{{ID: g.ID, SubscriptionType: g.SubscriptionType, PeakRateEnabled: true, PeakStart: g.PeakStart, PeakEnd: g.PeakEnd, PeakRateMultiplier: g.PeakRateMultiplier}}
		plaza := service.PlazaGroup{ID: g.ID, SubscriptionType: g.SubscriptionType, PeakRateEnabled: true, PeakStart: g.PeakStart, PeakEnd: g.PeakEnd, PeakRateMultiplier: g.PeakRateMultiplier}
		allowed := map[int64]struct{}{g.ID: {}}
		ctx := service.WithDeepSeekPricingSnapshot(context.Background())
		require.Equal(t, "peak", filterUserVisibleGroups(ctx, ch, allowed)[0].DeepSeekPricingState.State)
		time.Sleep(time.Hour)
		for _, tc := range []struct {
			ctx  context.Context
			want string
		}{{ctx, "peak"}, {service.WithDeepSeekPricingSnapshot(context.Background()), "valley"}} {
			require.Equal(t, tc.want, filterUserVisibleGroups(tc.ctx, ch, allowed)[0].DeepSeekPricingState.State)
			require.Equal(t, tc.want, toModelPlazaGroupDTO(tc.ctx, &plaza, nil).DeepSeekPricingState.State)
			require.Equal(t, tc.want, dto.UserFacingGroupFromService(tc.ctx, &g).DeepSeekPricingState.State)
			require.Equal(t, tc.want, dto.GroupFromServiceAdmin(tc.ctx, &g).DeepSeekPricingState.State)
		}
	})
}
