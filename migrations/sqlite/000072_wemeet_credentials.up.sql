CREATE TABLE IF NOT EXISTS wemeet_credentials (
    tenant_id INTEGER PRIMARY KEY,
    app_id TEXT NOT NULL DEFAULT '',
    sdk_id TEXT NOT NULL DEFAULT '',
    secret_id TEXT NOT NULL DEFAULT '',
    secret_key TEXT NOT NULL DEFAULT '',
    operator_id TEXT NOT NULL DEFAULT '',
    operator_id_type INTEGER NOT NULL DEFAULT 1,
    api_base TEXT NOT NULL DEFAULT '',
    webhook_token TEXT NOT NULL DEFAULT '',
    webhook_aes_key TEXT NOT NULL DEFAULT '',
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
