-- 回滚迁移：000156_lexiang_sync_kb (PostgreSQL)
-- 只移除本切片新增的列/索引/约束，恢复 000155 的唯一键形状；不删表、不动 audit_logs。
-- 恢复 uq_sync_target_mapping_target 时若存在多 KB 共用同一 (space_id,parent_entry_id)
-- 的行会失败，属预期：生产回滚先逐库 sync_confirmed=false 并清理冲突映射，
-- 本 down 仅用于开发/测试环境重建。

DROP INDEX IF EXISTS idx_sync_state_tenant_kb;
DROP INDEX IF EXISTS uq_sync_state_page_key;

ALTER TABLE sync_state
    DROP CONSTRAINT IF EXISTS ck_sync_state_payload_version;

ALTER TABLE sync_state
    DROP COLUMN IF EXISTS tenant_id,
    DROP COLUMN IF EXISTS knowledge_base_id,
    DROP COLUMN IF EXISTS content_revision,
    DROP COLUMN IF EXISTS page_key,
    DROP COLUMN IF EXISTS section_hashes;

ALTER TABLE sync_target_mapping
    DROP CONSTRAINT IF EXISTS uq_sync_target_mapping_kb;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'uq_sync_target_mapping_target'
          AND conrelid = 'sync_target_mapping'::regclass
    ) THEN
        ALTER TABLE sync_target_mapping
            ADD CONSTRAINT uq_sync_target_mapping_target
                UNIQUE (source_type, space_id, parent_entry_id);
    END IF;
END $$;

ALTER TABLE sync_target_mapping
    DROP COLUMN IF EXISTS tenant_id,
    DROP COLUMN IF EXISTS knowledge_base_id,
    DROP COLUMN IF EXISTS sync_confirmed,
    DROP COLUMN IF EXISTS content_sections;
