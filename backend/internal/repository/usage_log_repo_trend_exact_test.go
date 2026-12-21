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
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	ctx := usagestats.WithExactDashboardZone(context.Background(), loc.String())
	start := time.Date(2026, 10, 26, 0, 30, 0, 334000000, loc)
	end := start.Add(168 * time.Hour)
	for _, unit := range []string{"hour", "day"} {
		q := mock.ExpectQuery(`TO_CHAR\(created_at AT TIME ZONE \$3, .*FROM usage_logs WHERE created_at >= \$1 AND created_at < \$2`)
		if unit == "hour" {
			from := time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC).In(loc)
			q.WithArgs(start, end, loc.String(), from, from.Add(time.Hour))
		} else {
			q.WithArgs(start, end, loc.String())
		}
		q.WillReturnRows(sqlmock.NewRows([]string{"date"}))
		_, err := repo.GetUsageTrendWithUsageFilters(ctx, start, end, unit, UsageLogFilters{})
		require.NoError(t, err)
	}
	// Lord Howe's clock rolls back thirty minutes, and this window starts
	// after the transition. The first local occurrence has no rows in scope.
	loc, err = time.LoadLocation("Australia/Lord_Howe")
	require.NoError(t, err)
	ctx = usagestats.WithExactDashboardZone(context.Background(), loc.String())
	from := time.Date(2026, 4, 4, 15, 0, 0, 0, time.UTC).In(loc)
	start, end = from.Add(time.Minute), from.Add(time.Hour)
	mock.ExpectQuery(`CASE WHEN created_at >= \$4 AND created_at < \$5 THEN ' \(2\)'.*AND user_id = \$6`).
		WithArgs(start, end, loc.String(), from, from.Add(30*time.Minute), int64(42)).
		WillReturnRows(sqlmock.NewRows([]string{"date"}))
	_, err = repo.GetUsageTrendWithUsageFilters(ctx, start, end, "hour", UsageLogFilters{UserID: 42})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
