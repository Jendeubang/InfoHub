-- 000161_chat_capture_group_config.up.sql
-- 群聊自动沉淀按群配置表（Stage 3）：
-- 支持配置目标知识库、敏感级别、沉淀模式（总结/逐条/双模式）与发布策略，
-- 彻底消除硬编码测试群与测试 KB UUID。

CREATE TABLE IF NOT EXISTS chat_capture_group_config (
    chat_id                VARCHAR(128) PRIMARY KEY,
    tenant_id              BIGINT NOT NULL DEFAULT 0,
    group_name             VARCHAR(255) NOT NULL DEFAULT '',
    target_kb_id           VARCHAR(64) NOT NULL,
    sensitivity_level      VARCHAR(16) NOT NULL DEFAULT 'SENSITIVE',
    capture_mode           VARCHAR(24) NOT NULL DEFAULT 'summary',
    publish_mode           VARCHAR(24) NOT NULL DEFAULT 'manual_review',
    summary_window_minutes INT NOT NULL DEFAULT 120,
    enabled                BOOLEAN NOT NULL DEFAULT TRUE,
    updated_by             VARCHAR(64) NOT NULL DEFAULT '',
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_cc_group_sensitivity CHECK (sensitivity_level IN ('PUBLIC', 'INTERNAL', 'SENSITIVE', 'RESTRICTED')),
    CONSTRAINT chk_cc_group_capture_mode CHECK (capture_mode IN ('summary', 'per_message', 'both')),
    CONSTRAINT chk_cc_group_publish_mode CHECK (publish_mode IN ('manual_review', 'auto_publish'))
);

CREATE INDEX IF NOT EXISTS idx_cc_group_config_tenant_enabled
    ON chat_capture_group_config (tenant_id, enabled);

ALTER TABLE chat_capture_candidates
    ADD COLUMN IF NOT EXISTS record_kind VARCHAR(24) NOT NULL DEFAULT 'message';

ALTER TABLE chat_capture_candidates
    ADD COLUMN IF NOT EXISTS sensitivity_level VARCHAR(16) NOT NULL DEFAULT 'SENSITIVE';
