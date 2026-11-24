-- 迁移 000138 回滚：删除企微部门镜像表。
-- 开发环境下安全：该表只存同步的通讯录数据，不含用户内容。
DROP TABLE IF EXISTS wecom_department;
