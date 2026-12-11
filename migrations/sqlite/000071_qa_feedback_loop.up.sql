-- 000071_qa_feedback_loop.up.sql
CREATE TABLE IF NOT EXISTS qa_feedback_records (
    id                    TEXT PRIMARY KEY,
    tenant_id             INTEGER NOT NULL,
    session_id            TEXT NOT NULL DEFAULT '',
    message_id            TEXT NOT NULL DEFAULT '',
    request_id            TEXT NOT NULL DEFAULT '',
    user_id               TEXT NOT NULL DEFAULT '',
    user_name             TEXT NOT NULL DEFAULT '',
    channel               TEXT NOT NULL DEFAULT 'web',
    rating                TEXT NOT NULL,
    reason_category       TEXT NOT NULL DEFAULT '',
    comment               TEXT NOT NULL DEFAULT '',
    query_text            TEXT NOT NULL DEFAULT '',
    answer_text           TEXT NOT NULL DEFAULT '',
    knowledge_base_id     TEXT NOT NULL DEFAULT '',
    status                TEXT NOT NULL DEFAULT 'open',
    resolved_knowledge_id TEXT NOT NULL DEFAULT '',
    resolved_by           TEXT NOT NULL DEFAULT '',
    resolved_at           DATETIME,
    created_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_qa_feedback_tenant_rating_status
    ON qa_feedback_records (tenant_id, rating, status, created_at DESC);
