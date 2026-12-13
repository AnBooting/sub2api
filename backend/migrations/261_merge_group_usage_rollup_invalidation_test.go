//go:build unit

package migrations

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Check each entry point separately. A lock or guard in a different trigger
// (or a comment) cannot protect a write through this one.
func TestMigration261GroupUsageInvalidation(t *testing.T) {
	content, err := FS.ReadFile("261_merge_group_usage_rollup_invalidation.sql")
	require.NoError(t, err)
	var statements []string
	for _, line := range strings.Split(string(content), "\n") {
		code, _, _ := strings.Cut(line, "--")
		statements = append(statements, code)
	}
	sql := strings.Join(strings.Fields(strings.Join(statements, " ")), " ")
	require.NotContains(t, sql, "bump_usage_stats_repair_")
	require.NotContains(t, sql, "DROP TRIGGER")
	require.NotContains(t, sql, "current_setting")
	require.NotContains(t, sql, "FOR UPDATE")
	require.NotContains(t, sql, "UPDATE usage_group_rollup_state")

	for name, guards := range map[string][]string{
		"invalidate_group_usage_rollup_state()": {
			"OLD.group_id IS NOT NULL AND OLD.created_at >= state_expired_before",
			"NEW.group_id IS NOT NULL AND NEW.created_at >= state_expired_before",
			"old_date::timestamp AT TIME ZONE configured_timezone < safe_from",
			"new_date::timestamp AT TIME ZONE configured_timezone < safe_from",
			"LEAST(old_date, new_date)",
		},
		"invalidate_group_usage_rollup_state_after_insert()": {
			"MIN((created_at AT TIME ZONE configured_timezone)::date)",
			"FROM inserted_usage_logs WHERE group_id IS NOT NULL AND created_at >= state_expired_before",
			"::date::timestamp AT TIME ZONE configured_timezone) >= safe_from",
		},
		"invalidate_group_usage_rollups_at(affected_at TIMESTAMPTZ, bucket_timezone TEXT)": {
			"bucket_timezone IS DISTINCT FROM configured_timezone",
			"GREATEST(affected_at, state_expired_before) AT TIME ZONE configured_timezone",
			"affected_date::timestamp AT TIME ZONE configured_timezone >= safe_from",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, body, found := strings.Cut(sql, "CREATE OR REPLACE FUNCTION "+name)
			require.True(t, found)
			body, _, found = strings.Cut(body, "$$;")
			require.True(t, found)
			_, afterState, found := strings.Cut(body, "FROM usage_group_rollup_state WHERE id = 1 FOR KEY SHARE;")
			require.True(t, found, "invalidation must coexist with the build snapshot")
			stateCheck, afterControl, found := strings.Cut(afterState, "SELECT raw_safe_from, timezone_name INTO safe_from, configured_timezone FROM usage_stats_repair_control WHERE id = 1 FOR SHARE;")
			require.True(t, found, "lock state before repair control")
			require.Contains(t, stateCheck, "IF NOT FOUND THEN RAISE EXCEPTION 'missing group rollup state'")
			require.Contains(t, afterControl, "IF NOT FOUND THEN RAISE EXCEPTION 'missing usage statistics repair control'")
			beforeApply, _, found := strings.Cut(afterControl, "PERFORM apply_group_usage_rollup_invalidation(affected_date);")
			require.True(t, found, "251 updates both closed_before and build_dirty_from")
			for _, guard := range guards {
				require.Contains(t, beforeApply, guard)
			}
		})
	}
}
