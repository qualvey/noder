package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/pgdriver"
	"gopkg.in/yaml.v3"
	_ "modernc.org/sqlite"

	"noder/internal/config"
	"noder/internal/model"
)

var DB *bun.DB

func InitDB() (*bun.DB, error) {
	if _, err := OpenDB(); err != nil {
		return nil, err
	}
	DB.RegisterModel(
		(*model.UserNodeLink)(nil), (*model.User)(nil), (*model.Node)(nil), (*model.Endpoint)(nil),
		(*model.Credential)(nil), (*model.AccessGrant)(nil), (*model.AgentNode)(nil),
		(*model.AgentBootstrapToken)(nil),
		(*model.EndpointAgentBinding)(nil), (*model.CredentialDeployment)(nil), (*model.LegacyMigrationMap)(nil),
		(*model.SubscriptionOperation)(nil), (*model.AgentTrafficReport)(nil),
		(*model.ServiceReleaseLog)(nil), (*model.AgentHealthLog)(nil),
		(*model.ClientDevice)(nil), (*model.WebhookEvent)(nil), (*model.MallOrder)(nil),
		(*model.ServiceRequestLog)(nil), (*model.RequestLog)(nil),
		(*model.SingboxRelease)(nil), (*model.XrayRelease)(nil),
	)

	ctx := context.Background()
	if err := CreateDBAndTables(ctx); err != nil {
		return nil, fmt.Errorf("failed to migrate db: %w", err)
	}

	if err := SeedDefaultData(ctx); err != nil {
		return nil, fmt.Errorf("failed to seed data: %w", err)
	}
	if err := ProjectLegacyData(ctx); err != nil {
		return nil, fmt.Errorf("failed to project legacy domain data: %w", err)
	}

	return DB, nil
}

// OpenDB opens the configured database without creating tables or seeding
// records. The migration command uses this to provision an empty PostgreSQL
// database before copying the legacy SQLite data into it.
func OpenDB() (*bun.DB, error) {
	if config.DatabaseURL != "" {
		sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(config.DatabaseURL)))
		DB = bun.NewDB(sqldb, pgdialect.New())
	} else {
		dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", config.DBPath)
		sqldb, err := sql.Open("sqlite", dsn)
		if err != nil {
			return nil, fmt.Errorf("failed to open sqlite: %w", err)
		}
		sqldb.SetMaxOpenConns(1) // SQLite 单写入连接最佳实践
		DB = bun.NewDB(sqldb, sqlitedialect.New())
	}

	DB.RegisterModel(
		(*model.UserNodeLink)(nil), (*model.User)(nil), (*model.Node)(nil), (*model.Endpoint)(nil),
		(*model.Credential)(nil), (*model.AccessGrant)(nil), (*model.AgentNode)(nil),
		(*model.EndpointAgentBinding)(nil), (*model.CredentialDeployment)(nil), (*model.LegacyMigrationMap)(nil),
		(*model.SubscriptionOperation)(nil), (*model.AgentTrafficReport)(nil),
		(*model.ServiceReleaseLog)(nil), (*model.AgentHealthLog)(nil),
		(*model.ClientDevice)(nil), (*model.WebhookEvent)(nil), (*model.MallOrder)(nil),
		(*model.ServiceRequestLog)(nil), (*model.RequestLog)(nil), (*model.SingboxRelease)(nil),
	)
	return DB, nil
}

func CreateDBAndTables(ctx context.Context) error {
	models := []any{
		(*model.UserNodeLink)(nil),
		(*model.Node)(nil),
		(*model.User)(nil),
		(*model.Endpoint)(nil),
		(*model.DistFile)(nil),
		(*model.UserDownloadLog)(nil),
		(*model.Template)(nil),
		(*model.TemplateHistory)(nil),
		(*model.TemplateBranch)(nil),
		(*model.AppSetting)(nil),
		(*model.Credential)(nil),
		(*model.AccessGrant)(nil),
		(*model.AgentNode)(nil),
		(*model.AgentBootstrapToken)(nil),
		(*model.EndpointAgentBinding)(nil),
		(*model.CredentialDeployment)(nil),
		(*model.LegacyMigrationMap)(nil),
		(*model.SubscriptionOperation)(nil),
		(*model.AgentTrafficReport)(nil),
		(*model.ServiceReleaseLog)(nil),
		(*model.AgentHealthLog)(nil),
		(*model.ClientDevice)(nil),
		(*model.WebhookEvent)(nil),
		(*model.MallOrder)(nil),
		(*model.ServiceRequestLog)(nil),
		(*model.RequestLog)(nil),
		(*model.SingboxRelease)(nil),
		(*model.XrayRelease)(nil),
	}

	for _, m := range models {
		if _, err := DB.NewCreateTable().Model(m).IfNotExists().Exec(ctx); err != nil {
			return err
		}
	}
	if _, err := DB.NewCreateIndex().Model((*model.SingboxRelease)(nil)).IfNotExists().Index("singbox_release_version_idx").Unique().Column("version", "arch", "platform", "channel").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.XrayRelease)(nil)).IfNotExists().Index("xray_release_version_idx").Unique().Column("version", "arch", "platform", "channel").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.UserDownloadLog)(nil)).IfNotExists().Index("user_download_log_user_time_idx").Column("user_id", "downloaded_at").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.Endpoint)(nil)).IfNotExists().Index("endpoint_user_id_idx").Column("user_id").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.Endpoint)(nil)).IfNotExists().Index("endpoint_node_id_idx").Column("node_id").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.Credential)(nil)).IfNotExists().Index("credential_user_id_idx").Column("user_id").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.Credential)(nil)).IfNotExists().Index("credential_uuid_value_idx").Column("uuid_value").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.AccessGrant)(nil)).IfNotExists().Index("access_grant_credential_idx").Column("credential_id").Exec(ctx); err != nil {
		return err
	}
	// D10（权益粒度 = 订单项）：同用户同 endpoint 可有多条 grant（不同出口/多份订阅），
	// 旧唯一索引 user+endpoint 已弃用（scripts/migrate_d10.sh 负责存量库 DROP）。
	// 这里也主动 DROP，保证存量库即使未跑脚本也能自愈。
	_, _ = DB.ExecContext(ctx, "DROP INDEX IF EXISTS access_grant_user_endpoint_idx")
	// 唯一性按订单约束：external_ref（Mall 的 order_item_id）唯一——防重复交付 + 幂等。
	// 注意：credential_id 不做全局唯一。legacy 投影里多个 grant 共享同一 credential
	// （同 UUID 渲染到多个节点）是合法状态；D10 新权益由 activate 语义保证每次新建凭证。
	// 存量库 CREATE TABLE IF NOT EXISTS 不会补列。必须先 ADD COLUMN 再建唯一索引：
	// 列不存在时，SQLite 会把双引号标识符 "external_ref" 当成字符串常量，
	// 唯一索引就建在同一个字面量上，多行即报 UNIQUE constraint failed。
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN external_ref VARCHAR")
	if _, err := DB.NewCreateIndex().Model((*model.AccessGrant)(nil)).IfNotExists().Index("access_grant_external_ref_idx").Unique().Column("external_ref").Exec(ctx); err != nil {
		return err
	}

	// 存量数据平滑迁移：将 usernodelink 转为 endpoint. Keep this SQL
	// portable because the same compatibility schema is used by SQLite and
	// PostgreSQL during the one-time import.
	_, _ = DB.ExecContext(ctx, `
		INSERT INTO endpoint (user_id, node_id, tag, uuid, password, is_active, sort_order)
		SELECT l.user_id, l.node_id,
		       COALESCE(NULLIF(n.tag, ''), n.node_name, 'Node-' || n.id),
		       COALESCE(NULLIF(u.uuid, ''), NULLIF(u.token, ''), 'legacy-' || CAST(u.id AS TEXT)),
		       u.password,
		       TRUE,
		       0
		FROM usernodelink l
		JOIN "user" u ON l.user_id = u.id
		JOIN node n ON l.node_id = n.id
		WHERE NOT EXISTS (
			SELECT 1 FROM endpoint e WHERE e.user_id = l.user_id AND e.node_id = l.node_id
		)
	`)

	// 兼容旧库迁移 (ALTER TABLE)
	nodeCols := []string{"public_key", "short_id", "fingerprint", "flow", "remark", "tag", "congestion_control", "sort_order", "country", "status", "config", "inbound_tag"}
	for _, col := range nodeCols {
		_, _ = DB.ExecContext(ctx, fmt.Sprintf("ALTER TABLE node ADD COLUMN %s VARCHAR", col))
	}
	_, _ = DB.ExecContext(ctx, "UPDATE node SET tag = node_name WHERE tag IS NULL OR tag = ''")
	_, _ = DB.ExecContext(ctx, "UPDATE node SET inbound_tag = tag WHERE inbound_tag IS NULL OR inbound_tag = ''")
	_, _ = DB.ExecContext(ctx, "UPDATE node SET transport_type = NULL, path = NULL WHERE protocol = 'tuic'")

	userCols := []string{"remark", "config_override", "node_order", "template_branch_id", "external_id", "independent_node_ids", "status", "password_hash"}
	for _, col := range userCols {
		_, _ = DB.ExecContext(ctx, fmt.Sprintf("ALTER TABLE \"user\" ADD COLUMN %s VARCHAR", col))
	}
	_, _ = DB.ExecContext(ctx, "UPDATE \"user\" SET status = 'active' WHERE status IS NULL OR status = ''")
	if _, err := DB.NewCreateIndex().Model((*model.User)(nil)).IfNotExists().Index("user_external_id_idx").Column("external_id").Exec(ctx); err != nil {
		return err
	}

	endpointCols := []string{"username", "status", "country", "is_urltest"}
	for _, col := range endpointCols {
		_, _ = DB.ExecContext(ctx, fmt.Sprintf("ALTER TABLE endpoint ADD COLUMN %s VARCHAR", col))
	}
	_, _ = DB.ExecContext(ctx, "UPDATE endpoint SET status = 'active' WHERE status IS NULL OR status = ''")
	// Migrate the former node-level urltest exclusion to endpoint-level flags.
	_, _ = DB.ExecContext(ctx, "UPDATE endpoint SET is_urltest = TRUE WHERE is_urltest IS NULL")
	_, _ = DB.ExecContext(ctx, `
		UPDATE endpoint
		SET is_urltest = FALSE
		WHERE node_id IS NOT NULL
		  AND EXISTS (
			SELECT 1 FROM "user" u
			WHERE u.id = endpoint.user_id
			  AND (',' || replace(replace(replace(COALESCE(u.independent_node_ids, ''), '[', ''), ']', ''), ' ', '') || ',')
			      LIKE '%,' || CAST(endpoint.node_id AS TEXT) || ',%'
		  )
	`)
	_, _ = DB.ExecContext(ctx, "UPDATE \"user\" SET independent_node_ids = NULL WHERE independent_node_ids IS NOT NULL")

	// D10 Mall delivery: subscription fields on access_grants.
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN format VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN exit_route_tag VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN delivered_at TIMESTAMP")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN traffic_quota_bytes BIGINT DEFAULT 0")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN traffic_used_bytes BIGINT DEFAULT 0")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN traffic_updated_at TIMESTAMP")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN traffic_reset_at TIMESTAMP")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN cycle_seconds BIGINT DEFAULT 0")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN cycle_quota_bytes BIGINT DEFAULT 0")
	_, _ = DB.ExecContext(ctx, "UPDATE access_grants SET traffic_quota_bytes = 0 WHERE traffic_quota_bytes IS NULL")
	_, _ = DB.ExecContext(ctx, "UPDATE access_grants SET traffic_used_bytes = 0 WHERE traffic_used_bytes IS NULL")
	_, _ = DB.ExecContext(ctx, "UPDATE access_grants SET cycle_quota_bytes = traffic_quota_bytes WHERE cycle_quota_bytes = 0 OR cycle_quota_bytes IS NULL")
	_, _ = DB.ExecContext(ctx, "UPDATE access_grants SET traffic_reset_at = expires_at WHERE traffic_reset_at IS NULL AND expires_at IS NOT NULL")

	// Xray Agent alignment (noder-alignment.md): deployment revision/conflict + agent traffic dedup.
	_, _ = DB.ExecContext(ctx, "ALTER TABLE credential_deployments ADD COLUMN revision VARCHAR DEFAULT '0'")
	_, _ = DB.ExecContext(ctx, "UPDATE credential_deployments SET revision = '0' WHERE revision IS NULL OR revision = ''")
	if _, err := DB.NewCreateIndex().Model((*model.CredentialDeployment)(nil)).IfNotExists().Index("credential_deployment_agent_endpoint_rev_idx").Column("agent_node_id", "endpoint_id", "revision").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.CredentialDeployment)(nil)).IfNotExists().Index("credential_deployment_agent_last_sync_idx").Column("agent_node_id", "last_sync_at").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.AgentTrafficReport)(nil)).IfNotExists().Index("agent_traffic_report_created_idx").Column("created_at").Exec(ctx); err != nil {
		return err
	}

	// Xray Agent v2 alignment (noder-api-alignment.md): agent_nodes topology/status and agent_health_logs.
	_, _ = DB.ExecContext(ctx, "ALTER TABLE agent_nodes ADD COLUMN topology_config TEXT NOT NULL DEFAULT '{}'")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE agent_nodes ADD COLUMN config_revision TEXT NOT NULL DEFAULT '0'")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE agent_nodes ADD COLUMN overall_status TEXT NOT NULL DEFAULT 'unknown'")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE agent_nodes ADD COLUMN health_dimensions TEXT NOT NULL DEFAULT '{}'")
	_, _ = DB.ExecContext(ctx, "UPDATE agent_nodes SET topology_config = '{}' WHERE topology_config IS NULL")
	_, _ = DB.ExecContext(ctx, "UPDATE agent_nodes SET config_revision = '0' WHERE config_revision IS NULL")
	_, _ = DB.ExecContext(ctx, "UPDATE agent_nodes SET overall_status = 'unknown' WHERE overall_status IS NULL")
	_, _ = DB.ExecContext(ctx, "UPDATE agent_nodes SET health_dimensions = '{}' WHERE health_dimensions IS NULL")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE agent_nodes ADD COLUMN xray_status TEXT NOT NULL DEFAULT 'unknown'")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE agent_nodes ADD COLUMN xray_updated_at TIMESTAMP")
	_, _ = DB.ExecContext(ctx, "UPDATE agent_nodes SET xray_status = 'unknown' WHERE xray_status IS NULL")
	if _, err := DB.NewCreateIndex().Model((*model.AgentBootstrapToken)(nil)).IfNotExists().Index("agent_bootstrap_agent_status_idx").Column("agent_node_id", "status").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.AgentBootstrapToken)(nil)).IfNotExists().Index("agent_bootstrap_expires_idx").Column("expires_at").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.AgentHealthLog)(nil)).IfNotExists().Index("agent_health_log_agent_idx").Column("agent_node_id", "created_at").Exec(ctx); err != nil {
		return err
	}

	if _, err := DB.NewCreateIndex().Model((*model.ClientDevice)(nil)).IfNotExists().Index("client_device_user_idx").Column("user_id").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.ClientDevice)(nil)).IfNotExists().Index("client_device_uuid_idx").Unique().Column("device_uuid").Exec(ctx); err != nil {
		return err
	}

	// 清理历史上节点删除失败后遗留的端点和用户-节点关联。
	_, _ = DB.ExecContext(ctx, `
		DELETE FROM endpoint
		WHERE node_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM node WHERE node.id = endpoint.node_id)
	`)
	_, _ = DB.ExecContext(ctx, `
		DELETE FROM usernodelink
		WHERE NOT EXISTS (SELECT 1 FROM node WHERE node.id = usernodelink.node_id)
	`)

	fileCols := []string{"source_url", "cached_at", "download_name"}
	for _, col := range fileCols {
		_, _ = DB.ExecContext(ctx, fmt.Sprintf("ALTER TABLE distfile ADD COLUMN %s VARCHAR", col))
	}

	_, _ = DB.ExecContext(ctx, "ALTER TABLE node ADD COLUMN is_agentless BOOLEAN NOT NULL DEFAULT false")
	_, _ = DB.ExecContext(ctx, "UPDATE node SET is_agentless = false WHERE is_agentless IS NULL")

	if _, err := DB.NewCreateIndex().Model((*model.ServiceReleaseLog)(nil)).IfNotExists().Index("service_release_logs_sub_time_idx").Column("subscription_id", "created_at").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.ServiceReleaseLog)(nil)).IfNotExists().Index("service_release_logs_endpoint_time_idx").Column("endpoint_id", "created_at").Exec(ctx); err != nil {
		return err
	}

	if _, err := DB.NewCreateIndex().Model((*model.WebhookEvent)(nil)).IfNotExists().Index("webhook_events_status_retry_idx").Column("status", "next_retry_at").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.WebhookEvent)(nil)).IfNotExists().Index("webhook_events_sub_time_idx").Column("subscription_id", "created_at").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.MallOrder)(nil)).IfNotExists().Index("mall_orders_status_time_idx").Column("status", "notified_at").Exec(ctx); err != nil {
		return err
	}
	if _, err := DB.NewCreateIndex().Model((*model.ServiceRequestLog)(nil)).IfNotExists().Index("service_request_logs_route_time_idx").Column("route", "created_at").Exec(ctx); err != nil {
		return err
	}

	// 请求日志补充请求/响应体，便于前端排查 5xx 与对账请求参数。
	_, _ = DB.ExecContext(ctx, "ALTER TABLE service_request_logs ADD COLUMN request_body TEXT")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE service_request_logs ADD COLUMN response_body TEXT")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE request_logs ADD COLUMN request_body TEXT")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE request_logs ADD COLUMN response_body TEXT")

	// v3.0 端点业务编码：历史行回填 ep-<id>，新建行由管理 API 自动生成。
	_, _ = DB.ExecContext(ctx, "ALTER TABLE node ADD COLUMN endpoint_code VARCHAR")
	_, _ = DB.ExecContext(ctx, "UPDATE node SET endpoint_code = 'ep-' || CAST(id AS VARCHAR) WHERE endpoint_code IS NULL OR endpoint_code = ''")
	if _, err := DB.NewCreateIndex().Model((*model.Node)(nil)).IfNotExists().Index("node_endpoint_code_idx").Unique().Column("endpoint_code").Exec(ctx); err != nil {
		return err
	}

	// v3.0 provision 透存字段与交付时间。
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN plan_type VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN country VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN landing_group VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN node_ref VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN product_title VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN speed_limit_mbps BIGINT DEFAULT 0")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN client_limit BIGINT DEFAULT 0")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE access_grants ADD COLUMN starts_at TIMESTAMP")
	_, _ = DB.ExecContext(ctx, "UPDATE access_grants SET speed_limit_mbps = 0 WHERE speed_limit_mbps IS NULL")
	_, _ = DB.ExecContext(ctx, "UPDATE access_grants SET client_limit = 0 WHERE client_limit IS NULL")
	// 场景 B 收件箱同样透存采购信息（notify 落库，供 deliver-to-order 补齐与控制台展示）。
	_, _ = DB.ExecContext(ctx, "ALTER TABLE mall_orders ADD COLUMN country VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE mall_orders ADD COLUMN landing_group VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE mall_orders ADD COLUMN node_ref VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE mall_orders ADD COLUMN product_title VARCHAR")

	// 状态收口（pending_activation→pending、traffic_exhausted→exhausted；
	// disabled/activation_failed 下线为 revoked）。幂等，可重复执行。
	_, _ = DB.ExecContext(ctx, "UPDATE access_grants SET status = 'pending' WHERE status = 'pending_activation'")
	_, _ = DB.ExecContext(ctx, "UPDATE access_grants SET status = 'exhausted' WHERE status = 'traffic_exhausted'")
	_, _ = DB.ExecContext(ctx, "UPDATE access_grants SET status = 'revoked' WHERE status IN ('disabled','activation_failed')")

	// Endpoint-Agent 绑定验证（2026-12-02）：区分 advertised 与 listen，意图标→验证后置
	_, _ = DB.ExecContext(ctx, "ALTER TABLE node ADD COLUMN network_mode VARCHAR NOT NULL DEFAULT 'direct'")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE node ADD COLUMN advertised_address VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE node ADD COLUMN advertised_port INTEGER")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE node ADD COLUMN listen_address VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE node ADD COLUMN listen_port INTEGER")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE node ADD COLUMN verification_status VARCHAR NOT NULL DEFAULT 'verified'")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE node ADD COLUMN last_verified_at TIMESTAMP")
	_, _ = DB.ExecContext(ctx, "UPDATE node SET network_mode='direct' WHERE network_mode IS NULL OR network_mode=''")
	_, _ = DB.ExecContext(ctx, "UPDATE node SET verification_status='verified' WHERE verification_status IS NULL OR verification_status=''")
	// agentless endpoints remain verified; pending intended only for newly created non-agentless via hardened path
	_, _ = DB.ExecContext(ctx, "ALTER TABLE endpoint_agent_bindings ADD COLUMN verification_status VARCHAR NOT NULL DEFAULT 'active'")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE endpoint_agent_bindings ADD COLUMN claim_token_hash VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE endpoint_agent_bindings ADD COLUMN claim_token_expires_at TIMESTAMP")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE endpoint_agent_bindings ADD COLUMN verified_at TIMESTAMP")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE endpoint_agent_bindings ADD COLUMN verified_by VARCHAR")
	_, _ = DB.ExecContext(ctx, "ALTER TABLE endpoint_agent_bindings ADD COLUMN last_verify_error TEXT")
	_, _ = DB.ExecContext(ctx, "UPDATE endpoint_agent_bindings SET verification_status='active' WHERE verification_status IS NULL OR verification_status=''")
	// legacy migration: mark existing active bindings as legacy, and corresponding nodes as legacy for observability
	// legacy is considered verified for delivery (backward compat) but surfaces in UI as needing re-verification
	_, _ = DB.ExecContext(ctx, "UPDATE endpoint_agent_bindings SET verification_status='legacy' WHERE verification_status='active' AND status='active' AND verified_at IS NULL AND claim_token_hash IS NULL")
	_, _ = DB.ExecContext(ctx, "UPDATE node SET verification_status='legacy' WHERE verification_status='verified' AND is_agentless = false AND id IN (SELECT endpoint_id FROM endpoint_agent_bindings WHERE verification_status='legacy')")
	// handle SQLite boolean 0/1 vs false
	_, _ = DB.ExecContext(ctx, "UPDATE node SET verification_status='legacy' WHERE verification_status='verified' AND (is_agentless = 0) AND id IN (SELECT endpoint_id FROM endpoint_agent_bindings WHERE verification_status='legacy')")
	// background bulk verification: legacy bindings with recent heartbeat ready auto-promote to verified
	verifyLegacyBindings(ctx)
	// expiry: legacy bindings older than 7 days without heartbeat downgrade to pending (configurable, keep pending for manual verify)
	// we keep legacy effective but log warning for ops; no auto-downgrade yet to avoid breaking prod without explicit flag

	return nil
}

func verifyLegacyBindings(ctx context.Context) {
	// auto-promote legacy bindings if agent has recent heartbeat (90s) and xray online
	cutoff := time.Now().Add(-90 * time.Second)
	var legacy []*model.EndpointAgentBinding
	if err := DB.NewSelect().Model(&legacy).Where("verification_status = ?", "legacy").Scan(ctx); err != nil {
		return
	}
	for _, b := range legacy {
		var agent model.AgentNode
		if err := DB.NewSelect().Model(&agent).Where("id = ?", b.AgentNodeID).Scan(ctx); err != nil {
			continue
		}
		if agent.LastHeartbeatAt == nil || agent.LastHeartbeatAt.Before(cutoff) {
			continue
		}
		if agent.XrayStatus != "online" || agent.XrayUpdatedAt == nil || agent.XrayUpdatedAt.Before(cutoff) {
			continue
		}
		now := time.Now().UTC()
		_, _ = DB.NewUpdate().Model(b).Set("verification_status = ?", "active").Set("verified_at = ?", now).Set("verified_by = ?", agent.ID).Where("endpoint_id = ? AND agent_node_id = ?", b.EndpointID, b.AgentNodeID).Exec(ctx)
		_, _ = DB.ExecContext(ctx, "UPDATE node SET verification_status='verified', last_verified_at = ? WHERE id = ? AND verification_status='legacy'", now, b.EndpointID)
	}
}

func randomHex(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func SeedDefaultData(ctx context.Context) error {
	// 若通过环境变量/.env 显式配置了 ADMIN_SECRET_TOKEN，启动时同步覆盖数据库，避免配置漂移静默失效；
	// 未显式配置时仅在首次建库写入默认值，保留运行时通过后台修改的密钥。
	if config.HasExplicitAdminToken() {
		if _, err := DB.NewInsert().Model(&model.AppSetting{
			Key: "admin_secret_token", Value: config.AdminSecretToken,
		}).On("CONFLICT (key) DO UPDATE").Set("value = EXCLUDED.value").Exec(ctx); err != nil {
			return err
		}
		slog.Info("admin_secret_token synced from ADMIN_SECRET_TOKEN")
	} else {
		var adminSetting model.AppSetting
		adminErr := DB.NewSelect().Model(&adminSetting).Where("key = ?", "admin_secret_token").Scan(ctx)
		if adminErr != nil {
			if _, err := DB.NewInsert().Model(&model.AppSetting{
				Key: "admin_secret_token", Value: config.AdminSecretToken,
			}).Exec(ctx); err != nil {
				return err
			}
		}
	}

	// 确保 shared_download_token 存在
	var setting model.AppSetting
	err := DB.NewSelect().Model(&setting).Where("key = ?", "shared_download_token").Scan(ctx)
	if err != nil {
		token := randomHex(32)
		_, _ = DB.NewInsert().Model(&model.AppSetting{Key: "shared_download_token", Value: token}).Exec(ctx)
	}

	// 确保默认模板存在
	seedTemplates(ctx)

	// 检查是否有节点
	count, _ := DB.NewSelect().Model((*model.Node)(nil)).Count(ctx)
	if count > 0 {
		return nil
	}

	tuicNode := &model.Node{
		NodeName:          "TUIC 高速专线 01",
		Tag:               "tuic-01",
		Protocol:          "tuic",
		ServerAddress:     "tuic.example.com",
		ServerPort:        8443,
		Security:          "tls",
		SNI:               new("tuic.example.com"),
		CongestionControl: new("bbr"),
		IsActive:          true,
	}

	vlessNode := &model.Node{
		NodeName:      "VLESS REALITY 专线 02",
		Tag:           "vless-02",
		Protocol:      "vless",
		ServerAddress: "example.com",
		ServerPort:    8443,
		Security:      "reality",
		SNI:           new("aws.amazon.com"),
		PublicKey:     new("99BZ0JCnaSB55YEQYOCV66GhKTiK2ZGMPR3b6D_Q3wo"),
		ShortID:       new("1a91"),
		Fingerprint:   new("chrome"),
		Flow:          new("xtls-rprx-vision"),
		IsActive:      true,
	}

	anytlsNode := &model.Node{
		NodeName:      "AnyTLS 极速专线 03",
		Tag:           "anytls-03",
		Protocol:      "anytls",
		ServerAddress: "anytls.example.com",
		ServerPort:    8443,
		Security:      "tls",
		SNI:           new("anytls.example.com"),
		IsActive:      true,
	}

	if _, err := DB.NewInsert().Model(&[]*model.Node{tuicNode, vlessNode, anytlsNode}).Exec(ctx); err != nil {
		return err
	}
	// v3.0：种子节点同样回填端点业务编码。
	_, _ = DB.ExecContext(ctx, "UPDATE node SET endpoint_code = 'ep-' || CAST(id AS VARCHAR) WHERE endpoint_code IS NULL OR endpoint_code = ''")

	testUser := &model.User{
		Name:     "张三",
		Token:    "my-secret-token",
		UUID:     new(uuid.New().String()),
		Password: new(randomHex(4)),
		IsActive: true,
	}
	if _, err := DB.NewInsert().Model(testUser).Exec(ctx); err != nil {
		return err
	}

	// 关联用户与节点
	links := []*model.UserNodeLink{
		{UserID: testUser.ID, NodeID: tuicNode.ID},
		{UserID: testUser.ID, NodeID: vlessNode.ID},
		{UserID: testUser.ID, NodeID: anytlsNode.ID},
	}
	_, _ = DB.NewInsert().Model(&links).Exec(ctx)

	endpoints := []*model.Endpoint{
		{UserID: testUser.ID, NodeID: &tuicNode.ID, Tag: tuicNode.Tag, UUID: *testUser.UUID, Password: testUser.Password, Status: "active", IsActive: true, SortOrder: 0},
		{UserID: testUser.ID, NodeID: &vlessNode.ID, Tag: vlessNode.Tag, UUID: *testUser.UUID, Password: testUser.Password, Status: "active", IsActive: true, SortOrder: 1},
		{UserID: testUser.ID, NodeID: &anytlsNode.ID, Tag: anytlsNode.Tag, UUID: *testUser.UUID, Password: testUser.Password, Status: "active", IsActive: true, SortOrder: 2},
	}
	_, _ = DB.NewInsert().Model(&endpoints).Exec(ctx)

	// 默认模板
	seedTemplates(ctx)
	return nil
}

func seedTemplates(ctx context.Context) {
	defaultTpls := []struct {
		Target        string
		Name          string
		ContentFormat string
		Content       string
	}{
		{
			Target:        "sing-box",
			Name:          "sing-box 基础分流模板",
			ContentFormat: "json",
			Content:       loadSingboxTemplateJSON(),
		},
		{
			Target:        "mihomo",
			Name:          "Mihomo (Clash Meta) 标准模板",
			ContentFormat: "yaml",
			Content:       loadMihomoTemplateYAML(),
		},
		{
			Target:        "xray",
			Name:          "Xray VLESS Reality 模板",
			ContentFormat: "json",
			Content:       loadXrayTemplateJSON(),
		},
	}

	for _, tpl := range defaultTpls {
		exists, _ := DB.NewSelect().Model((*model.Template)(nil)).Where("target = ?", tpl.Target).Exists(ctx)
		if !exists {
			newTpl := &model.Template{
				Target:        tpl.Target,
				Name:          tpl.Name,
				ContentFormat: tpl.ContentFormat,
				Content:       tpl.Content,
				Version:       1,
				UpdatedAt:     time.Now(),
			}
			if _, err := DB.NewInsert().Model(newTpl).Exec(ctx); err == nil {
				_, _ = DB.NewInsert().Model(&model.TemplateHistory{
					TemplateID: newTpl.ID,
					Target:     newTpl.Target,
					Version:    1,
					Content:    newTpl.Content,
					Remark:     "系统初始内置版本",
					CreatedAt:  time.Now(),
				}).Exec(ctx)
			}
		}
	}
}

func loadSingboxTemplateJSON() string {
	if data, err := os.ReadFile(config.SingBoxTemplatePath); err == nil && len(data) > 0 {
		return string(data)
	}
	return `{
  "log": {"level": "info", "timestamp": true},
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"tag": "Proxy", "type": "selector", "outbounds": ["urltest"]},
    {"tag": "urltest", "type": "urltest", "outbounds": []}
  ]
}`
}

func loadMihomoTemplateYAML() string {
	if data, err := os.ReadFile(config.MihomoTemplatePath); err == nil && len(data) > 0 {
		return string(data)
	}
	basic := map[string]any{
		"mixed-port": 7890,
		"log-level":  "info",
		"mode":       "rule",
		"proxies":    []any{},
		"proxy-groups": []any{
			map[string]any{"name": "Proxy", "type": "select", "proxies": []string{"auto"}},
			map[string]any{
				"name": "auto", "type": "url-test", "proxies": []string{},
				"url": "http://www.gstatic.com/generate_204", "interval": 300,
			},
		},
		"rules": []string{"MATCH,Proxy"},
	}
	out, _ := yaml.Marshal(basic)
	return string(out)
}

func loadXrayTemplateJSON() string {
	if data, err := os.ReadFile(config.XrayTemplatePath); err == nil && len(data) > 0 {
		return string(data)
	}
	return `{"outbounds": []}`
}

// GetTemplateContentByTarget returns the template content for the given target
// from the database when DB is initialized and a non-empty record exists.
func GetTemplateContentByTarget(target string) (string, bool) {
	if DB == nil {
		return "", false
	}
	var tpl model.Template
	if err := DB.NewSelect().Model(&tpl).Where("target = ?", target).Order("id ASC").Limit(1).Scan(context.Background()); err != nil {
		return "", false
	}
	if strings.TrimSpace(tpl.Content) == "" {
		return "", false
	}
	return tpl.Content, true
}

//go:fix inline
func strPtr(s string) *string {
	return new(s)
}
