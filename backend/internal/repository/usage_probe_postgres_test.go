//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUsageProbeTrendPostgres(t *testing.T) {
	setGroupUsageRollupTestTimezone(t)
	db := review29DB(t)
	review29Exec(t, db, `INSERT INTO usage_logs (created_at,input_tokens,cache_creation_tokens,cache_read_tokens,total_cost,actual_cost,is_probe) VALUES
 ('2026-08-14 12:00+08', 10, 10, 80, 4, 2, DEFAULT),
 ('2026-08-14 12:01+08', 80, 0, 0, 2, 1, true),
 ('2026-08-14 12:02+08', 5, 5, 10, 2, 1, true)`)
	ctx := context.Background()
	start := time.Date(2026, 8, 14, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
	end := start.AddDate(0, 0, 1)
	usage := newUsageLogRepositoryWithSQL(nil, db)
	agg := newDashboardAggregationRepositoryWithSQL(db)
	for i := 0; i < 2; i++ {
		require.NoError(t, agg.upsertHourlyAggregates(ctx, start, end))
		require.NoError(t, agg.upsertDailyAggregates(ctx, start, end))
	}
	for _, unit := range []string{"hour", "day"} {
		raw, err := usage.GetUserUsageTrendByUserID(ctx, 1, start, end, unit)
		require.NoError(t, err)
		require.Len(t, raw, 1)
		require.Equal(t, TrendDataPoint{Date: raw[0].Date, Requests: 3, InputTokens: 95, CacheCreationTokens: 15, CacheReadTokens: 90, TotalTokens: 200, Cost: 8, ActualCost: 4, ProbeReadTokens: 10, ProbePromptTokens: 100}, raw[0])
		filtered, err := usage.GetUsageTrendWithFilters(ctx, start, end, unit, 1, 0, 0, 0, "", nil, nil, nil)
		require.NoError(t, err)
		require.Equal(t, raw, filtered)
		buckets, err := usage.getUsageTrendFromAvailableAggregates(ctx, start, end, unit)
		require.NoError(t, err)
		require.Equal(t, raw, buckets)
	}
}
