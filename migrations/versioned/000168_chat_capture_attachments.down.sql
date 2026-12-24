-- 000168_chat_capture_attachments.down.sql

DROP INDEX IF EXISTS idx_cc_saved_att_kb_hash;
DROP INDEX IF EXISTS idx_cc_saved_att_msg;
DROP TABLE IF EXISTS chat_capture_saved_attachments;

ALTER TABLE chat_capture_group_config DROP COLUMN IF EXISTS min_image_bytes;
ALTER TABLE chat_capture_group_config DROP COLUMN IF EXISTS auto_save_files;
ALTER TABLE chat_capture_group_config DROP COLUMN IF EXISTS auto_save_images;
