-- 迁移：000061_lexiang_sync (SQLite / Lite)
-- 对应 PG 000155；WeKnora → 乐享单向同步最小切片：三张表 + 固定目标映射种子。
-- 权威口径：数据模型 v1.3 §6 / 技术设计 §6；state 八态固定顺序
--   pending / syncing / synced / failed / skipped / blocked / denied / dead（禁用 running/success）。
-- 审计复用现有审计表，details 由 Go 写入；本迁移不改动审计表（含其索引）。
-- 方言差异：BOOLEAN→INTEGER(0/1)，TIMESTAMPTZ→DATETIME(UTC)，BIGSERIAL→INTEGER PRIMARY KEY AUTOINCREMENT，
--           BIGINT→INTEGER，ON CONFLICT→INSERT OR IGNORE；未使用 PG-only 语法。
-- up 幂等：CREATE TABLE/INDEX IF NOT EXISTS + INSERT OR IGNORE。

-- ===== sync_target_mapping：固定目标映射 / 白名单（配置型）=====
CREATE TABLE IF NOT EXISTS sync_target_mapping (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    mapping_id      VARCHAR(64)  NOT NULL,
    source_type     VARCHAR(32)  NOT NULL,          -- kb_document / message_artifact
    space_id        VARCHAR(64)  NOT NULL,          -- 固定 space；访问链接参数一律不落库
    parent_entry_id VARCHAR(64)  NOT NULL,          -- 固定父节点
    display_name    VARCHAR(128) NOT NULL DEFAULT '',
    enabled         INTEGER      NOT NULL DEFAULT 1,
    description     TEXT         NOT NULL DEFAULT '',
    row_version     INTEGER      NOT NULL DEFAULT 0,
    created_at      DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at      DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at      DATETIME,
    CONSTRAINT uq_sync_target_mapping_id     UNIQUE (mapping_id),
    CONSTRAINT uq_sync_target_mapping_target UNIQUE (source_type, space_id, parent_entry_id)
);
CREATE INDEX IF NOT EXISTS idx_sync_target_mapping_type_enabled
    ON sync_target_mapping (source_type, enabled) WHERE deleted_at IS NULL;

-- ===== sync_state：source→target 单值映射 + 双 hash + 状态（UQ(source_type, source_id)）=====
CREATE TABLE IF NOT EXISTS sync_state (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    source_type           VARCHAR(32)  NOT NULL,   -- 映射键第 1 维
    source_id             VARCHAR(64)  NOT NULL,   -- 映射键第 2 维
    mapping_id            VARCHAR(64)  NOT NULL,   -- 普通字段，不参与唯一键
    source_version        VARCHAR(64)  NOT NULL DEFAULT '',  -- 十进制 int64 字符串；Go 层单调比较，仅用于去重/并发键
    source_hash           VARCHAR(64)  NOT NULL DEFAULT '',  -- (a) 源规范化载荷 SHA-256
    target_hash           VARCHAR(64)  NOT NULL DEFAULT '',  -- (b) 回读乐享正文 SHA-256
    checksum_algorithm    VARCHAR(16)  NOT NULL DEFAULT 'sha256',
    payload_version       VARCHAR(32)  NOT NULL DEFAULT 'v1',
    target_space_id       VARCHAR(64)  NOT NULL DEFAULT '',
    target_parent_id      VARCHAR(64)  NOT NULL DEFAULT '',
    target_entry_id       VARCHAR(64)  NOT NULL DEFAULT '',
    overwrite_before_hash VARCHAR(64)  NOT NULL DEFAULT '',
    overwrite_after_hash  VARCHAR(64)  NOT NULL DEFAULT '',  -- WAL T2 回填；权威留痕在审计 details
    state                 VARCHAR(16)  NOT NULL DEFAULT 'pending',
    trigger               VARCHAR(16)  NOT NULL DEFAULT 'event',
    conflict_policy       VARCHAR(16)  NOT NULL DEFAULT 'overwrite',
    result                VARCHAR(16)  NOT NULL DEFAULT '',  -- success/blocked/denied/failed，'' = 未决
    decision              VARCHAR(16)  NOT NULL DEFAULT '',  -- 合规判定审计相关列：allow/deny，'' = 未判定
    last_error            TEXT         NOT NULL DEFAULT '',
    last_audit_id         INTEGER,
    retry_count           INTEGER      NOT NULL DEFAULT 0,
    attempt_count         INTEGER      NOT NULL DEFAULT 0,
    retry_at              DATETIME,
    last_sync_at          DATETIME,
    last_checked_at       DATETIME,
    row_version           INTEGER      NOT NULL DEFAULT 0,   -- 乐观锁
    created_at            DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at            DATETIME,
    CONSTRAINT uq_sync_state_source    UNIQUE (source_type, source_id),
    CONSTRAINT ck_sync_state_state     CHECK (state IN ('pending','syncing','synced','failed','skipped','blocked','denied','dead')),
    CONSTRAINT ck_sync_state_result    CHECK (result IN ('','success','blocked','denied','failed')),
    CONSTRAINT ck_sync_state_decision  CHECK (decision IN ('','allow','deny'))
);
-- 去重/并发键：普通（非唯一）索引；版本变化更新同一行，历史版本落 sync_job
CREATE INDEX IF NOT EXISTS idx_sync_state_dedup
    ON sync_state (source_type, source_id, source_version) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_sync_state_state_retry
    ON sync_state (state, retry_at) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_sync_state_checked
    ON sync_state (last_checked_at) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_sync_state_target_entry
    ON sync_state (target_entry_id) WHERE target_entry_id <> '';
CREATE INDEX IF NOT EXISTS idx_sync_state_mapping
    ON sync_state (mapping_id, source_type);
CREATE INDEX IF NOT EXISTS idx_sync_state_last_audit
    ON sync_state (last_audit_id) WHERE last_audit_id IS NOT NULL;

-- ===== sync_job：执行流水 / 幂等键 / 重试与审计关联 =====
CREATE TABLE IF NOT EXISTS sync_job (
    id                    INTEGER PRIMARY KEY AUTOINCREMENT,
    job_id                VARCHAR(64)  NOT NULL,
    source_type           VARCHAR(32)  NOT NULL,
    source_id             VARCHAR(64)  NOT NULL,
    mapping_id            VARCHAR(64)  NOT NULL,
    source_version        VARCHAR(64)  NOT NULL DEFAULT '',
    target_entry_id       VARCHAR(64)  NOT NULL DEFAULT '',
    action                VARCHAR(16)  NOT NULL,   -- create/update/skip/block
    trigger               VARCHAR(16)  NOT NULL DEFAULT 'event',
    conflict_policy       VARCHAR(16)  NOT NULL DEFAULT 'overwrite',
    state                 VARCHAR(16)  NOT NULL DEFAULT 'pending',
    attempt               INTEGER      NOT NULL DEFAULT 1,
    retry_count           INTEGER      NOT NULL DEFAULT 0,
    source_hash           VARCHAR(64)  NOT NULL DEFAULT '',
    target_hash           VARCHAR(64)  NOT NULL DEFAULT '',
    result                VARCHAR(16)  NOT NULL DEFAULT '',  -- 不含 skipped；幂等跳过用 state=skipped 表达
    decision              VARCHAR(16)  NOT NULL DEFAULT '',  -- 审计相关列：allow/deny，'' = 未判定
    audit_id              INTEGER,
    request_id            VARCHAR(64)  NOT NULL DEFAULT '',
    error_code            VARCHAR(32)  NOT NULL DEFAULT '',
    last_error            TEXT         NOT NULL DEFAULT '',
    cost_ms               INTEGER      NOT NULL DEFAULT 0,
    row_version           INTEGER      NOT NULL DEFAULT 0,
    created_at            DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at            DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    finished_at           DATETIME,
    deleted_at            DATETIME,
    CONSTRAINT uq_sync_job_id       UNIQUE (job_id),
    CONSTRAINT ck_sync_job_state    CHECK (state IN ('pending','syncing','synced','failed','skipped','blocked','denied','dead')),
    CONSTRAINT ck_sync_job_result   CHECK (result IN ('','success','blocked','denied','failed')),
    CONSTRAINT ck_sync_job_decision CHECK (decision IN ('','allow','deny'))
);
CREATE INDEX IF NOT EXISTS idx_sync_job_source_created
    ON sync_job (source_type, source_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_sync_job_state_created
    ON sync_job (state, created_at);
CREATE INDEX IF NOT EXISTS idx_sync_job_audit
    ON sync_job (audit_id) WHERE audit_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_sync_job_mapping_created
    ON sync_job (mapping_id, created_at DESC);

-- ===== 固定目标映射种子（幂等）=====
INSERT OR IGNORE INTO sync_target_mapping
    (mapping_id, source_type, space_id, parent_entry_id, display_name, enabled, description)
VALUES
    ('kb_document_fixed', 'kb_document',
     '5b0cd5742a304abf8a93c8c6b3b04d75', 'a378704bfd224be78ebe84621a15b9a5',
     '知识库文档(固定目标)', 1, 'MVP 固定目标：企业知识库测试团队'),
    ('message_artifact_fixed', 'message_artifact',
     '5b0cd5742a304abf8a93c8c6b3b04d75', '3dcf76f7dda841febcf7c7fed5844ffc',
     '问答产物(固定目标)', 1, 'MVP 固定目标：企业知识库测试团队');
