-- 000160_hybrid_sensitivity.up.sql
-- 精简混合部署敏感级别与路由配置表（Stage 2）：
-- 敏感级别（PUBLIC/INTERNAL/SENSITIVE/RESTRICTED，决定“数据去哪算”）
-- 与可见性（public/dept/whitelist，决定“谁能看”）严格正交。

CREATE TABLE IF NOT EXISTS dept_sensitivity (
    dept_id    BIGINT PRIMARY KEY,
    level      VARCHAR(16) NOT NULL DEFAULT 'INTERNAL',
    updated_by VARCHAR(64) NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_dept_sensitivity_level CHECK (level IN ('PUBLIC', 'INTERNAL', 'SENSITIVE', 'RESTRICTED'))
);

CREATE TABLE IF NOT EXISTS kb_sensitivity (
    kb_id      VARCHAR(64) PRIMARY KEY,
    level      VARCHAR(16) NOT NULL DEFAULT 'RESTRICTED',
    updated_by VARCHAR(64) NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_kb_sensitivity_level CHECK (level IN ('PUBLIC', 'INTERNAL', 'SENSITIVE', 'RESTRICTED'))
);

ALTER TABLE doc_lifecycle
    ADD COLUMN IF NOT EXISTS sensitivity_level VARCHAR(16);

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_doc_lifecycle_sensitivity_level'
    ) THEN
        ALTER TABLE doc_lifecycle
            ADD CONSTRAINT chk_doc_lifecycle_sensitivity_level
            CHECK (sensitivity_level IS NULL OR sensitivity_level IN ('PUBLIC', 'INTERNAL', 'SENSITIVE', 'RESTRICTED'));
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS hybrid_routing_config (
    id                      INT PRIMARY KEY CHECK (id = 1),
    cloud_enabled           BOOLEAN NOT NULL DEFAULT FALSE,
    cloud_allowed_max_level VARCHAR(16) NOT NULL DEFAULT 'INTERNAL',
    local_chat_model_id     VARCHAR(64) NOT NULL DEFAULT '',
    local_rerank_model_id   VARCHAR(64) NOT NULL DEFAULT '',
    local_vlm_model_id      VARCHAR(64) NOT NULL DEFAULT '',
    local_asr_model_id      VARCHAR(64) NOT NULL DEFAULT '',
    cloud_whitelist_domains TEXT NOT NULL DEFAULT '',
    updated_by              VARCHAR(64) NOT NULL DEFAULT '',
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_hybrid_cloud_max_level CHECK (cloud_allowed_max_level IN ('PUBLIC', 'INTERNAL'))
);

INSERT INTO hybrid_routing_config (id, cloud_enabled, cloud_allowed_max_level)
VALUES (1, FALSE, 'INTERNAL')
ON CONFLICT (id) DO NOTHING;
