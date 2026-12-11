-- 000165_qa_feedback_loop.up.sql
-- 企业知识中台：问答点赞/点踩反馈闭环与坏例知识盲区台账
CREATE TABLE IF NOT EXISTS qa_feedback_records (
    id                    VARCHAR(64) PRIMARY KEY,
    tenant_id             BIGINT NOT NULL,
    session_id            VARCHAR(64) NOT NULL DEFAULT '',
    message_id            VARCHAR(64) NOT NULL DEFAULT '',
    request_id            VARCHAR(128) NOT NULL DEFAULT '',
    user_id               VARCHAR(64) NOT NULL DEFAULT '',
    user_name             VARCHAR(128) NOT NULL DEFAULT '',
    channel               VARCHAR(32) NOT NULL DEFAULT 'web',
    rating                VARCHAR(16) NOT NULL,
    reason_category       VARCHAR(64) NOT NULL DEFAULT '',
    comment               TEXT NOT NULL DEFAULT '',
    query_text            TEXT NOT NULL DEFAULT '',
    answer_text           TEXT NOT NULL DEFAULT '',
    knowledge_base_id     VARCHAR(64) NOT NULL DEFAULT '',
    status                VARCHAR(32) NOT NULL DEFAULT 'open',
    resolved_knowledge_id VARCHAR(64) NOT NULL DEFAULT '',
    resolved_by           VARCHAR(64) NOT NULL DEFAULT '',
    resolved_at           TIMESTAMPTZ,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_qa_feedback_tenant_rating_status
    ON qa_feedback_records (tenant_id, rating, status, created_at DESC);

CREATE UNIQUE INDEX IF NOT EXISTS uq_qa_feedback_tenant_msg_user
    ON qa_feedback_records (tenant_id, message_id, user_id)
    WHERE message_id <> '';
