-- 回滚迁移：000061_lexiang_sync (SQLite / Lite)
-- 只删除本切片三张表；不改动审计表（WAL 表达式索引不属于本切片，未在本迁移创建）。
-- 生产环境优先走功能开关禁用同步模块，本 down 仅用于开发/测试环境重建。

DROP INDEX IF EXISTS idx_sync_job_mapping_created;
DROP INDEX IF EXISTS idx_sync_job_audit;
DROP INDEX IF EXISTS idx_sync_job_state_created;
DROP INDEX IF EXISTS idx_sync_job_source_created;
DROP INDEX IF EXISTS idx_sync_state_last_audit;
DROP INDEX IF EXISTS idx_sync_state_mapping;
DROP INDEX IF EXISTS idx_sync_state_target_entry;
DROP INDEX IF EXISTS idx_sync_state_checked;
DROP INDEX IF EXISTS idx_sync_state_state_retry;
DROP INDEX IF EXISTS idx_sync_state_dedup;
DROP INDEX IF EXISTS idx_sync_target_mapping_type_enabled;

DROP TABLE IF EXISTS sync_job;
DROP TABLE IF EXISTS sync_state;
DROP TABLE IF EXISTS sync_target_mapping;
