-- Migration 000138 down: drop the WeCom department mirror table.
-- Safe in dev: this table only holds synced directory data, no user content.
DROP TABLE IF EXISTS wecom_department;
