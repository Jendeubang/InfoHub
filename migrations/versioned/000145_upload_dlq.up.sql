-- Migration: 000145_upload_dlq
-- Description: Upload admission dead-letter queue for parse failures (SPEC-DG-05, ERR-10/12, T-27)
DO $$ BEGIN RAISE NOTICE '[Migration 000145] Creating upload DLQ'; END $$;

CREATE TABLE IF NOT EXISTS upload_dlq (
    id              VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    tenant_id       BIGINT NOT NULL,
    knowledge_base_id VARCHAR(36) NOT NULL DEFAULT '',
    file_name       VARCHAR(512) NOT NULL,
    file_hash       VARCHAR(128) NOT NULL DEFAULT '',
    file_size       BIGINT NOT NULL DEFAULT 0,
    failure_type    VARCHAR(32) NOT NULL,
    error_message   TEXT NOT NULL DEFAULT '',
    uploader_id     VARCHAR(36) NOT NULL DEFAULT '',
    status          VARCHAR(20) NOT NULL DEFAULT 'pending',
    retry_count     INTEGER NOT NULL DEFAULT 0,
    resolved_at     TIMESTAMP WITH TIME ZONE,
    created_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT chk_dlq_failure_type CHECK (failure_type IN ('encrypted','corrupt','too_large','duplicate','parse_error','other')),
    CONSTRAINT chk_dlq_status CHECK (status IN ('pending','notified','resolved','discarded'))
);

CREATE INDEX IF NOT EXISTS idx_upload_dlq_tenant ON upload_dlq(tenant_id, status);
CREATE INDEX IF NOT EXISTS idx_upload_dlq_kb ON upload_dlq(knowledge_base_id);
CREATE INDEX IF NOT EXISTS idx_upload_dlq_hash ON upload_dlq(file_hash);

COMMENT ON TABLE upload_dlq IS 'Dead-letter queue for uploads that failed admission or parsing (SPEC-DG-05/ERR-10)';
COMMENT ON COLUMN upload_dlq.failure_type IS 'encrypted/corrupt/too_large/duplicate/parse_error/other';
