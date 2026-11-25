-- 回滚迁移：000147_wecom_user_managed_by_sync
ALTER TABLE wecom_user DROP COLUMN IF EXISTS managed_by_sync;
