ALTER TABLE groups ADD COLUMN block_probes boolean NOT NULL DEFAULT false;
ALTER TABLE usage_logs ADD COLUMN is_probe boolean NOT NULL DEFAULT false;

-- Keep original totals intact, including in buckets built before probe tagging.
ALTER TABLE usage_dashboard_hourly
    ADD COLUMN probe_read_tokens bigint NOT NULL DEFAULT 0,
    ADD COLUMN probe_prompt_tokens bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_dashboard_daily
    ADD COLUMN probe_read_tokens bigint NOT NULL DEFAULT 0,
    ADD COLUMN probe_prompt_tokens bigint NOT NULL DEFAULT 0;
