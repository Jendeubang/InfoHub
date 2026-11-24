-- Migration: 000144_doc_lifecycle
-- Description: Document lifecycle state machine for controlled quality docs (SPEC-DG-01/§6.1, T-23)
-- Additive: independent table keyed by knowledge_id; upstream knowledges table untouched.
DO $$ BEGIN RAISE NOTICE '[Migration 000144] Creating doc_lifecycle'; END $$;

CREATE TABLE IF NOT EXISTS doc_lifecycle (
    id              VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    knowledge_id    VARCHAR(36) NOT NULL UNIQUE REFERENCES knowledges(id) ON DELETE CASCADE,
    knowledge_base_id VARCHAR(36) NOT NULL,
    tenant_id       BIGINT NOT NULL,
    doc_no          VARCHAR(100) NOT NULL,
    doc_version     VARCHAR(32) NOT NULL,
    status          VARCHAR(20) NOT NULL DEFAULT 'draft',
    owner_dept_id   BIGINT,
    effective_from  DATE,
    effective_to    DATE,
    supersedes_id   VARCHAR(36),
    reviewed_by     VARCHAR(36),
    reviewed_at     TIMESTAMP WITH TIME ZONE,
    reject_reason   TEXT,
    deactivate_reason TEXT,
    published_at    TIMESTAMP WITH TIME ZONE,
    created_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_doc_lifecycle_status CHECK (status IN ('draft','in_review','published','superseded','expired','archived')),
    CONSTRAINT chk_doc_lifecycle_dates CHECK (effective_to IS NULL OR effective_from IS NULL OR effective_to >= effective_from)
);

CREATE INDEX IF NOT EXISTS idx_doc_lifecycle_doc_no ON doc_lifecycle(tenant_id, doc_no);
CREATE INDEX IF NOT EXISTS idx_doc_lifecycle_status ON doc_lifecycle(status);
CREATE INDEX IF NOT EXISTS idx_doc_lifecycle_kb ON doc_lifecycle(knowledge_base_id);
CREATE INDEX IF NOT EXISTS idx_doc_lifecycle_expiry ON doc_lifecycle(effective_to) WHERE status='published';
-- Enforce one published version per doc_no (SPEC-DG-02) at DB level.
CREATE UNIQUE INDEX IF NOT EXISTS idx_doc_lifecycle_one_published
    ON doc_lifecycle(tenant_id, doc_no) WHERE status='published';

COMMENT ON TABLE doc_lifecycle IS 'Document lifecycle state machine (SPEC-DG-01); only published+in-validity rows are retrievable';
COMMENT ON COLUMN doc_lifecycle.status IS 'draft/in_review/published/superseded/expired/archived (§6.1)';
COMMENT ON COLUMN doc_lifecycle.supersedes_id IS 'Knowledge id of the older version this one replaced';
COMMENT ON COLUMN doc_lifecycle.doc_no IS 'Controlled document number, parsed from filename if not set';
