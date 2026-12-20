package repository

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// A user or key created after the gap cannot have used it. The oldest
// surviving usage log is not a proof of when their history began.
func (r *usageLogRepository) WithUserUsageStatsSnapshot(ctx context.Context, userID, apiKeyID int64, start, end time.Time, read func(service.UsageLogRepository) error) error {
	return r.readUsageStatsSnapshot(ctx, func(snapshot *usageLogRepository) error {
		var created time.Time
		query, args := "SELECT created_at FROM users WHERE id=$1", []any{userID}
		if apiKeyID > 0 {
			query, args = "SELECT created_at FROM api_keys WHERE user_id=$1 AND id=$2", []any{userID, apiKeyID}
		}
		if err := scanSingleRow(ctx, snapshot.sql, query, args, &created); err != nil {
			return err
		}
		if start.Before(created) {
			start = created
		}
		if start.Before(end) {
			if err := snapshot.CheckUsageStatsAvailable(ctx, start, end); err != nil {
				return err
			}
		}
		return read(snapshot)
	})
}
