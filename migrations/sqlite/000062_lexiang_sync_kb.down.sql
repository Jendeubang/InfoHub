-- 回滚迁移：000062_lexiang_sync_kb (SQLite / Lite)
-- 移除 000062 新增的列/索引，并把 sync_target_mapping 恢复为 000061 形状
-- （含旧 uq_sync_target_mapping_target 唯一约束）；sync_state 不重建表。
-- 生产回滚先逐库 sync_confirmed=false 并清理多 KB 共用目标的冲突行，再执行本 down。

DROP INDEX IF EXISTS idx_sync_state_tenant_kb;
DROP INDEX IF EXISTS uq_sync_state_page_key;

ALTER TABLE sync_state DROP COLUMN tenant_id;
ALTER TABLE sync_state DROP COLUMN knowledge_base_id;
ALTER TABLE sync_state DROP COLUMN content_revision;
ALTER TABLE sync_state DROP COLUMN page_key;
ALTER TABLE sync_state DROP COLUMN section_hashes;

-- sync_target_mapping 重建回 000061 形状
DROP INDEX IF EXISTS idx_sync_target_mapping_type_enabled;
DROP TABLE IF EXISTS sync_target_mapping_old;

CREATE TABLE sync_target_mapping_old (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    mapping_id      VARCHAR(64)  NOT NULL,
    source_type     VARCHAR(32)  NOT NULL,
    space_id        VARCHAR(64)  NOT NULL,
    parent_entry_id VARCHAR(64)  NOT NULL,
    display_name    VARCHAR(128) NOT NULL DEFAULT '',
    enabled         INTEGER      NOT NULL DEFAULT 1,
    description     TEXT         NOT NULL DEFAULT '',
    row_version     INTEGER      NOT NULL DEFAULT 0,
    created_at      DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at      DATETIME,
    CONSTRAINT uq_sync_target_mapping_id UNIQUE (mapping_id),
    CONSTRAINT uq_sync_target_mapping_target UNIQUE (source_type, space_id, parent_entry_id)
);

INSERT INTO sync_target_mapping_old (
    id, mapping_id, source_type, space_id, parent_entry_id, display_name, enabled,
    description, row_version, created_at, updated_at, deleted_at
)
SELECT
    id, mapping_id, source_type, space_id, parent_entry_id, display_name, enabled,
    description, row_version, created_at, updated_at, deleted_at
FROM sync_target_mapping;

DROP TABLE sync_target_mapping;
ALTER TABLE sync_target_mapping_old RENAME TO sync_target_mapping;

CREATE INDEX IF NOT EXISTS idx_sync_target_mapping_type_enabled
    ON sync_target_mapping (source_type, enabled) WHERE deleted_at IS NULL;
