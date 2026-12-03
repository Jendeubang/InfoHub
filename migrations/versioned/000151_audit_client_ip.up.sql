-- ADR-012: IP address is a first-class audit field, not a details-only hint.

ALTER TABLE audit_logs
    ADD COLUMN IF NOT EXISTS client_ip VARCHAR(64) NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_audit_logs_client_ip ON audit_logs (client_ip) WHERE client_ip <> '';
