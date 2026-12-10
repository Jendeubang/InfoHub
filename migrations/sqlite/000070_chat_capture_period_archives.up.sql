CREATE TABLE IF NOT EXISTS chat_capture_period_archives (
    id TEXT PRIMARY KEY,
    tenant_id INTEGER NOT NULL,
    chat_id TEXT NOT NULL,
    group_name TEXT NOT NULL DEFAULT '',
    period_type TEXT NOT NULL,
    period_key TEXT NOT NULL,
    target_kb_id TEXT NOT NULL,
    knowledge_id TEXT NOT NULL DEFAULT '',
    content_hash TEXT NOT NULL DEFAULT '',
    summary_markdown TEXT NOT NULL DEFAULT '',
    source_count INTEGER NOT NULL DEFAULT 0,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_chat_capture_period_unique
    ON chat_capture_period_archives (tenant_id, chat_id, period_type, period_key);

CREATE INDEX IF NOT EXISTS idx_chat_capture_period_lookup
    ON chat_capture_period_archives (tenant_id, chat_id, period_type, updated_at DESC);
