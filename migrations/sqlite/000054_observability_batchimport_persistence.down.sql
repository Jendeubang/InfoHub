-- 回滚迁移：000054_observability_batchimport_persistence (SQLite)
DROP TABLE IF EXISTS batch_import_entries;
DROP TABLE IF EXISTS batch_import_tasks;
DROP TABLE IF EXISTS observability_traces;
