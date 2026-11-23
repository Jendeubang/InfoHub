-- Migration: 000142_kb_visibility
-- Description: Knowledge-base visibility level (public/dept/whitelist), default dept (SPEC-AU-01)
DO $$ BEGIN RAISE NOTICE '[Migration 000142] Creating kb_visibility'; END $$;

CREATE TABLE IF NOT EXISTS kb_visibility (
    id          VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    kb_id       VARCHAR(36) NOT NULL UNIQUE REFERENCES knowledge_bases(id) ON DELETE CASCADE,
    level       VARCHAR(20) NOT NULL DEFAULT 'dept',
    created_at  TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at  TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_kb_visibility_level CHECK (level IN ('public', 'dept', 'whitelist'))
);

CREATE INDEX IF NOT EXISTS idx_kb_visibility_level ON kb_visibility(level);

COMMENT ON TABLE kb_visibility IS 'KB visibility level (SPEC-AU-01); default dept is conservative by design';
COMMENT ON COLUMN kb_visibility.level IS 'public=all / dept=department-only / whitelist=explicit users';
