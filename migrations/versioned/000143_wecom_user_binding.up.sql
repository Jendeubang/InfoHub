-- 迁移：000143_wecom_user_binding
-- 说明：把企微用户绑定到 WeKnora 本地账号（SPEC-ID-03，T-10）
DO $$ BEGIN RAISE NOTICE '[Migration 000143] Adding WeCom user binding columns'; END $$;

-- local_user_id：绑定到该企微身份的 WeKnora users.id。
-- NULL 表示尚未绑定（首次 IM 消息时自动绑定）。
ALTER TABLE wecom_user ADD COLUMN IF NOT EXISTS local_user_id VARCHAR(36);
ALTER TABLE wecom_user ADD COLUMN IF NOT EXISTS bound_at TIMESTAMP WITH TIME ZONE;

-- 一个本地账号最多映射到一个企微身份。
CREATE UNIQUE INDEX IF NOT EXISTS idx_wecom_user_local_user
    ON wecom_user(local_user_id) WHERE local_user_id IS NOT NULL AND deleted_at IS NULL;

COMMENT ON COLUMN wecom_user.local_user_id IS 'Bound WeKnora users.id (SPEC-ID-03); NULL until first IM message auto-binds';
COMMENT ON COLUMN wecom_user.bound_at IS 'Timestamp when auto-binding completed';
