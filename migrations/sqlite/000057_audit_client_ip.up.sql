-- ADR-012: IP address as a first-class audit field (SQLite mirror).

ALTER TABLE audit_logs ADD COLUMN client_ip TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_audit_logs_client_ip ON audit_logs (client_ip);
