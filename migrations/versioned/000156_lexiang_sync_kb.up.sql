-- 迁移：000156_lexiang_sync_kb (PostgreSQL)
-- WeKnora → 乐享多知识库自动同步 M0：sync_target_mapping 扩到 KB 维度，sync_state 增 v2 细分字段。
-- 权威口径：AGENT.md 31 / 多库映射终裁；仅新增列/索引与唯一键替换，不改动 audit_logs（含其索引）。
-- 已存在字段不重复添加：sync_state.last_checked_at / payload_version / last_audit_id，
--                        sync_target_mapping.enabled / deleted_at（均已在 000155 建好）。
-- 兼容口径：历史两条固定映射（kb_document_fixed / message_artifact_fixed）sync_confirmed=TRUE
--           仅为历史 fake/fixed 兼容，不代表真实 KB 授权；真实 KB 映射默认 FALSE。
-- page_key 由 Go 层统一计算 sha256(tenant_id|kb_id|source_type|source_id)；
--           本迁移只留空默认值，禁止 md5 或任何 SQL hash 回填表达式。
-- up 幂等：ADD COLUMN IF NOT EXISTS + DROP CONSTRAINT IF EXISTS + DO 守卫 ADD CONSTRAINT
--          + CREATE INDEX IF NOT EXISTS + 条件 UPDATE。

-- ===== sync_target_mapping：tenant/kb 维度 + 四类内容开关 + 确认态 =====
ALTER TABLE sync_target_mapping
    ADD COLUMN IF NOT EXISTS tenant_id         BIGINT      NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS knowledge_base_id VARCHAR(36) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS sync_confirmed    BOOLEAN     NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS content_sections  JSONB       NOT NULL DEFAULT
        '{"body":true,"summary":true,"faq":true,"attachment":true}'::jsonb;

-- 唯一键改为 (tenant_id, knowledge_base_id, source_type)；保留旧 mapping_id 唯一约束。
-- 旧 uq_sync_target_mapping_target (source_type, space_id, parent_entry_id) 会阻止
-- 多个 KB 共用同一 space/parent，故本切片替换之。
ALTER TABLE sync_target_mapping
    DROP CONSTRAINT IF EXISTS uq_sync_target_mapping_target;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'uq_sync_target_mapping_kb'
          AND conrelid = 'sync_target_mapping'::regclass
    ) THEN
        ALTER TABLE sync_target_mapping
            ADD CONSTRAINT uq_sync_target_mapping_kb
                UNIQUE (tenant_id, knowledge_base_id, source_type);
    END IF;
END $$;

-- 历史固定映射兼容回填：仅限 fake/fixed 旧联调，不代表真实 KB 授权；真实 KB 默认 FALSE。
UPDATE sync_target_mapping
   SET sync_confirmed = TRUE,
       updated_at = CURRENT_TIMESTAMP
 WHERE mapping_id IN ('kb_document_fixed', 'message_artifact_fixed')
   AND sync_confirmed = FALSE;

-- ===== sync_state：v2 细分字段；page_key 留空，待 Go 层回填 =====
ALTER TABLE sync_state
    ADD COLUMN IF NOT EXISTS tenant_id         BIGINT       NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS knowledge_base_id VARCHAR(36)  NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS content_revision  BIGINT       NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS page_key          VARCHAR(128) NOT NULL DEFAULT ''::varchar,
    ADD COLUMN IF NOT EXISTS section_hashes    JSONB        NOT NULL DEFAULT '{}'::jsonb;

-- payload_version 口径升级：v1（历史存量，不自动覆盖）与 v2（四类合成）。
-- 000155 未建该 CHECK，此处新增；DO 守卫保证重复执行不报错。
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'ck_sync_state_payload_version'
          AND conrelid = 'sync_state'::regclass
    ) THEN
        ALTER TABLE sync_state
            ADD CONSTRAINT ck_sync_state_payload_version
                CHECK (payload_version IN ('v1', 'v2'));
    END IF;
END $$;

-- page_key 唯一：仅对非空且未删除行生效；存量行 page_key='' 可多行共存。
CREATE UNIQUE INDEX IF NOT EXISTS uq_sync_state_page_key
    ON sync_state (page_key)
    WHERE page_key <> '' AND deleted_at IS NULL;

-- tenant/kb 维度查询索引：按库列表、巡检与补偿扫描。
CREATE INDEX IF NOT EXISTS idx_sync_state_tenant_kb
    ON sync_state (tenant_id, knowledge_base_id, source_type, source_id)
    WHERE deleted_at IS NULL;
