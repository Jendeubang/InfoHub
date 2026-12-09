CREATE TABLE IF NOT EXISTS approval_requests (
    id           TEXT PRIMARY KEY,
    tenant_id    INTEGER NOT NULL DEFAULT 0,
    operation    TEXT NOT NULL,
    target_ref   TEXT NOT NULL DEFAULT '',
    reason       TEXT NOT NULL DEFAULT '',
    initiator_id TEXT NOT NULL,
    approver1_id TEXT NOT NULL DEFAULT '',
    approver1_at DATETIME,
    approver2_id TEXT NOT NULL DEFAULT '',
    approver2_at DATETIME,
    status       TEXT NOT NULL DEFAULT 'pending',
    token_jti    TEXT,
    expires_at   DATETIME NOT NULL,
    consumed_at  DATETIME,
    consumed_by  TEXT NOT NULL DEFAULT '',
    created_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_approval_requests_token_jti
    ON approval_requests (token_jti)
    WHERE token_jti IS NOT NULL AND token_jti <> '';

CREATE INDEX IF NOT EXISTS idx_approval_requests_status_expires
    ON approval_requests (status, expires_at DESC);
