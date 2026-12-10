CREATE TABLE IF NOT EXISTS wecom_workspace_sync_configs (
    id TEXT PRIMARY KEY,
    tenant_id INTEGER NOT NULL,
    name TEXT NOT NULL,
    source_type TEXT NOT NULL,
    target_kb_id TEXT NOT NULL,
    sensitivity_level TEXT NOT NULL DEFAULT 'SENSITIVE',
    owner_dept_id INTEGER,
    space_id TEXT NOT NULL DEFAULT '',
    folder_id TEXT NOT NULL DEFAULT '',
    lookback_hours INTEGER NOT NULL DEFAULT 72,
    sync_interval_minutes INTEGER NOT NULL DEFAULT 60,
    enabled INTEGER NOT NULL DEFAULT 1,
    last_sync_at DATETIME,
    last_sync_status TEXT NOT NULL DEFAULT '',
    last_sync_message TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_wecom_ws_sync_cfg_tenant
    ON wecom_workspace_sync_configs (tenant_id, enabled);

CREATE TABLE IF NOT EXISTS wecom_workspace_sync_items (
    id TEXT PRIMARY KEY,
    tenant_id INTEGER NOT NULL,
    config_id TEXT NOT NULL,
    source_type TEXT NOT NULL,
    external_id TEXT NOT NULL,
    title TEXT NOT NULL DEFAULT '',
    content_hash TEXT NOT NULL DEFAULT '',
    knowledge_id TEXT NOT NULL DEFAULT '',
    target_kb_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'synced',
    error_message TEXT NOT NULL DEFAULT '',
    synced_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_wecom_ws_sync_item_unique
    ON wecom_workspace_sync_items (tenant_id, source_type, external_id);

CREATE INDEX IF NOT EXISTS idx_wecom_ws_sync_item_cfg
    ON wecom_workspace_sync_items (tenant_id, config_id, synced_at DESC);
