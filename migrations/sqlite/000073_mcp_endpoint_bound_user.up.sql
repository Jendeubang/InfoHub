-- Mirrors versioned migration 000167_mcp_endpoint_bound_user.
ALTER TABLE mcp_endpoints ADD COLUMN bound_user_id VARCHAR(64) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_mcp_endpoints_bound_user ON mcp_endpoints (bound_user_id);
