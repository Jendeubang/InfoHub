-- 企微会议纪要 & 微盘自动同步插件配置表与幂等同步记录表
CREATE TABLE IF NOT EXISTS wecom_workspace_sync_configs (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    name VARCHAR(128) NOT NULL,
    source_type VARCHAR(24) NOT NULL, -- meeting | wedrive
    target_kb_id VARCHAR(64) NOT NULL,
    sensitivity_level VARCHAR(16) NOT NULL DEFAULT 'SENSITIVE',
    owner_dept_id BIGINT,
    space_id VARCHAR(128) NOT NULL DEFAULT '',
    folder_id VARCHAR(128) NOT NULL DEFAULT '',
    lookback_hours INT NOT NULL DEFAULT 72,
    sync_interval_minutes INT NOT NULL DEFAULT 60,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    last_sync_at TIMESTAMP WITH TIME ZONE,
    last_sync_status VARCHAR(32) NOT NULL DEFAULT '',
    last_sync_message TEXT NOT NULL DEFAULT '',
    updated_by VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_wecom_ws_sync_cfg_tenant
    ON wecom_workspace_sync_configs (tenant_id, enabled);

CREATE TABLE IF NOT EXISTS wecom_workspace_sync_items (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    config_id VARCHAR(36) NOT NULL,
    source_type VARCHAR(24) NOT NULL,
    external_id VARCHAR(255) NOT NULL,
    title VARCHAR(255) NOT NULL DEFAULT '',
    content_hash VARCHAR(64) NOT NULL DEFAULT '',
    knowledge_id VARCHAR(64) NOT NULL DEFAULT '',
    target_kb_id VARCHAR(64) NOT NULL DEFAULT '',
    status VARCHAR(24) NOT NULL DEFAULT 'synced',
    error_message TEXT NOT NULL DEFAULT '',
    synced_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_wecom_ws_sync_item_unique
    ON wecom_workspace_sync_items (tenant_id, source_type, external_id);

CREATE INDEX IF NOT EXISTS idx_wecom_ws_sync_item_cfg
    ON wecom_workspace_sync_items (tenant_id, config_id, synced_at DESC);
