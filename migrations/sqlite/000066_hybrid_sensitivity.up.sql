CREATE TABLE IF NOT EXISTS dept_sensitivity (
    dept_id    INTEGER PRIMARY KEY,
    level      TEXT NOT NULL DEFAULT 'INTERNAL',
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS kb_sensitivity (
    kb_id      TEXT PRIMARY KEY,
    level      TEXT NOT NULL DEFAULT 'RESTRICTED',
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS hybrid_routing_config (
    id                      INTEGER PRIMARY KEY,
    cloud_enabled           INTEGER NOT NULL DEFAULT 0,
    cloud_allowed_max_level TEXT NOT NULL DEFAULT 'INTERNAL',
    local_chat_model_id     TEXT NOT NULL DEFAULT '',
    local_rerank_model_id   TEXT NOT NULL DEFAULT '',
    local_vlm_model_id      TEXT NOT NULL DEFAULT '',
    local_asr_model_id      TEXT NOT NULL DEFAULT '',
    cloud_whitelist_domains TEXT NOT NULL DEFAULT '',
    updated_by              TEXT NOT NULL DEFAULT '',
    updated_at              DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

INSERT OR IGNORE INTO hybrid_routing_config (id, cloud_enabled, cloud_allowed_max_level)
VALUES (1, 0, 'INTERNAL');
