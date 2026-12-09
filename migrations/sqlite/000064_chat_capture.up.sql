CREATE TABLE IF NOT EXISTS chat_capture_candidates (
  id TEXT PRIMARY KEY,
  tenant_id INTEGER NOT NULL,
  group_id TEXT NOT NULL,
  msgid TEXT NOT NULL,
  sender TEXT,
  message_type TEXT,
  text TEXT,
  asr_text TEXT,
  status TEXT NOT NULL,
  blocked INTEGER NOT NULL DEFAULT 0,
  reason TEXT,
  reviewer TEXT,
  target_kb_id TEXT,
  created_at DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  UNIQUE (tenant_id, group_id, msgid)
);
CREATE INDEX IF NOT EXISTS idx_chat_capture_status ON chat_capture_candidates (tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_chat_capture_group ON chat_capture_candidates (tenant_id, group_id);

CREATE TABLE IF NOT EXISTS chat_capture_cursors (
  tenant_id INTEGER NOT NULL,
  group_id TEXT NOT NULL,
  last_seq INTEGER NOT NULL DEFAULT 0,
  updated_at DATETIME NOT NULL,
  PRIMARY KEY (tenant_id, group_id)
);
