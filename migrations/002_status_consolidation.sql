-- 状态收口：pending_activation→pending、traffic_exhausted→exhausted；
-- disabled/activation_failed 下线为 revoked。
-- SQLite 存量由 CreateDBAndTables 幂等 UPDATE 覆盖；本文件供 PostgreSQL 存量库手动执行。

UPDATE access_grants SET status = 'pending' WHERE status = 'pending_activation';
UPDATE access_grants SET status = 'exhausted' WHERE status = 'traffic_exhausted';
UPDATE access_grants SET status = 'revoked' WHERE status IN ('disabled','activation_failed');

-- 约束收口（如已存在旧约束先 DROP）：
-- ALTER TABLE access_grants DROP CONSTRAINT IF EXISTS ck_access_grants_status;
-- ALTER TABLE access_grants ADD CONSTRAINT ck_access_grants_status
--   CHECK (status IN ('pending_procurement','pending','active','exhausted','expired','revoked'));
