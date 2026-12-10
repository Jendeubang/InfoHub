-- 群聊免审核自动沉淀：按自然日/自然周/自然月唯一归档映射表（支持无碎片覆盖更新）
CREATE TABLE IF NOT EXISTS chat_capture_period_archives (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    chat_id VARCHAR(128) NOT NULL,
    group_name VARCHAR(255) NOT NULL DEFAULT '',
    period_type VARCHAR(16) NOT NULL, -- daily | weekly | monthly
    period_key VARCHAR(32) NOT NULL,  -- YYYY-MM-DD | YYYY-Www | YYYY-MM
    target_kb_id VARCHAR(64) NOT NULL,
    knowledge_id VARCHAR(64) NOT NULL DEFAULT '',
    content_hash VARCHAR(64) NOT NULL DEFAULT '',
    summary_markdown TEXT NOT NULL DEFAULT '',
    source_count INT NOT NULL DEFAULT 0,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_chat_capture_period_unique
    ON chat_capture_period_archives (tenant_id, chat_id, period_type, period_key);

CREATE INDEX IF NOT EXISTS idx_chat_capture_period_lookup
    ON chat_capture_period_archives (tenant_id, chat_id, period_type, updated_at DESC);
