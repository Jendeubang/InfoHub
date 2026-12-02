-- 迁移：000148_observability_batchimport_persistence
-- 说明：为可观测 trace 与批量导入任务增加持久化表，支持多副本部署与重启恢复。
-- 背景：observability.Store 与 batchimport.Store 原为进程内存储，重启即丢失；
--       生产多副本部署时各副本数据不共享，无法统一查询与重试。
DO $$ BEGIN RAISE NOTICE '[Migration 000148] Create observability traces and batch import task tables'; END $$;

-- 观测链路：一次问答请求的追踪记录。
CREATE TABLE IF NOT EXISTS observability_traces (
    id              VARCHAR(255) PRIMARY KEY,
    tenant_id       BIGINT       NOT NULL DEFAULT 0,
    user_id         VARCHAR(255) NOT NULL DEFAULT '',
    session_id      VARCHAR(255) NOT NULL DEFAULT '',
    started_at      TIMESTAMPTZ  NOT NULL,
    ended_at        TIMESTAMPTZ,
    duration_ms     BIGINT       NOT NULL DEFAULT 0,
    events          JSONB        NOT NULL DEFAULT '[]'::jsonb,
    models          JSONB        NOT NULL DEFAULT '[]'::jsonb,
    kb_ids          JSONB        NOT NULL DEFAULT '[]'::jsonb,
    prompt_tokens   INTEGER      NOT NULL DEFAULT 0,
    completion_tokens INTEGER    NOT NULL DEFAULT 0,
    cost_cny        DOUBLE PRECISION NOT NULL DEFAULT 0,
    error_count     INTEGER      NOT NULL DEFAULT 0,
    status          VARCHAR(32)  NOT NULL DEFAULT 'running',
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_obs_traces_tenant_started
    ON observability_traces (tenant_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_obs_traces_session
    ON observability_traces (session_id);
CREATE INDEX IF NOT EXISTS idx_obs_traces_status
    ON observability_traces (status);

COMMENT ON TABLE observability_traces IS
    'Request-level RAG pipeline traces with token usage and cost; persisted for multi-replica observability.';

-- 批量导入任务：ZIP 导入的可查询任务快照。
CREATE TABLE IF NOT EXISTS batch_import_tasks (
    id          VARCHAR(64)  PRIMARY KEY,
    tenant_id   BIGINT       NOT NULL DEFAULT 0,
    kb_id       VARCHAR(64)  NOT NULL DEFAULT '',
    status      VARCHAR(32)  NOT NULL DEFAULT 'pending',
    total       INTEGER      NOT NULL DEFAULT 0,
    success     INTEGER      NOT NULL DEFAULT 0,
    failed      INTEGER      NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_batch_tasks_tenant_created
    ON batch_import_tasks (tenant_id, created_at DESC);

COMMENT ON TABLE batch_import_tasks IS
    'Batch import task snapshot; task state persisted so retry works after restart or on another replica.';

-- 批量导入条目：每个 ZIP 内文件的状态、失败原因与原始字节。
-- 注意：data 列仅供 retry 使用，查询进度接口不得 SELECT 此列（单任务可达 500MB）。
CREATE TABLE IF NOT EXISTS batch_import_entries (
    id          BIGSERIAL    PRIMARY KEY,
    task_id     VARCHAR(64)  NOT NULL REFERENCES batch_import_tasks(id) ON DELETE CASCADE,
    entry_index INTEGER      NOT NULL DEFAULT 0,
    name        VARCHAR(1024) NOT NULL DEFAULT '',
    status      VARCHAR(32)  NOT NULL DEFAULT 'pending',
    error       TEXT         NOT NULL DEFAULT '',
    data        BYTEA,
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (task_id, entry_index)
);

CREATE INDEX IF NOT EXISTS idx_batch_entries_task
    ON batch_import_entries (task_id, entry_index);

COMMENT ON TABLE batch_import_entries IS
    'Per-file status within a batch import task; binary payload is intentionally not stored.';
