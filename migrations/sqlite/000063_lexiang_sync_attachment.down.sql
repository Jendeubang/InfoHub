-- 回滚迁移：000063_lexiang_sync_attachment (SQLite / Lite)
-- 只删除本切片新建表与索引；不影响 sync_target_mapping / sync_state / sync_job / audit_logs。

DROP INDEX IF EXISTS idx_sync_attachment_audit;
DROP INDEX IF EXISTS idx_sync_attachment_source;
DROP INDEX IF EXISTS idx_sync_attachment_page;
DROP INDEX IF EXISTS idx_sync_attachment_state_retry;
DROP INDEX IF EXISTS uq_sync_attachment_target_file;

DROP TABLE IF EXISTS sync_attachment;
