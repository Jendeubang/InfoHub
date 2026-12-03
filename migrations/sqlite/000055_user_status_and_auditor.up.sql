-- ADR-012 / T-37: user lifecycle status + system auditor flag (SQLite mirror).

ALTER TABLE users ADD COLUMN status TEXT NOT NULL DEFAULT 'active';
ALTER TABLE users ADD COLUMN is_system_auditor INTEGER NOT NULL DEFAULT 0;

UPDATE users SET status = CASE WHEN is_active = 1 THEN 'active' ELSE 'disabled' END
WHERE status IS NULL OR status = '';

CREATE INDEX IF NOT EXISTS idx_users_status ON users (status);
CREATE INDEX IF NOT EXISTS idx_users_system_auditor ON users (is_system_auditor);
