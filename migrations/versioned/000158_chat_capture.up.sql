CREATE TABLE IF NOT EXISTS chat_capture_candidates (
  id VARCHAR(36) PRIMARY KEY,
  tenant_id BIGINT NOT NULL,
  group_id VARCHAR(128) NOT NULL,
  msgid VARCHAR(128) NOT NULL,
  sender VARCHAR(128),
  message_type VARCHAR(16),
  text TEXT,
  asr_text TEXT,
  status VARCHAR(16) NOT NULL,
  blocked BOOLEAN NOT NULL DEFAULT FALSE,
  reason TEXT,
  reviewer VARCHAR(128),
  target_kb_id VARCHAR(36),
  created_at TIMESTAMPTZ NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL,
  CONSTRAINT uq_chat_capture_msg UNIQUE (tenant_id, group_id, msgid)
);
CREATE INDEX IF NOT EXISTS idx_chat_capture_status ON chat_capture_candidates (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_chat_capture_group ON chat_capture_candidates (tenant_id, group_id);

CREATE TABLE IF NOT EXISTS chat_capture_cursors (
  tenant_id BIGINT NOT NULL,
  group_id VARCHAR(128) NOT NULL,
  last_seq BIGINT NOT NULL DEFAULT 0,
  updated_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (tenant_id, group_id)
);
