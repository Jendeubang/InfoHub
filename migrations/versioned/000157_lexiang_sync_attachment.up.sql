-- 迁移：000157_lexiang_sync_attachment (PostgreSQL)
-- WeKnora → 乐享多知识库自动同步 M0：新增附件级同步表 sync_attachment。
-- 权威口径：多库终裁；四类内容 body/summary/faq/attachment 全 Must，附件为独立行。
-- 死信复用 state='dead'，不建独立死信表；result 不含 skipped
-- （格式/大小白名单拒绝记 state='skipped' + result=''），decision=allow/deny。
-- 审计仍复用 audit_logs.details（JSONB 容器扩键不改 DDL），last_audit_id 仅存引用。
-- page_key 由 Go 层统一 sha256(tenant_id|kb_id|source_type|source_id) 计算，SQL 不回填。
-- up 幂等：CREATE TABLE/INDEX IF NOT EXISTS。

CREATE TABLE IF NOT EXISTS sync_attachment (
    id                    BIGSERIAL    PRIMARY KEY,
    tenant_id             BIGINT       NOT NULL DEFAULT 0,
    knowledge_base_id     VARCHAR(36)  NOT NULL DEFAULT '',
    source_type           VARCHAR(32)  NOT NULL,
    source_id             VARCHAR(64)  NOT NULL,
    attachment_id         VARCHAR(128) NOT NULL,          -- 源端附件 ID（可含复合键）
    position              INTEGER      NOT NULL DEFAULT 0, -- 附件在正文中的序号
    mapping_id            VARCHAR(64)  NOT NULL DEFAULT '',
    page_key              VARCHAR(128) NOT NULL DEFAULT '',
    target_entry_id       VARCHAR(64)  NOT NULL DEFAULT '',
    target_file_id        VARCHAR(64)  NOT NULL DEFAULT '',
    file_name             VARCHAR(255) NOT NULL DEFAULT '',
    file_type             VARCHAR(64)  NOT NULL DEFAULT '',
    file_size             BIGINT       NOT NULL DEFAULT 0, -- 字节
    file_hash             VARCHAR(64)  NOT NULL DEFAULT '', -- 源文件 SHA-256
    target_hash           VARCHAR(64)  NOT NULL DEFAULT '', -- 回读乐享文件 SHA-256
    source_version        VARCHAR(64)  NOT NULL DEFAULT '',
    state                 VARCHAR(16)  NOT NULL DEFAULT 'pending',
    trigger               VARCHAR(16)  NOT NULL DEFAULT 'event',
    conflict_policy       VARCHAR(16)  NOT NULL DEFAULT 'overwrite',
    result                VARCHAR(16)  NOT NULL DEFAULT '',  -- ''/success/blocked/denied/failed
    decision              VARCHAR(16)  NOT NULL DEFAULT '',  -- ''/allow/deny
    last_audit_id         BIGINT,
    last_error            TEXT         NOT NULL DEFAULT '',  -- 脱敏，不含密钥/正文
    retry_count           INTEGER      NOT NULL DEFAULT 0,
    attempt_count         INTEGER      NOT NULL DEFAULT 0,
    retry_at              TIMESTAMPTZ,
    last_sync_at          TIMESTAMPTZ,
    last_checked_at       TIMESTAMPTZ,
    row_version           BIGINT       NOT NULL DEFAULT 0,   -- 乐观锁
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    finished_at           TIMESTAMPTZ,
    deleted_at            TIMESTAMPTZ,
    CONSTRAINT uq_sync_attachment_source UNIQUE (tenant_id, source_type, source_id, attachment_id),
    CONSTRAINT ck_sync_attachment_state CHECK (state IN ('pending','syncing','synced','failed','skipped','blocked','denied','dead')),
    CONSTRAINT ck_sync_attachment_result CHECK (result IN ('','success','blocked','denied','failed')),
    CONSTRAINT ck_sync_attachment_decision CHECK (decision IN ('','allow','deny'))
);

-- target_file_id 非空时唯一（乐享侧文件幂等）；软删行不参与。
CREATE UNIQUE INDEX IF NOT EXISTS uq_sync_attachment_target_file
    ON sync_attachment (target_file_id)
    WHERE target_file_id <> '' AND deleted_at IS NULL;

-- 失败/退避重试扫描
CREATE INDEX IF NOT EXISTS idx_sync_attachment_state_retry
    ON sync_attachment (state, retry_at) WHERE deleted_at IS NULL;
-- page_key 关联主状态行（与 sync_state.page_key 同源，Go 层计算）
CREATE INDEX IF NOT EXISTS idx_sync_attachment_page
    ON sync_attachment (page_key) WHERE page_key <> '' AND deleted_at IS NULL;
-- 按源对象列附件
CREATE INDEX IF NOT EXISTS idx_sync_attachment_source
    ON sync_attachment (tenant_id, source_type, source_id) WHERE deleted_at IS NULL;
-- 审计反向关联取数
CREATE INDEX IF NOT EXISTS idx_sync_attachment_audit
    ON sync_attachment (last_audit_id) WHERE last_audit_id IS NOT NULL;
