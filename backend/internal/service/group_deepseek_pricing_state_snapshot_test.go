//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestDeepSeekPricingStateSnapshotReusedWithinRequest 钉死「每请求一份快照」的语义：
// WithDeepSeekPricingSnapshot 抓到的策略在请求内被 DeepSeekPricingStateAtContext 复用，
// 请求进行中改策略不影响这份快照；已有快照的 ctx 也不会被再次覆盖。
func TestDeepSeekPricingStateSnapshotReusedWithinRequest(t *testing.T) {
	ctx := context.Background()
	b := newNativeBillingTest(t)
	ps := b.pricingService
	previous := deepseekGroupPricing.Load()
	defer deepseekGroupPricing.Store(previous)
	ProvideModelPricingResolver(nil, b)

	group := &Group{ID: 17, Platform: PlatformOpenAI}
	peak := beijing(2026, time.October, 8, 10, 0)

	require.NoError(t, ps.UpdateControls(ctx, PricingControls{
		NativeCNYEnabled: true,
		DeepSeekPeak:     &DeepSeekPeakPolicy{Mode: "selected", GroupIDs: []int64{group.ID}},
	}))
	require.Equal(t, DeepSeekPricingStatePeak, group.DeepSeekPricingStateAt(peak).State)

	requestCtx := WithDeepSeekPricingSnapshot(ctx)
	snapshot := RequestPricingSnapshotFromContext(requestCtx)
	require.NotNil(t, snapshot)
	require.Equal(t, DeepSeekPricingStatePeak, group.DeepSeekPricingStateAtContext(requestCtx, peak).State)
	require.Equal(t, DeepSeekPricingStatePeak, (AvailableGroupRef{ID: group.ID, Platform: PlatformOpenAI}).DeepSeekPricingStateAtContext(requestCtx, peak).State)
	require.Equal(t, DeepSeekPricingStatePeak, (PlazaGroup{ID: group.ID, Platform: PlatformOpenAI}).DeepSeekPricingStateAtContext(requestCtx, peak).State)

	// 请求进行中改策略：已抓的请求快照保持不变，新请求重新取快照后看到新策略。
	require.NoError(t, ps.UpdateControls(ctx, PricingControls{
		NativeCNYEnabled: true,
		DeepSeekPeak:     &DeepSeekPeakPolicy{Mode: "off"},
	}))
	require.Equal(t, DeepSeekPricingStatePeak, group.DeepSeekPricingStateAtContext(requestCtx, peak).State)
	require.Equal(t, DeepSeekPricingStateNone, group.DeepSeekPricingStateAt(peak).State)

	// 已有快照的 ctx 原样返回（不覆盖）。
	require.Same(t, snapshot, RequestPricingSnapshotFromContext(WithDeepSeekPricingSnapshot(requestCtx)))
	require.Equal(t, DeepSeekPricingStateNone, group.DeepSeekPricingStateAtContext(WithDeepSeekPricingSnapshot(ctx), peak).State)
}
