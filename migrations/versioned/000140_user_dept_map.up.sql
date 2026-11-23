-- Migration: 000140_user_dept_map
-- Description: User-to-department relation (many-to-many, one user may belong to several depts, SPEC-ID-03)
DO $$ BEGIN RAISE NOTICE '[Migration 000140] Creating user_dept_map'; END $$;

CREATE TABLE IF NOT EXISTS user_dept_map (
    id          VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id     VARCHAR(36) NOT NULL REFERENCES wecom_user(id) ON DELETE CASCADE,
    dept_id     BIGINT NOT NULL REFERENCES wecom_department(dept_id) ON DELETE CASCADE,
    is_primary  BOOLEAN NOT NULL DEFAULT FALSE,
    created_at  TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (user_id, dept_id)
);

CREATE INDEX IF NOT EXISTS idx_user_dept_map_dept ON user_dept_map(dept_id);
CREATE INDEX IF NOT EXISTS idx_user_dept_map_user ON user_dept_map(user_id);

COMMENT ON TABLE user_dept_map IS 'User-department relation; permissions are the UNION of all departments (SPEC-ID-03)';
COMMENT ON COLUMN user_dept_map.is_primary IS 'Primary department for display; does NOT restrict permission scope';
