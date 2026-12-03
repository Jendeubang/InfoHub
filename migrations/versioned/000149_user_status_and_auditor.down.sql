DROP INDEX IF EXISTS idx_users_system_auditor;
DROP INDEX IF EXISTS idx_users_status;
ALTER TABLE users DROP COLUMN IF EXISTS is_system_auditor;
ALTER TABLE users DROP COLUMN IF EXISTS status;
