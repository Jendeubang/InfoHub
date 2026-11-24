-- 迁移 000143 回滚：移除企微用户绑定字段。
-- 安全：只删除映射关系，本地账号不受影响。
DROP INDEX IF EXISTS idx_wecom_user_local_user;
ALTER TABLE wecom_user DROP COLUMN IF EXISTS bound_at;
ALTER TABLE wecom_user DROP COLUMN IF EXISTS local_user_id;
