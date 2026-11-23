-- Migration: 000139_wecom_user
-- Description: WeCom user mirror for identity binding and deactivation (SPEC-ID-02/03)
DO $$ BEGIN RAISE NOTICE '[Migration 000139] Creating wecom_user'; END $$;

CREATE TABLE IF NOT EXISTS wecom_user (
    id           VARCHAR(36) PRIMARY KEY DEFAULT uuid_generate_v4(),
    userid       VARCHAR(128) NOT NULL UNIQUE,
    name         VARCHAR(255) NOT NULL DEFAULT '',
    status       VARCHAR(20) NOT NULL DEFAULT 'active',
    mobile_hash  VARCHAR(128) NOT NULL DEFAULT '',
    synced_at    TIMESTAMP WITH TIME ZONE,
    created_at   TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at   TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at   TIMESTAMP WITH TIME ZONE
);

CREATE INDEX IF NOT EXISTS idx_wecom_user_status ON wecom_user(status);
CREATE INDEX IF NOT EXISTS idx_wecom_user_deleted ON wecom_user(deleted_at) WHERE deleted_at IS NOT NULL;

COMMENT ON TABLE wecom_user IS 'WeCom member mirror (SPEC-ID-02); userid is the WeCom userid, not local UUID';
COMMENT ON COLUMN wecom_user.userid IS 'WeCom userid; one-to-one bound to local user (SPEC-ID-03)';
COMMENT ON COLUMN wecom_user.status IS 'active / disabled; disabled users lose all access within 1h (AC-04)';
COMMENT ON COLUMN wecom_user.mobile_hash IS 'SHA-256 of mobile for conflict resolution; plaintext never stored (ERR-20)';
