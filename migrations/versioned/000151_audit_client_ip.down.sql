DROP INDEX IF EXISTS idx_audit_logs_client_ip;
ALTER TABLE audit_logs DROP COLUMN IF EXISTS client_ip;
