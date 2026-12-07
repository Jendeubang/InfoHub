-- 迁移：000062_lexiang_sync_kb (SQLite / Lite)
-- 对应 PG 000156；sync_target_mapping 扩到 KB 维度，sync_state 增 v2 细分字段。
-- 方言差异：BOOLEAN→INTEGER(0/1)，JSONB→TEXT，BIGINT→INTEGER，TIMESTAMPTZ→DATETIME。
-- SQLite 不支持 ALTER TABLE DROP/ADD CONSTRAINT：sync_target_mapping 走
--   「建新表 → 搬数据 → 删旧表 → 改名」重建；sync_state 仅 ADD COLUMN + 建索引，不重建表。
-- payload_version CHECK 由应用层兜底（不重建 sync_state，故不加表级 CHECK）。
-- 兼容口径：历史两条固定映射 sync_confirmed=1 仅为历史 fake/fixed 兼容，不代表真实 KB 授权。
-- page_key 由 Go 层统一计算，本迁移只留空默认值，禁止 md5 或任何 SQL hash 回填表达式。
-- 幂等边界：golang-migrate 版本化保证单次执行；索引用 IF NOT EXISTS、搬数据用显式列名，
--           固定回填随重建完成。SQLite 无 ADD COLUMN IF NOT EXISTS，手工重复执行 up 前须先 down
--           （up/down 循环已实测可重复）。

-- ===== sync_target_mapping 重建（唯一键改为 tenant_id+knowledge_base_id+source_type）=====
DROP INDEX IF EXISTS idx_sync_target_mapping_type_enabled;
DROP TABLE IF EXISTS sync_target_mapping_new;

CREATE TABLE sync_target_mapping_new (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    mapping_id        VARCHAR(64)  NOT NULL,
    source_type       VARCHAR(32)  NOT NULL,
    space_id          VARCHAR(64)  NOT NULL,
    parent_entry_id   VARCHAR(64)  NOT NULL,
    display_name      VARCHAR(128) NOT NULL DEFAULT '',
    enabled           INTEGER      NOT NULL DEFAULT 1,
    description       TEXT         NOT NULL DEFAULT '',
    tenant_id         INTEGER      NOT NULL DEFAULT 0,
    knowledge_base_id VARCHAR(36)  NOT NULL DEFAULT '',
    sync_confirmed    INTEGER      NOT NULL DEFAULT 0,
    content_sections  TEXT         NOT NULL DEFAULT '{"body":true,"summary":true,"faq":true,"attachment":true}',
    row_version       INTEGER      NOT NULL DEFAULT 0,
    created_at        DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at        DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at        DATETIME,
    CONSTRAINT uq_sync_target_mapping_id UNIQUE (mapping_id),
    -- 保留 mapping_id 唯一约束；旧 uq_sync_target_mapping_target 不再创建（多 KB 需共用目标）。
    CONSTRAINT uq_sync_target_mapping_kb UNIQUE (tenant_id, knowledge_base_id, source_type)
);

INSERT INTO sync_target_mapping_new (
    id, mapping_id, source_type, space_id, parent_entry_id, display_name, enabled,
    description, tenant_id, knowledge_base_id, sync_confirmed, content_sections,
    row_version, created_at, updated_at, deleted_at
)
SELECT
    id, mapping_id, source_type, space_id, parent_entry_id, display_name, enabled,
    description, 0, '',
    CASE WHEN mapping_id IN ('kb_document_fixed','message_artifact_fixed') THEN 1 ELSE 0 END,
    '{"body":true,"summary":true,"faq":true,"attachment":true}',
    row_version, created_at, updated_at, deleted_at
FROM sync_target_mapping;

DROP TABLE sync_target_mapping;
ALTER TABLE sync_target_mapping_new RENAME TO sync_target_mapping;

CREATE INDEX IF NOT EXISTS idx_sync_target_mapping_type_enabled
    ON sync_target_mapping (source_type, enabled) WHERE deleted_at IS NULL;

-- ===== sync_state：只 ADD COLUMN + 建索引，不重建表 =====
ALTER TABLE sync_state ADD COLUMN tenant_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sync_state ADD COLUMN knowledge_base_id VARCHAR(36) NOT NULL DEFAULT '';
ALTER TABLE sync_state ADD COLUMN content_revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sync_state ADD COLUMN page_key VARCHAR(128) NOT NULL DEFAULT '';
ALTER TABLE sync_state ADD COLUMN section_hashes TEXT NOT NULL DEFAULT '{}';

-- page_key 唯一：仅对非空且未删除行生效；存量行 page_key='' 可多行共存。
CREATE UNIQUE INDEX IF NOT EXISTS uq_sync_state_page_key
    ON sync_state (page_key) WHERE page_key <> '' AND deleted_at IS NULL;

-- tenant/kb 维度查询索引
CREATE INDEX IF NOT EXISTS idx_sync_state_tenant_kb
    ON sync_state (tenant_id, knowledge_base_id, source_type, source_id)
    WHERE deleted_at IS NULL;
