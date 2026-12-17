-- 260 conservatively starts coverage at migration time on upgrades. On an
-- unused database there is no earlier history to lose: coverage starts at
-- the initial group watermark, including the entire installation day.
WITH fresh AS (
    UPDATE usage_stats_repair_control AS c
       SET raw_safe_from = s.closed_before::timestamp AT TIME ZONE c.timezone_name,
           updated_at = clock_timestamp()
      FROM usage_group_rollup_state AS s
     WHERE c.id = 1 AND s.id = 1 AND c.generation = 1
       AND s.closed_before = DATE '1970-01-01'
       AND NOT EXISTS (SELECT 1 FROM users)
       AND NOT EXISTS (SELECT 1 FROM usage_logs)
       AND NOT EXISTS (SELECT 1 FROM usage_stats_repair_days)
       AND NOT EXISTS (SELECT 1 FROM usage_dashboard_daily)
       AND NOT EXISTS (SELECT 1 FROM usage_group_daily_rollups)
    RETURNING c.timezone_name
)
UPDATE usage_group_rollup_state AS s
   SET timezone_name = fresh.timezone_name, updated_at = clock_timestamp()
  FROM fresh WHERE s.id = 1;
