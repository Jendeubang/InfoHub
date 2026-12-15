-- 腾讯会议商业版 / 企业版 REST API 凭证表（按租户隔离，secret_key 与 webhook_aes_key 经 AES-256-GCM 落盘加密）
CREATE TABLE IF NOT EXISTS wemeet_credentials (
    tenant_id BIGINT PRIMARY KEY,
    app_id VARCHAR(128) NOT NULL DEFAULT '',
    sdk_id VARCHAR(128) NOT NULL DEFAULT '',
    secret_id VARCHAR(128) NOT NULL DEFAULT '',
    secret_key TEXT NOT NULL DEFAULT '',
    operator_id VARCHAR(128) NOT NULL DEFAULT '',
    operator_id_type INT NOT NULL DEFAULT 1,
    api_base VARCHAR(255) NOT NULL DEFAULT '',
    webhook_token VARCHAR(128) NOT NULL DEFAULT '',
    webhook_aes_key TEXT NOT NULL DEFAULT '',
    updated_by VARCHAR(64) NOT NULL DEFAULT '',
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);
