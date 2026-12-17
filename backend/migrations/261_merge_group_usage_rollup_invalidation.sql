-- 新库按 251 → 260 执行，已装 260 的库再补 251。两者都覆盖了 222 的触发器函数。
-- 保留 260 独立的修复队列触发器，复用 251 的原子更新，同时处理发布水位和在建脏日。
-- 与重建按相同顺序锁定状态、修复控制行。KEY SHARE 允许计算期写入，与登记和发布串行。
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE FUNCTION invalidate_group_usage_rollup_state()
RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    state_closed_before DATE;
    state_building_until DATE;
    state_build_dirty_from DATE;
    state_expired_before TIMESTAMPTZ;
    safe_from TIMESTAMPTZ;
    configured_timezone TEXT;
    affected_date DATE;
    old_date DATE;
    new_date DATE;
BEGIN
    SELECT closed_before, building_until, build_dirty_from, expired_before
    INTO state_closed_before, state_building_until, state_build_dirty_from, state_expired_before
    FROM usage_group_rollup_state WHERE id = 1 FOR KEY SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'missing group rollup state'; END IF;

    SELECT raw_safe_from, timezone_name INTO safe_from, configured_timezone
    FROM usage_stats_repair_control WHERE id = 1 FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'missing usage statistics repair control'; END IF;

    -- 先分别过滤旧行、新行，再取较早的可重算日，避免跨边界更新漏记另一侧。
    IF OLD.group_id IS NOT NULL AND OLD.created_at >= state_expired_before THEN
        old_date := (OLD.created_at AT TIME ZONE configured_timezone)::date;
        IF old_date::timestamp AT TIME ZONE configured_timezone < safe_from THEN
            old_date := NULL;
        END IF;
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.group_id IS NOT NULL AND NEW.created_at >= state_expired_before THEN
        new_date := (NEW.created_at AT TIME ZONE configured_timezone)::date;
        IF new_date::timestamp AT TIME ZONE configured_timezone < safe_from THEN
            new_date := NULL;
        END IF;
    END IF;

    affected_date := LEAST(old_date, new_date);
    IF state_closed_before > affected_date
        OR (state_building_until > affected_date
            AND (state_build_dirty_from IS NULL OR state_build_dirty_from > affected_date)) THEN
        PERFORM apply_group_usage_rollup_invalidation(affected_date);
    END IF;

    IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION invalidate_group_usage_rollup_state_after_insert()
RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    state_closed_before DATE;
    state_building_until DATE;
    state_build_dirty_from DATE;
    state_expired_before TIMESTAMPTZ;
    safe_from TIMESTAMPTZ;
    configured_timezone TEXT;
    affected_date DATE;
BEGIN
    SELECT closed_before, building_until, build_dirty_from, expired_before
    INTO state_closed_before, state_building_until, state_build_dirty_from, state_expired_before
    FROM usage_group_rollup_state WHERE id = 1 FOR KEY SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'missing group rollup state'; END IF;

    SELECT raw_safe_from, timezone_name INTO safe_from, configured_timezone
    FROM usage_stats_repair_control WHERE id = 1 FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'missing usage statistics repair control'; END IF;

    SELECT MIN((created_at AT TIME ZONE configured_timezone)::date) INTO affected_date
    FROM inserted_usage_logs
    WHERE group_id IS NOT NULL
        AND created_at >= state_expired_before
        AND ((created_at AT TIME ZONE configured_timezone)::date::timestamp AT TIME ZONE configured_timezone) >= safe_from;

    IF state_closed_before > affected_date
        OR (state_building_until > affected_date
            AND (state_build_dirty_from IS NULL OR state_build_dirty_from > affected_date)) THEN
        PERFORM apply_group_usage_rollup_invalidation(affected_date);
    END IF;

    RETURN NULL;
END;
$$;

-- 应用侧按范围失效，起点保留 251 的过期下界。不能将不完整的自然日重新纳入重建。
CREATE OR REPLACE FUNCTION invalidate_group_usage_rollups_at(affected_at TIMESTAMPTZ, bucket_timezone TEXT)
RETURNS VOID LANGUAGE plpgsql AS $$
DECLARE
    state_expired_before TIMESTAMPTZ;
    safe_from TIMESTAMPTZ;
    configured_timezone TEXT;
    affected_date DATE;
BEGIN
    SELECT expired_before INTO state_expired_before
    FROM usage_group_rollup_state WHERE id = 1 FOR KEY SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'missing group rollup state'; END IF;

    SELECT raw_safe_from, timezone_name INTO safe_from, configured_timezone
    FROM usage_stats_repair_control WHERE id = 1 FOR SHARE;
    IF NOT FOUND THEN RAISE EXCEPTION 'missing usage statistics repair control'; END IF;

    IF bucket_timezone IS DISTINCT FROM configured_timezone THEN
        RAISE EXCEPTION 'group rollup and usage repair timezones differ';
    END IF;
    IF affected_at IS NULL THEN RETURN; END IF;

    affected_date := (GREATEST(affected_at, state_expired_before) AT TIME ZONE configured_timezone)::date;
    IF affected_date::timestamp AT TIME ZONE configured_timezone >= safe_from THEN
        PERFORM apply_group_usage_rollup_invalidation(affected_date);
    END IF;
END;
$$;
