package usagestats

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDashboardPartialJSONPreservesUnavailableAcrossCacheRoundtrip(t *testing.T) {
	var stats DashboardStats
	require.NoError(t, json.Unmarshal([]byte(`{"total_users":3,"total_actual_cost":999,"today_actual_cost":5,"usage_availability":{"total":false,"today":true,"hourly":false,"performance":false}}`), &stats))
	stats.VerifiedTotals = &DashboardVerifiedTotals{
		StartDate: "2026-08-13", EndDate: "2026-08-14", Timezone: "Asia/Shanghai", AcceptedDate: "2026-08-13",
		TotalRequests: 3, TotalActualCost: 4, AverageDurationMs: 400,
	}
	for i := 0; i < 2; i++ {
		data, err := json.Marshal(&stats)
		require.NoError(t, err)
		var got map[string]any
		require.NoError(t, json.Unmarshal(data, &got))
		require.Nil(t, got["total_actual_cost"])
		require.Nil(t, got["average_duration_ms"])
		verified, ok := got["verified_totals"].(map[string]any)
		require.True(t, ok, "verified_totals must be a JSON object")
		require.Equal(t, "2026-08-13", verified["start_date"])
		require.Equal(t, "2026-08-14", verified["end_date"])
		require.Equal(t, "2026-08-13", verified["accepted_date"])
		require.Equal(t, float64(4), verified["total_actual_cost"])
		require.Equal(t, float64(400), verified["average_duration_ms"])
		require.Nil(t, got["rpm"])
		require.Equal(t, float64(0), got["active_users"], "active users follow today's availability, not hourly")
		require.Equal(t, float64(5), got["today_actual_cost"])
		require.Equal(t, float64(3), got["total_users"])
		stats = DashboardStats{}
		require.NoError(t, json.Unmarshal(data, &stats))
	}
}
