CREATE TABLE IF NOT EXISTS chat_capture_group_config (
    chat_id                TEXT PRIMARY KEY,
    tenant_id              INTEGER NOT NULL DEFAULT 0,
    group_name             TEXT NOT NULL DEFAULT '',
    target_kb_id           TEXT NOT NULL,
    sensitivity_level      TEXT NOT NULL DEFAULT 'SENSITIVE',
    capture_mode           TEXT NOT NULL DEFAULT 'summary',
    publish_mode           TEXT NOT NULL DEFAULT 'manual_review',
    summary_window_minutes INTEGER NOT NULL DEFAULT 120,
    enabled                INTEGER NOT NULL DEFAULT 1,
    updated_by             TEXT NOT NULL DEFAULT '',
    updated_at             DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

ALTER TABLE chat_capture_candidates ADD COLUMN record_kind TEXT NOT NULL DEFAULT 'message';
ALTER TABLE chat_capture_candidates ADD COLUMN sensitivity_level TEXT NOT NULL DEFAULT 'SENSITIVE';
