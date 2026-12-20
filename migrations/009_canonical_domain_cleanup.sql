-- 009_canonical_domain_cleanup.sql
-- 一步到位领域模型收口：
--   1. 将 node 表重命名为 endpoints（对应 3x-ui Inbound，只存入口机协议参数）
--   2. 为 access_grants 添加部分唯一索引：禁止同一个 (endpoint_id, credential_id) 存在多条有效实例
--   3. 删除历史 legacy 表：usernodelink、legacy_migration_map、endpoint
--
-- 执行前请先：
--   - 备份 data.db
--   - 确保存量 endpoint/usernodelink 数据已通过旧版 ProjectLegacyData 投影到 credentials / access_grants
--   - 检查无 (endpoint_id, credential_id) 活跃重复项

PRAGMA foreign_keys = OFF;

-- 1. node -> endpoints
ALTER TABLE node RENAME TO endpoints;

-- 2. 核心唯一性不变量：
--    同一凭证可跨不同 Endpoint 复用，但禁止同一 (endpoint_id, credential_id) 同时存在多条有效实例。
--    pending_procurement 占位单 (endpoint_id = 0) 不受此索引限制。
CREATE UNIQUE INDEX IF NOT EXISTS idx_access_grants_active_ep_cred
    ON access_grants (endpoint_id, credential_id)
    WHERE endpoint_id > 0 AND status IN ('pending', 'active');

-- 3. 清理 legacy 双轨表
DROP TABLE IF EXISTS usernodelink;
DROP TABLE IF EXISTS legacy_migration_map;
DROP TABLE IF EXISTS endpoint;

PRAGMA foreign_keys = ON;
