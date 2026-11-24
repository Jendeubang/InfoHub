-- Migration: 000146_kb_whitelist_entry
-- Description: Whitelist entries for SPEC-AU-01 (whitelist visibility level)
-- Additive: independent table; kb_visibility.level='whitelist' activates it.
DO $$ BEGIN RAISE NOTICE '[Migration 000146] Creating kb_whitelist_entry'; END $$;

CREATE TABLE IF NOT EXISTS kb_whitelist_entry (
    id          VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    kb_id       VARCHAR(36) NOT NULL REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    subject_type VARCHAR(16) NOT NULL,
    subject_id  VARCHAR(64) NOT NULL,
    granted_by  VARCHAR(36) NOT NULL DEFAULT '',
    created_at  TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_whitelist_subject CHECK (subject_type IN ('user','dept')),
    UNIQUE (kb_id, subject_type, subject_id)
);

CREATE INDEX IF NOT EXISTS idx_whitelist_kb ON kb_whitelist_entry(kb_id);
CREATE INDEX IF NOT EXISTS idx_whitelist_subject ON kb_whitelist_entry(subject_type, subject_id);

COMMENT ON TABLE kb_whitelist_entry IS 'Whitelist subjects for KB visibility=whitelist (SPEC-AU-01)';
COMMENT ON COLUMN kb_whitelist_entry.subject_type IS 'user = local WeKnora user id; dept = WeCom dept id (includes descendants)';
