-- ADR-012 / T-38: immutable chat/audit snapshot fields.
-- No UPDATE/DELETE of existing rows: these are additive columns only.

ALTER TABLE audit_logs
    ADD COLUMN IF NOT EXISTS session_id VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS request_id VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS actor_snapshot JSONB NOT NULL DEFAULT '{}'::JSONB;

CREATE INDEX IF NOT EXISTS idx_audit_logs_session ON audit_logs (session_id) WHERE session_id <> '';
CREATE INDEX IF NOT EXISTS idx_audit_logs_request ON audit_logs (request_id) WHERE request_id <> '';
