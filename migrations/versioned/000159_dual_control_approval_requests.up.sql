-- 000159_dual_control_approval_requests.up.sql
-- 真实双人复核审批工单表（CL-11 / ADR-012）：
-- 取代单人手填审批人 ID 的伪双控，强制两位不同系统管理员分别使用本人登录态确认，
-- 并记录单次消费 token_jti 防止令牌重放。

CREATE TABLE IF NOT EXISTS approval_requests (
    id           VARCHAR(64) PRIMARY KEY,
    tenant_id    BIGINT NOT NULL DEFAULT 0,
    operation    VARCHAR(64) NOT NULL,
    target_ref   VARCHAR(255) NOT NULL DEFAULT '',
    reason       TEXT NOT NULL DEFAULT '',
    initiator_id VARCHAR(64) NOT NULL,
    approver1_id VARCHAR(64) NOT NULL DEFAULT '',
    approver1_at TIMESTAMPTZ,
    approver2_id VARCHAR(64) NOT NULL DEFAULT '',
    approver2_at TIMESTAMPTZ,
    status       VARCHAR(24) NOT NULL DEFAULT 'pending',
    token_jti    VARCHAR(64),
    expires_at   TIMESTAMPTZ NOT NULL,
    consumed_at  TIMESTAMPTZ,
    consumed_by  VARCHAR(64) NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_approval_requests_status CHECK (status IN ('pending', 'approved', 'consumed', 'rejected', 'expired'))
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_approval_requests_token_jti
    ON approval_requests (token_jti)
    WHERE token_jti IS NOT NULL AND token_jti <> '';

CREATE INDEX IF NOT EXISTS idx_approval_requests_status_expires
    ON approval_requests (status, expires_at DESC);

CREATE INDEX IF NOT EXISTS idx_approval_requests_initiator
    ON approval_requests (initiator_id, created_at DESC);
