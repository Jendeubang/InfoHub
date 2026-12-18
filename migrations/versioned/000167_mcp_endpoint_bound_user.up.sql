-- Migration: 000167_mcp_endpoint_bound_user
-- 为 MCP 端点增加个人绑定员工字段 bound_user_id，支持 WorkBuddy 等 MCP 客户端按真实员工身份与企微部门权限隔离检索。

DO $$ BEGIN RAISE NOTICE '[Migration 000167] Adding bound_user_id to mcp_endpoints'; END $$;

ALTER TABLE mcp_endpoints
    ADD COLUMN IF NOT EXISTS bound_user_id VARCHAR(64) NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_mcp_endpoints_bound_user
    ON mcp_endpoints (bound_user_id)
    WHERE bound_user_id <> '';

COMMENT ON COLUMN mcp_endpoints.bound_user_id IS 'Optional bound local user_id / email / wecom userid for per-employee RBAC isolation on MCP calls';
