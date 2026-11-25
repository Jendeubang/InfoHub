-- 迁移：000147_wecom_user_managed_by_sync
-- 说明：区分企微通讯录托管成员与本地手工创建的影子账号。
-- 背景：MarkStale 会把“本次同步未出现”的 active 成员置为 disabled（AC-04），
-- 但本地手工创建的 admin-jendeubang 不存在于企微通讯录，导致每小时被误禁用，
-- Web/API 问答随后全部被 guard 拒答。
DO $$ BEGIN RAISE NOTICE '[Migration 000147] Add managed_by_sync to wecom_user'; END $$;

ALTER TABLE wecom_user
    ADD COLUMN IF NOT EXISTS managed_by_sync BOOLEAN NOT NULL DEFAULT TRUE;

-- 已存在的本地手工管理员账号不交给通讯录托管。
UPDATE wecom_user
SET managed_by_sync = FALSE,
    updated_at = NOW()
WHERE userid = 'admin-jendeubang';

COMMENT ON COLUMN wecom_user.managed_by_sync IS
    'false = manually created local account, excluded from WeCom directory stale-user disable logic (AC-04)';
