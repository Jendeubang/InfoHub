DROP TABLE IF EXISTS hybrid_routing_config;
ALTER TABLE doc_lifecycle DROP CONSTRAINT IF EXISTS chk_doc_lifecycle_sensitivity_level;
ALTER TABLE doc_lifecycle DROP COLUMN IF EXISTS sensitivity_level;
DROP TABLE IF EXISTS kb_sensitivity;
DROP TABLE IF EXISTS dept_sensitivity;
