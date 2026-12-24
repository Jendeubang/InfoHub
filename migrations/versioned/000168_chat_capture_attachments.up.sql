-- 000168_chat_capture_attachments.up.sql
-- 群聊图片/文件自动沉淀开关与幂等去重表（方案 A + 方案 B）

ALTER TABLE chat_capture_group_config
    ADD COLUMN IF NOT EXISTS auto_save_images BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE chat_capture_group_config
    ADD COLUMN IF NOT EXISTS auto_save_files BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE chat_capture_group_config
    ADD COLUMN IF NOT EXISTS min_image_bytes INT NOT NULL DEFAULT 15360;

CREATE TABLE IF NOT EXISTS chat_capture_saved_attachments (
    id              VARCHAR(36) PRIMARY KEY,
    tenant_id       BIGINT NOT NULL,
    chat_id         VARCHAR(128) NOT NULL,
    msgid           VARCHAR(128) NOT NULL,
    media_kind      VARCHAR(16) NOT NULL DEFAULT 'image', -- image | file
    file_name       VARCHAR(255) NOT NULL DEFAULT '',
    content_sha256  VARCHAR(64) NOT NULL DEFAULT '',
    size_bytes      BIGINT NOT NULL DEFAULT 0,
    target_kb_id    VARCHAR(64) NOT NULL,
    folder_path     VARCHAR(255) NOT NULL DEFAULT '',
    knowledge_id    VARCHAR(64) NOT NULL DEFAULT '',
    saved_by        VARCHAR(128) NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_cc_saved_att_msg
    ON chat_capture_saved_attachments (tenant_id, chat_id, msgid, file_name);

CREATE INDEX IF NOT EXISTS idx_cc_saved_att_kb_hash
    ON chat_capture_saved_attachments (tenant_id, target_kb_id, content_sha256);
