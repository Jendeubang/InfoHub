-- 回滚迁移：000157_lexiang_sync_attachment (PostgreSQL)
-- 只删除本切片新建表与索引；不影响 sync_target_mapping / sync_state / sync_job / audit_logs。
-- 生产回滚优先切 writer/source=fake 并逐库 sync_confirmed=false，本 down 用于开发/测试重建。

DROP INDEX IF EXISTS idx_sync_attachment_audit;
DROP INDEX IF EXISTS idx_sync_attachment_source;
DROP INDEX IF EXISTS idx_sync_attachment_page;
DROP INDEX IF EXISTS idx_sync_attachment_state_retry;
DROP INDEX IF EXISTS uq_sync_attachment_target_file;

DROP TABLE IF EXISTS sync_attachment;
