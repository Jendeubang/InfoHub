-- ADR-012 / T-37: explicit user lifecycle status and system auditor flag.
-- IsActive remains as a compatibility projection for existing callers.

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS status VARCHAR(20) NOT NULL DEFAULT 'active',
    ADD COLUMN IF NOT EXISTS is_system_auditor BOOLEAN NOT NULL DEFAULT false;

UPDATE users SET status = CASE WHEN is_active THEN 'active' ELSE 'disabled' END
WHERE status IS NULL OR status = '';

CREATE INDEX IF NOT EXISTS idx_users_status ON users (status);
CREATE INDEX IF NOT EXISTS idx_users_system_auditor ON users (is_system_auditor) WHERE is_system_auditor;
