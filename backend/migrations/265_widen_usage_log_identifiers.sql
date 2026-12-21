-- 计费键与 usage_billing_dedup 保持相同上限，异步任务号加前缀后可能超过 64 字符。
-- 模型映射允许 200 字符的别名，明细须保留原始、请求和上游名称。
SET LOCAL lock_timeout = '5s';

ALTER TABLE usage_logs
    ALTER COLUMN request_id TYPE VARCHAR(255),
    ALTER COLUMN model TYPE VARCHAR(255),
    ALTER COLUMN requested_model TYPE VARCHAR(255),
    ALTER COLUMN upstream_model TYPE VARCHAR(255);
