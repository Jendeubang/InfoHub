-- 迁移 000145 回滚：删除上传 DLQ 表。
DROP TABLE IF EXISTS upload_dlq;
