-- Migration 000143 down: remove WeCom user binding columns.
-- Safe: drops only the mapping; local accounts remain untouched.
DROP INDEX IF EXISTS idx_wecom_user_local_user;
ALTER TABLE wecom_user DROP COLUMN IF EXISTS bound_at;
ALTER TABLE wecom_user DROP COLUMN IF EXISTS local_user_id;
