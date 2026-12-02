-- 迁移：000054_observability_batchimport_persistence (SQLite / Lite)
-- 与 versioned/000148 对应，为 observability 与 batchimport 提供持久化表。

CREATE TABLE IF NOT EXISTS observability_traces (
    id VARCHAR(255) PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    user_id VARCHAR(255) NOT NULL DEFAULT '',
    session_id VARCHAR(255) NOT NULL DEFAULT '',
    started_at DATETIME NOT NULL,
    ended_at DATETIME,
    duration_ms BIGINT NOT NULL DEFAULT 0,
    events TEXT NOT NULL DEFAULT '[]',
    models TEXT NOT NULL DEFAULT '[]',
    kb_ids TEXT NOT NULL DEFAULT '[]',
    prompt_tokens INTEGER NOT NULL DEFAULT 0,
    completion_tokens INTEGER NOT NULL DEFAULT 0,
    cost_cny REAL NOT NULL DEFAULT 0,
    error_count INTEGER NOT NULL DEFAULT 0,
    status VARCHAR(32) NOT NULL DEFAULT 'running',
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_obs_traces_tenant_started
    ON observability_traces(tenant_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_obs_traces_session ON observability_traces(session_id);

CREATE TABLE IF NOT EXISTS batch_import_tasks (
    id VARCHAR(64) PRIMARY KEY,
    tenant_id BIGINT NOT NULL DEFAULT 0,
    kb_id VARCHAR(64) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    total INTEGER NOT NULL DEFAULT 0,
    success INTEGER NOT NULL DEFAULT 0,
    failed INTEGER NOT NULL DEFAULT 0,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_batch_tasks_tenant_created
    ON batch_import_tasks(tenant_id, created_at DESC);

CREATE TABLE IF NOT EXISTS batch_import_entries (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id VARCHAR(64) NOT NULL REFERENCES batch_import_tasks(id) ON DELETE CASCADE,
    entry_index INTEGER NOT NULL DEFAULT 0,
    name VARCHAR(1024) NOT NULL DEFAULT '',
    status VARCHAR(32) NOT NULL DEFAULT 'pending',
    error TEXT NOT NULL DEFAULT '',
    data BLOB,
    created_at DATETIME NOT NULL,
    updated_at DATETIME NOT NULL,
    UNIQUE (task_id, entry_index)
);
CREATE INDEX IF NOT EXISTS idx_batch_entries_task ON batch_import_entries(task_id, entry_index);
