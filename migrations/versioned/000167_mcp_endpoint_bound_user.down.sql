DROP INDEX IF EXISTS idx_mcp_endpoints_bound_user;
ALTER TABLE mcp_endpoints DROP COLUMN IF EXISTS bound_user_id;
