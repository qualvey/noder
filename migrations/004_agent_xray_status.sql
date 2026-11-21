-- Agent 三态：xray 存活落库（decision 2026-11-21）
-- state = online | xray_offline | offline (+ disabled 管理态)
-- xray unknown 按离线处理（老 Agent 未升级默认 xray_offline）

ALTER TABLE agent_nodes ADD COLUMN xray_status TEXT NOT NULL DEFAULT 'unknown';
ALTER TABLE agent_nodes ADD COLUMN xray_updated_at TIMESTAMP;
UPDATE agent_nodes SET xray_status = 'unknown' WHERE xray_status IS NULL;
