-- Migration: 000143_wecom_user_binding
-- Description: Bind WeCom users to local WeKnora accounts (SPEC-ID-03, T-10)
DO $$ BEGIN RAISE NOTICE '[Migration 000143] Adding WeCom user binding columns'; END $$;

-- local_user_id: the WeKnora users.id bound to this WeCom identity.
-- NULL means not yet bound (auto-binding happens on first IM message).
ALTER TABLE wecom_user ADD COLUMN IF NOT EXISTS local_user_id VARCHAR(36);
ALTER TABLE wecom_user ADD COLUMN IF NOT EXISTS bound_at TIMESTAMP WITH TIME ZONE;

-- One local account maps to at most one WeCom identity.
CREATE UNIQUE INDEX IF NOT EXISTS idx_wecom_user_local_user
    ON wecom_user(local_user_id) WHERE local_user_id IS NOT NULL AND deleted_at IS NULL;

COMMENT ON COLUMN wecom_user.local_user_id IS 'Bound WeKnora users.id (SPEC-ID-03); NULL until first IM message auto-binds';
COMMENT ON COLUMN wecom_user.bound_at IS 'Timestamp when auto-binding completed';
