ALTER TABLE chat_capture_candidates DROP COLUMN IF EXISTS sensitivity_level;
ALTER TABLE chat_capture_candidates DROP COLUMN IF EXISTS record_kind;
DROP TABLE IF EXISTS chat_capture_group_config;
