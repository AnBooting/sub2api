//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestDashboardPartialKeepsSafeTodayAndHidesUnknownTotals(t *testing.T) {
	setGroupUsageRollupTestTimezone(t)
	db, mock := newSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	day := time.Date(2026, 10, 28, 16, 0, 0, 0, time.UTC) // Midnight on October 29 in Shanghai.
	mock.ExpectBegin()
	for _, available := range []bool{false, true, true, true} {
		mock.ExpectQuery(`(?s)SELECT.*usage_stats_repair_control.*usage_stats_repair_days`).
			WillReturnRows(sqlmock.NewRows([]string{"available"}).AddRow(available))
	}
	mock.ExpectQuery(`(?s)WITH published AS .*FROM usage_dashboard_daily.*GROUP BY run`).
		WithArgs("Asia/Shanghai", "2026-10-29").WillReturnRows(sqlmock.NewRows([]string{"start_date"}))
	mock.ExpectQuery(`(?s)SELECT.*FROM usage_dashboard_daily\s+WHERE bucket_date`).
		WithArgs(day).WillReturnRows(sqlmock.NewRows([]string{"requests", "input", "output", "cache_create", "cache_read", "cost", "actual_cost", "account_cost", "active_users"}).AddRow(2, 100, 20, 0, 0, 3, 2, 1, 1))
	mock.ExpectQuery(`(?s)SELECT active_users.*FROM usage_dashboard_hourly`).
		WillReturnRows(sqlmock.NewRows([]string{"active_users"}).AddRow(1))
	mock.ExpectQuery(`(?s)SELECT.*COUNT\(\*\).*FROM usage_logs`).
		// 性能统计现在同时读取覆盖边界（raw_safe_from），用于把分母换成实际覆盖分钟数。
		// 边界为零值表示未知，分母回落到整窗口 5 分钟，与旧实现一致（10 次 → 2 RPM）。
		WillReturnRows(sqlmock.NewRows([]string{"requests", "tokens", "coverage_start"}).AddRow(10, 500, nil))
	mock.ExpectCommit()
	stats := &DashboardStats{TotalUsers: 9}
	require.NoError(t, repo.fillDashboardUsageStatsAggregated(context.Background(), stats, day, day.Add(12*time.Hour)))
	data, err := json.Marshal(stats)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(data, &payload))
	require.Nil(t, payload["total_actual_cost"])
	require.NotContains(t, payload, "verified_totals")
	require.Nil(t, payload["average_duration_ms"])
	require.Equal(t, float64(2), payload["today_actual_cost"])
	require.Equal(t, float64(9), payload["total_users"])
	require.Equal(t, float64(2), payload["rpm"])
	require.Equal(t, map[string]any{"total": false, "today": true, "hourly": true, "performance": true}, payload["usage_availability"])
	require.NoError(t, mock.ExpectationsWereMet())
}
