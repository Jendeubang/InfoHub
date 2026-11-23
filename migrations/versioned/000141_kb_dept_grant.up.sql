-- Migration: 000141_kb_dept_grant
-- Description: Department-to-knowledge-base authorization with child-department inheritance (SPEC-AU-02)
DO $$ BEGIN RAISE NOTICE '[Migration 000141] Creating kb_dept_grant'; END $$;

CREATE TABLE IF NOT EXISTS kb_dept_grant (
    id                VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    kb_id             VARCHAR(36) NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    dept_id           BIGINT NOT NULL REFERENCES wecom_department(dept_id) ON DELETE CASCADE,
    include_children  BOOLEAN NOT NULL DEFAULT FALSE,
    granted_by        VARCHAR(36) NOT NULL DEFAULT '',
    created_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at        TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (kb_id, dept_id)
);

CREATE INDEX IF NOT EXISTS idx_kb_dept_grant_dept ON kb_dept_grant(dept_id);
CREATE INDEX IF NOT EXISTS idx_kb_dept_grant_kb ON kb_dept_grant(kb_id);

COMMENT ON TABLE kb_dept_grant IS 'Department KB grants (SPEC-AU-02); layered on top of workspace RBAC, not replacing it';
COMMENT ON COLUMN kb_dept_grant.include_children IS 'When true, grant covers all descendant departments (含子部门)';
COMMENT ON COLUMN kb_dept_grant.granted_by IS 'User ID who created the grant, for audit (SPEC-AU-05)';
