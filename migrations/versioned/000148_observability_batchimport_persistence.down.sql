-- 回滚迁移：000148_observability_batchimport_persistence
DROP TABLE IF EXISTS batch_import_entries;
DROP TABLE IF EXISTS batch_import_tasks;
DROP TABLE IF EXISTS observability_traces;
