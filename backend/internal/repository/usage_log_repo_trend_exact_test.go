//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

func TestDashboardExactRangeUsesRawZonedTrends(t *testing.T) {
	db, mock := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	ctx := usagestats.WithExactDashboardZone(context.Background(), "Asia/Kolkata")
	start := time.Date(2026, 12, 19, 4, 30, 0, 334000000, time.UTC)
	for _, unit := range []string{"hour", "day"} {
		end := start.Add(168 * time.Hour)
		mock.ExpectQuery(`TO_CHAR\(created_at AT TIME ZONE \$3, .*FROM usage_logs WHERE created_at >= \$1 AND created_at < \$2`).WithArgs(start, end, "Asia/Kolkata").WillReturnRows(sqlmock.NewRows([]string{"date"}))
		_, err := repo.GetUsageTrendWithUsageFilters(ctx, start, end, unit, UsageLogFilters{})
		require.NoError(t, err)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}
