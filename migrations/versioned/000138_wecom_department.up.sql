-- 迁移：000138_wecom_department
-- 说明：企微部门树镜像，用于部门级知识库可见性（SPEC-ID-02，CL-05）
-- 注意：CL-05 已确认上游 "organizations" 是跨租户协作机制，
--       并非部门树，因此这些表与上游实现刻意保持独立。
DO $$ BEGIN RAISE NOTICE '[Migration 000138] Creating wecom_department'; END $$;

CREATE TABLE IF NOT EXISTS wecom_department (
    id          VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    dept_id     BIGINT NOT NULL UNIQUE,
    name        VARCHAR(255) NOT NULL,
    parent_id   BIGINT NOT NULL DEFAULT 0,
    sort        BIGINT NOT NULL DEFAULT 0,
    synced_at   TIMESTAMP WITH TIME ZONE,
    created_at  TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at  TIMESTAMP WITH TIME ZONE
);

CREATE INDEX IF NOT EXISTS idx_wecom_dept_parent ON wecom_department(parent_id);
CREATE INDEX IF NOT EXISTS idx_wecom_dept_deleted ON wecom_department(deleted_at) WHERE deleted_at IS NOT NULL;

COMMENT ON TABLE wecom_department IS 'WeCom department tree mirror (SPEC-ID-02); root has parent_id=0';
COMMENT ON COLUMN wecom_department.dept_id IS 'Department ID from WeCom Contacts API';
COMMENT ON COLUMN wecom_department.parent_id IS 'Parent department ID from WeCom; 0 means root';
COMMENT ON COLUMN wecom_department.synced_at IS 'Last incremental sync timestamp';
