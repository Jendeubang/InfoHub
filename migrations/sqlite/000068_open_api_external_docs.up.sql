CREATE TABLE IF NOT EXISTS open_api_external_docs (
    id TEXT PRIMARY KEY,
    tenant_id INTEGER NOT NULL,
    kb_id TEXT NOT NULL,
    external_id TEXT NOT NULL,
    knowledge_id TEXT NOT NULL,
    source_system TEXT NOT NULL DEFAULT '',
    content_hash TEXT NOT NULL DEFAULT '',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_open_api_external_docs_unique
    ON open_api_external_docs (tenant_id, kb_id, external_id);

CREATE INDEX IF NOT EXISTS idx_open_api_external_docs_lookup
    ON open_api_external_docs (tenant_id, external_id);
