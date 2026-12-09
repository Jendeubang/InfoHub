-- 数据中台开放接口：外部业务系统文档主键映射表（支持 external_id 幂等写入与级联删除）
CREATE TABLE IF NOT EXISTS open_api_external_docs (
    id VARCHAR(36) PRIMARY KEY,
    tenant_id BIGINT NOT NULL,
    kb_id VARCHAR(64) NOT NULL,
    external_id VARCHAR(255) NOT NULL,
    knowledge_id VARCHAR(64) NOT NULL,
    source_system VARCHAR(128) NOT NULL DEFAULT '',
    content_hash VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_open_api_external_docs_unique
    ON open_api_external_docs (tenant_id, kb_id, external_id);

CREATE INDEX IF NOT EXISTS idx_open_api_external_docs_lookup
    ON open_api_external_docs (tenant_id, external_id);
