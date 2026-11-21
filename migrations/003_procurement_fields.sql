-- 采购信息透存：provision/notify 接收 country/landing_group/node_ref/product_title 并落库，
-- 供待采购池展示与运维选点。SQLite 存量由 CreateDBAndTables 幂等 ALTER TABLE 覆盖；
-- 本文件供 PostgreSQL 存量库手动执行。

ALTER TABLE access_grants ADD COLUMN IF NOT EXISTS landing_group VARCHAR;
ALTER TABLE access_grants ADD COLUMN IF NOT EXISTS node_ref VARCHAR;
ALTER TABLE access_grants ADD COLUMN IF NOT EXISTS product_title VARCHAR;

ALTER TABLE mall_orders ADD COLUMN IF NOT EXISTS country VARCHAR;
ALTER TABLE mall_orders ADD COLUMN IF NOT EXISTS landing_group VARCHAR;
ALTER TABLE mall_orders ADD COLUMN IF NOT EXISTS node_ref VARCHAR;
ALTER TABLE mall_orders ADD COLUMN IF NOT EXISTS product_title VARCHAR;
