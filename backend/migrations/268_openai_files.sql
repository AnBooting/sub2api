-- OpenAI Files API 中继的归属表（gateway.openai_files_enabled）。
--
-- 只存元数据：文件内容由 OpenAI 托管，本站不落盘、不入库；上游凭据也不入库。
-- upstream_file_id 就是 OpenAI 返回并原样交给客户端的 file_id，引用它的
-- /v1/responses 请求只能路由到 account_id 对应的账号。
--
-- 删除后保留行（status = 'deleted'）：旧 id 仍须能认出归属，否则会退化成
-- 「未知 id」被原样转发。出于同一原因不建外键，用户、Key、账号被删除时行不级联消失。
CREATE TABLE IF NOT EXISTS openai_files (
    id               BIGSERIAL PRIMARY KEY,
    user_id          BIGINT      NOT NULL,
    api_key_id       BIGINT      NOT NULL,
    group_id         BIGINT,
    account_id       BIGINT      NOT NULL,
    upstream_file_id TEXT        NOT NULL,
    filename         TEXT        NOT NULL,
    mime             TEXT        NOT NULL DEFAULT '',
    bytes            BIGINT      NOT NULL,
    purpose          TEXT        NOT NULL,
    sha256           TEXT        NOT NULL,
    status           TEXT        NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL,
    expires_at       TIMESTAMPTZ,
    deleted_at       TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS openai_files_upstream_file_id_idx
    ON openai_files (upstream_file_id);

CREATE INDEX IF NOT EXISTS openai_files_user_created_idx
    ON openai_files (user_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL;

-- 进行中的上传占位：在文件登记之前就计入该用户的并发数、文件数与字节数，使并发上传
-- 不能一起越过配额。登记文件或上传失败时删除；进程崩溃遗留的占位到 expires_at 后失效。
CREATE TABLE IF NOT EXISTS openai_file_uploads (
    id         BIGSERIAL PRIMARY KEY,
    user_id    BIGINT      NOT NULL,
    bytes      BIGINT      NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS openai_file_uploads_user_idx
    ON openai_file_uploads (user_id);

-- Rollback: DROP TABLE openai_files; DROP TABLE openai_file_uploads;
