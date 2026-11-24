-- 迁移 000144 回滚：删除文档生命周期表。
-- 安全：只含扩展元数据，上游 knowledges 表不受影响。
DROP TABLE IF EXISTS doc_lifecycle;
