-- 010_agent_xray_control.sql: Noder controls agent Xray config.
-- Topology desired/applied revisions, agent telemetry, and the remote
-- Xray operation command queue (start/stop/restart/upgrade/fetch_logs).
-- NOTE: SQLite stores are migrated at boot by internal/db CreateDBAndTables
-- (ALTER TABLE ... ADD COLUMN is a no-op when the column already exists);
-- this file is the PostgreSQL reference migration.

ALTER TABLE agent_nodes ADD COLUMN IF NOT EXISTS applied_config_revision TEXT NOT NULL DEFAULT '0';
ALTER TABLE agent_nodes ADD COLUMN IF NOT EXISTS last_config_error TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_nodes ADD COLUMN IF NOT EXISTS xray_version TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_nodes ADD COLUMN IF NOT EXISTS public_ip TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_nodes ADD COLUMN IF NOT EXISTS system_stats TEXT NOT NULL DEFAULT '{}';

CREATE TABLE IF NOT EXISTS agent_commands (
    id TEXT PRIMARY KEY,
    agent_node_id TEXT NOT NULL,
    action TEXT NOT NULL,
    payload TEXT NOT NULL DEFAULT '{}',
    status TEXT NOT NULL DEFAULT 'pending',
    output TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    completed_at TIMESTAMP
);

CREATE INDEX IF NOT EXISTS agent_commands_agent_status_idx ON agent_commands (agent_node_id, status, created_at);
