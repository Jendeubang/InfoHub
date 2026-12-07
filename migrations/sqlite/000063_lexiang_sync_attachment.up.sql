-- 迁移：000063_lexiang_sync_attachment (SQLite / Lite)
-- 对应 PG 000157；新增附件级同步表 sync_attachment。
-- 方言差异：BIGINT/INTEGER→INTEGER，BOOLEAN→INTEGER，TIMESTAMPTZ→DATETIME(UTC)，
--           JSONB→TEXT（details 容器扩键不改 DDL）。
-- 死信复用 state='dead'；result 不含 skipped（格式拒绝记 state='skipped' + result=''）。
-- page_key 由 Go 层统一计算 sha256(tenant_id|kb_id|source_type|source_id)，SQL 不回填。
-- up 幂等：CREATE TABLE/INDEX IF NOT EXISTS。

CREATE TABLE IF NOT EXISTS sync_attachment (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    tenant_id             INTEGER      NOT NULL DEFAULT 0,
    knowledge_base_id     VARCHAR(36)  NOT NULL DEFAULT '',
    source_type           VARCHAR(32)  NOT NULL,
    source_id             VARCHAR(64)  NOT NULL,
    attachment_id         VARCHAR(128) NOT NULL,          -- 源端附件 ID（可含复合键）
    position              INTEGER      NOT NULL DEFAULT 0, -- 附件在正文中的序号
    mapping_id            VARCHAR(64)  NOT NULL DEFAULT '',
    page_key              VARCHAR(128) NOT NULL DEFAULT '',
    target_entry_id       VARCHAR(64)  NOT NULL DEFAULT '',
    target_file_id        VARCHAR(64)  NOT NULL DEFAULT '',
    file_name             VARCHAR(255) NOT NULL DEFAULT '',
    file_type             VARCHAR(64)  NOT NULL DEFAULT '',
    file_size             INTEGER      NOT NULL DEFAULT 0, -- 字节
    file_hash             VARCHAR(64)  NOT NULL DEFAULT '', -- 源文件 SHA-256
    target_hash           VARCHAR(64)  NOT NULL DEFAULT '', -- 回读乐享文件 SHA-256
    source_version        VARCHAR(64)  NOT NULL DEFAULT '',
    state                 VARCHAR(16)  NOT NULL DEFAULT 'pending',
    trigger               VARCHAR(16)  NOT NULL DEFAULT 'event',
    conflict_policy       VARCHAR(16)  NOT NULL DEFAULT 'overwrite',
    result                VARCHAR(16)  NOT NULL DEFAULT '',  -- ''/success/blocked/denied/failed
    decision              VARCHAR(16)  NOT NULL DEFAULT '',  -- ''/allow/deny
    last_audit_id         INTEGER,
    last_error            TEXT         NOT NULL DEFAULT '',
    retry_count           INTEGER      NOT NULL DEFAULT 0,
    attempt_count         INTEGER      NOT NULL DEFAULT 0,
    retry_at              DATETIME,
    last_sync_at          DATETIME,
    last_checked_at       DATETIME,
    row_version           INTEGER      NOT NULL DEFAULT 0,
    created_at            DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    finished_at           DATETIME,
    deleted_at            DATETIME,
    CONSTRAINT uq_sync_attachment_source UNIQUE (tenant_id, source_type, source_id, attachment_id),
    CONSTRAINT ck_sync_attachment_state CHECK (state IN ('pending','syncing','synced','failed','skipped','blocked','denied','dead')),
    CONSTRAINT ck_sync_attachment_result CHECK (result IN ('','success','blocked','denied','failed')),
    CONSTRAINT ck_sync_attachment_decision CHECK (decision IN ('','allow','deny'))
);

-- target_file_id 非空时唯一；软删行不参与。
CREATE UNIQUE INDEX IF NOT EXISTS uq_sync_attachment_target_file
    ON sync_attachment (target_file_id) WHERE target_file_id <> '' AND deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_sync_attachment_state_retry
    ON sync_attachment (state, retry_at) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_sync_attachment_page
    ON sync_attachment (page_key) WHERE page_key <> '' AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_sync_attachment_source
    ON sync_attachment (tenant_id, source_type, source_id) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_sync_attachment_audit
    ON sync_attachment (last_audit_id) WHERE last_audit_id IS NOT NULL;
