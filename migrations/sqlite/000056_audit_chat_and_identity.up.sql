-- ADR-012 / T-38: audit chat/identity snapshot fields (SQLite mirror).

ALTER TABLE audit_logs ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_logs ADD COLUMN request_id TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_logs ADD COLUMN actor_snapshot TEXT NOT NULL DEFAULT '{}';

CREATE INDEX IF NOT EXISTS idx_audit_logs_session ON audit_logs (session_id);
CREATE INDEX IF NOT EXISTS idx_audit_logs_request ON audit_logs (request_id);
