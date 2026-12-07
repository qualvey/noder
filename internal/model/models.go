package model

import (
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/uptrace/bun"
)

// UserNodeLink 多对多关联表
type UserNodeLink struct {
	bun.BaseModel `bun:"table:usernodelink"`
	UserID        int64 `bun:"user_id,pk"`
	User          *User `bun:"rel:belongs-to,join:user_id=id"`
	NodeID        int64 `bun:"node_id,pk"`
	Node          *Node `bun:"rel:belongs-to,join:node_id=id"`
}

// Node 节点模型
type Node struct {
	bun.BaseModel `bun:"table:node"`

	ID  int64  `bun:"id,pk,autoincrement" json:"id"`
	Tag string `bun:"tag,notnull" json:"tag"`
	// EndpointCode 是 Mall 侧销售单元业务编码（如 ep-us-la-01），v3.0 provision 按此解析。
	// 历史行由迁移回填 ep-<id>；新建节点未传时自动生成。
	EndpointCode      *string `bun:"endpoint_code" json:"endpoint_code,omitempty"`
	InboundTag        *string `bun:"inbound_tag" json:"inbound_tag,omitempty"` // Xray inbound tag for agent gRPC AlterInbound; defaults to Tag
	NodeName          string  `bun:"node_name" json:"node_name"`
	Protocol          string  `bun:"protocol,notnull" json:"protocol"`
	ServerAddress     string  `bun:"server_address,notnull" json:"server_address"`
	ServerPort        int     `bun:"server_port,notnull" json:"server_port"`
	Method            *string `bun:"method" json:"method,omitempty"`
	Security          string  `bun:"security" json:"security"`
	SNI               *string `bun:"sni" json:"sni,omitempty"`
	TransportType     string  `bun:"transport_type" json:"transport_type"`
	Path              *string `bun:"path" json:"path,omitempty"`
	IsActive          bool    `bun:"is_active,notnull,default:true" json:"is_active"`
	PublicKey         *string `bun:"public_key" json:"public_key,omitempty"`
	ShortID           *string `bun:"short_id" json:"short_id,omitempty"`
	Fingerprint       *string `bun:"fingerprint" json:"fingerprint,omitempty"`
	Flow              *string `bun:"flow" json:"flow,omitempty"`
	CongestionControl *string `bun:"congestion_control" json:"congestion_control,omitempty"`
	Country           *string `bun:"country" json:"country,omitempty"`
	Remark            *string `bun:"remark" json:"remark,omitempty"`
	SortOrder         int     `bun:"sort_order,default:0" json:"sort_order"`
	// Status and Config are the canonical endpoint lifecycle/configuration
	// fields. The legacy columns above remain temporarily for compatibility
	// with existing SQLite installations and are not used for credentials.
	Status      string  `bun:"status,notnull,default:'active'" json:"status"`
	Config      *string `bun:"config" json:"config,omitempty"`
	IsAgentless bool    `bun:"is_agentless,notnull,default:false" json:"is_agentless"`

	NetworkMode        string     `bun:"network_mode,notnull,default:'direct'" json:"network_mode"`
	AdvertisedAddress  *string    `bun:"advertised_address" json:"advertised_address,omitempty"`
	AdvertisedPort     *int       `bun:"advertised_port" json:"advertised_port,omitempty"`
	ListenAddress      *string    `bun:"listen_address" json:"listen_address,omitempty"`
	ListenPort         *int       `bun:"listen_port" json:"listen_port,omitempty"`
	VerificationStatus string     `bun:"verification_status,notnull,default:'verified'" json:"verification_status"`
	LastVerifiedAt     *time.Time `bun:"last_verified_at" json:"last_verified_at,omitempty"`

	Users []*User `bun:"m2m:usernodelink,join:Node=User" json:"-"`
}

// EffectiveInboundTag returns the Xray inbound tag for agent operations.
func (n *Node) EffectiveInboundTag() string {
	if n == nil {
		return ""
	}
	if n.InboundTag != nil && *n.InboundTag != "" {
		return *n.InboundTag
	}
	return n.Tag
}

const (
	CredentialStatusPendingBinding = "pending_binding"
	CredentialStatusActive         = "active"
	CredentialStatusDisabled       = "disabled"
	CredentialStatusRevoked        = "revoked"

	// AccessGrantStatusPendingProcurement：Mall 已下单但无可用端点（provision onDemand 吃空单），
	// 等待运维采购/录机后内转交付。交付前不下发任何部署、不入队任何 webhook 事件。
	AccessGrantStatusPendingProcurement = "pending_procurement"

	// 状态收口：pending（原 pending_activation）、exhausted（原 traffic_exhausted）。
	// expired/revoked 保持；disabled/activation_failed 已下线（存量由迁移转为 revoked）。
	AccessGrantStatusPending   = "pending"
	AccessGrantStatusActive    = "active"
	AccessGrantStatusRevoked   = "revoked"
	AccessGrantStatusExpired   = "expired"   // 逻辑状态，由effectiveGrantStatus()推导
	AccessGrantStatusExhausted = "exhausted" // 逻辑状态，同上

	// Deprecated aliases（兼容旧代码/旧文档字面，值已收口到新状态）：
	AccessGrantStatusPendingActivation = AccessGrantStatusPending
	AccessGrantStatusTrafficExhausted  = AccessGrantStatusExhausted

	// MallOrderStatusPendingProcurement：Mall 已支付、等待 Noder 采购/录机。
	MallOrderStatusPendingProcurement = "pending_procurement"
	MallOrderStatusDelivered          = "delivered"
	MallOrderStatusCancelled          = "cancelled"
)

// Credential is the authoritative data-plane identity of a user. Password is
// intentionally not a database column: PasswordCiphertext is the persisted
// value and the transient Password field exists only for the current
// compatibility layer until an encryption key is configured.
type Credential struct {
	bun.BaseModel `bun:"table:credentials"`

	ID                 string     `bun:"id,pk" json:"id"`
	UserID             int64      `bun:"user_id,notnull" json:"user_id"`
	User               *User      `bun:"rel:belongs-to,join:user_id=id" json:"-"`
	Scheme             string     `bun:"scheme,notnull" json:"scheme"`
	DisplayName        *string    `bun:"display_name" json:"display_name,omitempty"`
	UUIDValue          *string    `bun:"uuid_value" json:"uuid_value,omitempty"`
	Username           *string    `bun:"username" json:"username,omitempty"`
	PasswordCiphertext *string    `bun:"password_ciphertext" json:"-"`
	Password           *string    `bun:"-" json:"-"`
	SecretConfig       string     `bun:"secret_config,notnull,default:'{}'" json:"secret_config"`
	Status             string     `bun:"status,notnull,default:'pending_binding'" json:"status"`
	IsDefault          bool       `bun:"is_default,notnull,default:false" json:"is_default"`
	ExpiresAt          *time.Time `bun:"expires_at" json:"expires_at,omitempty"`
	RevokedAt          *time.Time `bun:"revoked_at" json:"revoked_at,omitempty"`
	CreatedAt          time.Time  `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt          time.Time  `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

func (c *Credential) EffectivePassword() *string {
	if c == nil {
		return nil
	}
	if c.Password != nil {
		return c.Password
	}
	return c.PasswordCiphertext
}

func (c *Credential) IsUsable(now time.Time) bool {
	return c != nil && c.Status == CredentialStatusActive &&
		(c.ExpiresAt == nil || c.ExpiresAt.After(now)) && c.RevokedAt == nil
}

// AccessGrant is the authoritative user-to-resource authorization. It never
// copies UUID, username, or password values from Credential.
type AccessGrant struct {
	bun.BaseModel `bun:"table:access_grants"`

	ID             string      `bun:"id,pk" json:"id"`
	UserID         int64       `bun:"user_id,notnull" json:"user_id"`
	User           *User       `bun:"rel:belongs-to,join:user_id=id" json:"-"`
	EndpointID     int64       `bun:"endpoint_id,notnull" json:"endpoint_id"`
	Endpoint       *Node       `bun:"rel:belongs-to,join:endpoint_id=id" json:"endpoint,omitempty"`
	CredentialID   string      `bun:"credential_id,notnull" json:"credential_id"`
	ExternalRef    *string     `bun:"external_ref,nullzero" json:"-"` // 外部权益引用（Mall 的 order_item_id）；NULL 表示历史/手工开通
	Credential     *Credential `bun:"rel:belongs-to,join:credential_id=id" json:"-"`
	DisplayName    *string     `bun:"display_name" json:"display_name,omitempty"`
	TagOverride    *string     `bun:"tag_override" json:"tag_override,omitempty"`
	Status         string      `bun:"status,notnull,default:'active'" json:"status"`
	Format         *string     `bun:"format" json:"format,omitempty"`                 // socks | landing
	ExitRouteTag   *string     `bun:"exit_route_tag" json:"exit_route_tag,omitempty"` // landing 出口路由标签；socks 为空
	IsURLTest      bool        `bun:"is_urltest,notnull,default:true" json:"is_urltest"`
	SortOrder      int         `bun:"sort_order,notnull,default:0" json:"sort_order"`
	OverrideConfig string      `bun:"override_config,notnull,default:'{}'" json:"override_config"`
	Remark         *string     `bun:"remark" json:"remark,omitempty"`
	DeliveredAt    *time.Time  `bun:"delivered_at" json:"delivered_at,omitempty"`
	StartsAt       *time.Time  `bun:"starts_at" json:"starts_at,omitempty"` // 实际交付时间（v3.0 delivered webhook 的 startsAt）
	ExpiresAt      *time.Time  `bun:"expires_at" json:"expires_at,omitempty"`
	// 以下为 v3.0 provision 透存字段：接收落库，不参与调度/执行。
	PlanType          *string    `bun:"plan_type" json:"plan_type,omitempty"`         // exclusive | light_share
	Country           *string    `bun:"country" json:"country,omitempty"`             // onDemand 空单时 Mall 声明的采购目标国家（如 US），待采购池展示用
	LandingGroup      *string    `bun:"landing_group" json:"landing_group,omitempty"` // Mall 声明的落地组（如 us-la），待采购池展示/选点用
	NodeRef           *string    `bun:"node_ref" json:"node_ref,omitempty"`           // Mall 期望的节点引用（如 node_us_01），运维采购参考
	ProductTitle      *string    `bun:"product_title" json:"product_title,omitempty"` // Mall 商品标题（如 美国洛杉矶独享 100M），待采购池展示用
	SpeedLimitMbps    int64      `bun:"speed_limit_mbps,notnull,default:0" json:"speed_limit_mbps"`
	ClientLimit       int64      `bun:"client_limit,notnull,default:0" json:"client_limit"`               // 0 = 不限
	TrafficResetAt    *time.Time `bun:"traffic_reset_at" json:"traffic_reset_at,omitempty"`               // 当前流量周期的到期/重置时间点 (方案B)
	CycleSeconds      int64      `bun:"cycle_seconds,notnull,default:0" json:"cycle_seconds"`             // 计费周期秒数 (如 30 天)
	CycleQuotaBytes   int64      `bun:"cycle_quota_bytes,notnull,default:0" json:"cycle_quota_bytes"`     // 每个周期的标准流量配额
	TrafficQuotaBytes int64      `bun:"traffic_quota_bytes,notnull,default:0" json:"traffic_quota_bytes"` // 0 = 不限
	TrafficUsedBytes  int64      `bun:"traffic_used_bytes,notnull,default:0" json:"traffic_used_bytes"`
	TrafficUpdatedAt  *time.Time `bun:"traffic_updated_at" json:"traffic_updated_at,omitempty"`
	CreatedAt         time.Time  `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt         time.Time  `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

func (g *AccessGrant) IsUsable(now time.Time) bool {
	return g != nil && g.Status == AccessGrantStatusActive &&
		(g.ExpiresAt == nil || g.ExpiresAt.After(now))
}

// AgentNode and the two binding/deployment models are control-plane state.
// They deliberately do not change User, Credential, or AccessGrant ownership.
type AgentNode struct {
	bun.BaseModel `bun:"table:agent_nodes"`

	ID                     string     `bun:"id,pk" json:"id"`
	Name                   string     `bun:"name,notnull" json:"name"`
	ControlTokenCiphertext *string    `bun:"control_token_ciphertext" json:"-"`
	Status                 string     `bun:"status,notnull,default:'offline'" json:"status"`
	TopologyConfig         string     `bun:"topology_config,notnull,default:'{}'" json:"topology_config"`
	ConfigRevision         string     `bun:"config_revision,notnull,default:'0'" json:"config_revision"`
	OverallStatus          string     `bun:"overall_status,notnull,default:'unknown'" json:"overall_status"`
	HealthDimensions       string     `bun:"health_dimensions,notnull,default:'{}'" json:"health_dimensions"`
	XrayStatus             string     `bun:"xray_status,notnull,default:'unknown'" json:"xray_status"`
	XrayUpdatedAt          *time.Time `bun:"xray_updated_at" json:"xray_updated_at,omitempty"`
	LastHeartbeatAt        *time.Time `bun:"last_heartbeat_at" json:"last_heartbeat_at,omitempty"`
	Metadata               string     `bun:"metadata,notnull,default:'{}'" json:"metadata"`
	CreatedAt              time.Time  `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt              time.Time  `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// AgentBootstrapToken is a short-lived, one-time credential used to enroll an
// xray-agent. The plaintext token is never persisted; only TokenHash is kept.
type AgentBootstrapToken struct {
	bun.BaseModel `bun:"table:agent_bootstrap_tokens"`

	ID                     string     `bun:"id,pk" json:"id"`
	AgentNodeID            string     `bun:"agent_node_id,notnull" json:"agent_node_id"`
	TokenHash              string     `bun:"token_hash,notnull,unique" json:"-"`
	TokenPrefix            string     `bun:"token_prefix,notnull" json:"token_prefix"`
	Status                 string     `bun:"status,notnull,default:'active'" json:"status"`
	ExpiresAt              time.Time  `bun:"expires_at,notnull" json:"expires_at"`
	ConsumedAt             *time.Time `bun:"consumed_at" json:"consumed_at,omitempty"`
	ConsumedIP             *string    `bun:"consumed_ip" json:"consumed_ip,omitempty"`
	CreatedBy              *string    `bun:"created_by" json:"created_by,omitempty"`
	InstallParams          string     `bun:"install_params,notnull,default:'{}'" json:"install_params"`
	IssuedControlTokenHash *string    `bun:"issued_control_token_hash" json:"-"`
	CreatedAt              time.Time  `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt              time.Time  `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// AgentHealthLog 记录四维巡检状态变更与异常明细（仅在状态变化时写入，保留 30 天）
type AgentHealthLog struct {
	bun.BaseModel `bun:"table:agent_health_logs"`

	ID            int64     `bun:"id,pk,autoincrement" json:"id"`
	AgentNodeID   string    `bun:"agent_node_id,notnull" json:"agent_node_id"`
	OverallStatus string    `bun:"overall_status,notnull" json:"overall_status"`
	Dimensions    string    `bun:"dimensions,notnull,default:'{}'" json:"dimensions"`
	Anomalies     string    `bun:"anomalies,notnull,default:'[]'" json:"anomalies"`
	AgentVersion  string    `bun:"agent_version" json:"agent_version"`
	XrayVersion   string    `bun:"xray_version" json:"xray_version"`
	Hostname      string    `bun:"hostname" json:"hostname"`
	ObservedAt    time.Time `bun:"observed_at,notnull" json:"observed_at"`
	CreatedAt     time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
}

type EndpointAgentBinding struct {
	bun.BaseModel `bun:"table:endpoint_agent_bindings"`
	EndpointID    int64      `bun:"endpoint_id,pk" json:"endpoint_id"`
	AgentNodeID   string     `bun:"agent_node_id,pk" json:"agent_node_id"`
	Status        string     `bun:"status,notnull,default:'active'" json:"status"`
	LastSyncAt    *time.Time `bun:"last_sync_at" json:"last_sync_at,omitempty"`
	LastError     *string    `bun:"last_error" json:"last_error,omitempty"`
	CreatedAt     time.Time  `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	VerificationStatus   string     `bun:"verification_status,notnull,default:'active'" json:"verification_status"`
	ClaimTokenHash       *string    `bun:"claim_token_hash" json:"-"`
	ClaimTokenExpiresAt  *time.Time `bun:"claim_token_expires_at" json:"claim_token_expires_at,omitempty"`
	VerifiedAt           *time.Time `bun:"verified_at" json:"verified_at,omitempty"`
	VerifiedBy           *string    `bun:"verified_by" json:"verified_by,omitempty"`
	LastVerifyError      *string    `bun:"last_verify_error" json:"last_verify_error,omitempty"`
}

const (
	VerificationStatusPending   = "pending"
	VerificationStatusVerifying = "verifying"
	VerificationStatusActive    = "active"
	VerificationStatusRejected  = "rejected"
	VerificationStatusExpired   = "expired"
	VerificationStatusLegacy    = "legacy"
	VerificationStatusVerified  = "verified"
)

const (
	EndpointVerificationPending  = "pending"
	EndpointVerificationVerified = "verified"
	EndpointVerificationRejected = "rejected"
	EndpointVerificationLegacy   = "legacy"
)

type CredentialDeployment struct {
	bun.BaseModel `bun:"table:credential_deployments"`
	CredentialID  string `bun:"credential_id,pk" json:"credential_id"`
	EndpointID    int64  `bun:"endpoint_id,pk" json:"endpoint_id"`
	AgentNodeID   string `bun:"agent_node_id,pk" json:"agent_node_id"`
	DesiredState  string `bun:"desired_state,notnull" json:"desired_state"`
	AppliedState  string `bun:"applied_state,notnull,default:'unknown'" json:"applied_state"`
	// Revision is a monotonic version (millisecond timestamp string) bumped on
	// every desired-state change. Used for incremental sync and conflict detection.
	Revision   string     `bun:"revision,notnull,default:'0'" json:"revision"`
	LastSyncAt *time.Time `bun:"last_sync_at" json:"last_sync_at,omitempty"`
	LastError  *string    `bun:"last_error" json:"last_error,omitempty"`
}

// AgentTrafficReport deduplicates traffic report_id values (idempotency, 24h TTL).
type AgentTrafficReport struct {
	bun.BaseModel `bun:"table:agent_traffic_reports"`
	ReportID      string    `bun:"report_id,pk" json:"report_id"`
	AgentNodeID   string    `bun:"agent_node_id,notnull" json:"agent_node_id"`
	CreatedAt     time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
}

// LegacyMigrationMap keeps the integer IDs needed to audit and replay an old
// SQLite import after canonical UUIDs have been assigned.
type LegacyMigrationMap struct {
	bun.BaseModel    `bun:"table:legacy_migration_map"`
	ID               int64     `bun:"id,pk,autoincrement" json:"id"`
	LegacyUserID     int64     `bun:"legacy_user_id,notnull" json:"legacy_user_id"`
	LegacyNodeID     *int64    `bun:"legacy_node_id" json:"legacy_node_id,omitempty"`
	LegacyEndpointID int64     `bun:"legacy_endpoint_id,notnull,unique" json:"legacy_endpoint_id"`
	CredentialID     string    `bun:"credential_id,notnull" json:"credential_id"`
	AccessGrantID    *string   `bun:"access_grant_id" json:"access_grant_id,omitempty"`
	Conflict         *string   `bun:"conflict" json:"conflict,omitempty"`
	CreatedAt        time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
}

// SubscriptionOperation provides idempotency for extend/quota operations
// keyed by Mall order_item_id (external_ref semantics, but for operations
// against an existing grant rather than grant creation).
type SubscriptionOperation struct {
	bun.BaseModel `bun:"table:subscription_operations"`

	ID          int64     `bun:"id,pk,autoincrement" json:"id"`
	OrderItemID string    `bun:"order_item_id,notnull,unique" json:"order_item_id"`
	GrantID     string    `bun:"grant_id,notnull" json:"grant_id"`
	Operation   string    `bun:"operation,notnull" json:"operation"` // extend | quota
	Result      string    `bun:"result,notnull,default:'{}'" json:"result"`
	CreatedAt   time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
}

// WebhookEvent 是 Noder→Mall 回调的外发箱。event_id 全局唯一（幂等键），
// Mall 侧按 eventId 去重 24h；Noder 保证 at-least-once 投递。
type WebhookEvent struct {
	bun.BaseModel `bun:"table:webhook_events"`

	ID              int64      `bun:"id,pk,autoincrement" json:"id"`
	EventID         string     `bun:"event_id,notnull,unique" json:"event_id"`
	EventType       string     `bun:"event_type,notnull" json:"event_type"` // subscription.delivered | provision_failed | exhausted | expired
	SubscriptionID  string     `bun:"subscription_id,notnull" json:"subscription_id"`
	ExternalOrderNo *string    `bun:"external_order_no" json:"external_order_no,omitempty"`
	Payload         string     `bun:"payload,notnull" json:"payload"`
	Status          string     `bun:"status,notnull,default:'pending'" json:"status"` // pending | sent | failed
	Attempts        int        `bun:"attempts,notnull,default:0" json:"attempts"`
	NextRetryAt     *time.Time `bun:"next_retry_at" json:"next_retry_at,omitempty"`
	LastError       *string    `bun:"last_error" json:"last_error,omitempty"`
	CreatedAt       time.Time  `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt       time.Time  `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// MallOrder 是 Mall 推送过来的"已支付待采购"订单事实（收件箱），
// 让 Noder 控制台能看到待履约订单并据此选点/录机/交付。
// 注意：这只是"事实"而非"命令"——Noder 不会因收到通知就自动发货，
// 交付动作仍由运维在控制台触发（/api/admin/subscriptions/deliver-to-order）。
type MallOrder struct {
	bun.BaseModel `bun:"table:mall_orders"`

	ExternalOrderNo   string     `bun:"external_order_no,pk" json:"external_order_no"`
	ExternalUserID    string     `bun:"external_user_id,notnull" json:"external_user_id"`
	PlanType          string     `bun:"plan_type,notnull,default:'exclusive'" json:"plan_type"`
	Country           *string    `bun:"country" json:"country,omitempty"`
	LandingGroup      *string    `bun:"landing_group" json:"landing_group,omitempty"`
	NodeRef           *string    `bun:"node_ref" json:"node_ref,omitempty"`
	ProductTitle      *string    `bun:"product_title" json:"product_title,omitempty"`
	DurationDays      int64      `bun:"duration_days,notnull" json:"duration_days"`
	TrafficLimitBytes int64      `bun:"traffic_limit_bytes,notnull,default:0" json:"traffic_limit_bytes"`
	SpeedLimitMbps    int64      `bun:"speed_limit_mbps,notnull,default:0" json:"speed_limit_mbps"`
	ClientLimit       int64      `bun:"client_limit,notnull,default:0" json:"client_limit"`
	Status            string     `bun:"status,notnull,default:'pending_procurement'" json:"status"`
	SubscriptionID    *string    `bun:"subscription_id" json:"subscription_id,omitempty"`
	EndpointCode      *string    `bun:"endpoint_code" json:"endpoint_code,omitempty"`
	RawPayload        string     `bun:"raw_payload,notnull,default:'{}'" json:"-"`
	NotifiedAt        time.Time  `bun:"notified_at,nullzero,notnull,default:current_timestamp" json:"notified_at"`
	DeliveredAt       *time.Time `bun:"delivered_at" json:"delivered_at,omitempty"`
	CreatedAt         time.Time  `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt         time.Time  `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// ServiceReleaseLog records delivery/release attempts and their execution result.
// Delivery actions now live only in the Noder admin console (X-Admin-Token):
// POST /api/admin/subscriptions/deliver-to-order and /{id}/deliver.
// Used for audit / troubleshooting manual fulfillment.
type ServiceReleaseLog struct {
	bun.BaseModel `bun:"table:service_release_logs"`

	ID              int64     `bun:"id,pk,autoincrement" json:"id"`
	SubscriptionID  string    `bun:"subscription_id,notnull" json:"subscription_id"`
	CredentialID    *string   `bun:"credential_id" json:"credential_id,omitempty"`
	EndpointID      int64     `bun:"endpoint_id,notnull" json:"endpoint_id"`
	ExternalRef     *string   `bun:"external_ref" json:"external_ref,omitempty"`
	CallerIP        string    `bun:"caller_ip,notnull" json:"caller_ip"`
	RequestID       *string   `bun:"request_id" json:"request_id,omitempty"`
	HttpStatus      int       `bun:"http_status,notnull" json:"http_status"`
	BusinessCode    int       `bun:"business_code,notnull" json:"business_code"`
	ErrorCode       *string   `bun:"error_code" json:"error_code,omitempty"`
	Message         *string   `bun:"message" json:"message,omitempty"`
	Delivered       bool      `bun:"delivered,notnull" json:"delivered"`
	DeploymentCount int       `bun:"deployment_count,notnull,default:0" json:"deployment_count"`
	AgentOnline     bool      `bun:"agent_online,notnull" json:"agent_online"`
	LatencyMs       int64     `bun:"latency_ms,notnull,default:0" json:"latency_ms"`
	CreatedAt       time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
}

// ServiceRequestLog records every Mall-side (/api/service) HTTP request for audit.
// Distinct from ServiceReleaseLog (delivery attempts per subscription): this is a
// generic HTTP access log — method/route/status/latency — so the console can answer
// "what did Mall call and what did we return". Path params holding user tokens
// ({token}) are never stored; only the chi route pattern plus non-secret
// identifiers ({id}, {nodeId}) are kept.
type ServiceRequestLog struct {
	bun.BaseModel `bun:"table:service_request_logs"`

	ID         int64     `bun:"id,pk,autoincrement" json:"id"`
	Method     string    `bun:"method,notnull" json:"method"`
	Route      string    `bun:"route,notnull" json:"route"`
	Resource   *string   `bun:"resource" json:"resource,omitempty"`
	CallerIP   string    `bun:"caller_ip,notnull" json:"caller_ip"`
	RequestID  *string   `bun:"request_id" json:"request_id,omitempty"`
	HttpStatus int       `bun:"http_status,notnull" json:"http_status"`
	LatencyMs    int64     `bun:"latency_ms,notnull,default:0" json:"latency_ms"`
	RequestBody  *string   `bun:"request_body" json:"request_body,omitempty"`
	ResponseBody *string   `bun:"response_body" json:"response_body,omitempty"`
	CreatedAt    time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
}

// RequestLog 统一请求审计日志：记录 Mall 入站、Agent 入站、Noder 出站三类请求。
// source: mall | agent | noder；direction: inbound | outbound。
type RequestLog struct {
	bun.BaseModel `bun:"table:request_logs"`

	ID           int64     `bun:"id,pk,autoincrement" json:"id"`
	Source       string    `bun:"source,notnull" json:"source"`       // mall | agent | noder
	Direction    string    `bun:"direction,notnull" json:"direction"` // inbound | outbound
	Method       string    `bun:"method,notnull" json:"method"`
	Route        string    `bun:"route,notnull" json:"route"`
	Resource     *string   `bun:"resource" json:"resource,omitempty"`
	CallerIP     string    `bun:"caller_ip,notnull" json:"caller_ip"`
	RequestID    *string   `bun:"request_id" json:"request_id,omitempty"`
	HttpStatus   int       `bun:"http_status,notnull" json:"http_status"`
	LatencyMs    int64     `bun:"latency_ms,notnull,default:0" json:"latency_ms"`
	RequestBody  *string   `bun:"request_body" json:"request_body,omitempty"`
	ResponseBody *string   `bun:"response_body" json:"response_body,omitempty"`
	CreatedAt    time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
}

// Endpoint 完整节点实体（入口节点 + 鉴权凭证 + 路由 Tag）
type Endpoint struct {
	bun.BaseModel `bun:"table:endpoint"`

	ID     int64  `bun:"id,pk,autoincrement" json:"id"`
	UserID int64  `bun:"user_id,notnull" json:"user_id"`
	User   *User  `bun:"rel:belongs-to,join:user_id=id" json:"-"`
	NodeID *int64 `bun:"node_id" json:"node_id"`
	Node   *Node  `bun:"rel:belongs-to,join:node_id=id" json:"node,omitempty"`

	Tag      string  `bun:"tag,notnull" json:"tag"`
	UUID     string  `bun:"uuid,notnull" json:"uuid"`
	Username *string `bun:"username" json:"username,omitempty"`
	Password *string `bun:"password" json:"password,omitempty"`
	Status   string  `bun:"status,notnull,default:'active'" json:"status"`
	Country  *string `bun:"country" json:"country,omitempty"`
	// Do not declare a Bun default here. Bun treats zero values on INSERT as
	// DEFAULT when the field has a SQL default, which turns an explicitly
	// disabled endpoint back on (the database default is true).
	IsActive  bool  `bun:"is_active,notnull" json:"is_active"`
	IsURLTest *bool `bun:"is_urltest,notnull,default:true" json:"is_urltest"`
	// Zero is a valid order. A Bun default would make multi-row inserts derive
	// the INSERT columns from the first row and drop later non-zero values.
	SortOrder int     `bun:"sort_order,notnull" json:"sort_order"`
	Remark    *string `bun:"remark" json:"remark,omitempty"`

	CreatedAt time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt time.Time `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// User 用户模型
type User struct {
	bun.BaseModel `bun:"table:user"`

	ID                 int64   `bun:"id,pk,autoincrement" json:"id"`
	ExternalID         *string `bun:"external_id,unique" json:"external_id,omitempty"`
	Name               string  `bun:"name,notnull" json:"name"`
	Token              string  `bun:"token,notnull,unique" json:"token"`
	IsActive           bool    `bun:"is_active,notnull,default:true" json:"is_active"`
	Status             string  `bun:"status,notnull,default:'active'" json:"status"`
	UUID               *string `bun:"uuid" json:"uuid,omitempty"`
	Password           *string `bun:"password" json:"password,omitempty"`
	PasswordHash       *string `bun:"password_hash" json:"-"`
	Remark             *string `bun:"remark" json:"remark,omitempty"`
	ConfigOverride     *string `bun:"config_override" json:"config_override,omitempty"`
	NodeOrder          *string `bun:"node_order" json:"node_order,omitempty"`
	TemplateBranchID   *int64  `bun:"template_branch_id" json:"template_branch_id,omitempty"`
	IndependentNodeIDs *string `bun:"independent_node_ids" json:"independent_node_ids,omitempty"`

	Endpoints []*Endpoint `bun:"rel:has-many,join:id=user_id" json:"endpoints,omitempty"`
	Nodes     []*Node     `bun:"m2m:usernodelink,join:User=Node" json:"-"`

	// 序列化时动态装配
	NodeIDs []int64 `bun:"-" json:"node_ids"`
}

func (u *User) GetIndependentNodeIDs() map[int64]bool {
	result := make(map[int64]bool)
	if u.IndependentNodeIDs == nil {
		return result
	}
	var ids []int64
	if json.Unmarshal([]byte(*u.IndependentNodeIDs), &ids) == nil {
		for _, id := range ids {
			result[id] = true
		}
	}
	return result
}

// GetSortedNodeIDs 返回该用户实际关联的、按 user.NodeOrder 优先排定的节点 ID 列表
func (u *User) GetSortedNodeIDs() []int64 {
	actualMap := make(map[int64]bool)
	for _, n := range u.Nodes {
		actualMap[n.ID] = true
	}

	var orderedList []int64
	if u.NodeOrder != nil && *u.NodeOrder != "" {
		var parsed []any
		if err := json.Unmarshal([]byte(*u.NodeOrder), &parsed); err == nil {
			for _, item := range parsed {
				switch v := item.(type) {
				case float64:
					orderedList = append(orderedList, int64(v))
				case string:
					if id, err := strconv.ParseInt(v, 10, 64); err == nil {
						orderedList = append(orderedList, id)
					}
				}
			}
		}
	}

	seen := make(map[int64]bool)
	var result []int64
	for _, id := range orderedList {
		if actualMap[id] && !seen[id] {
			result = append(result, id)
			seen[id] = true
		}
	}
	for _, n := range u.Nodes {
		if !seen[n.ID] {
			result = append(result, n.ID)
			seen[n.ID] = true
		}
	}
	return result
}

// GetActiveEndpoints 返回该用户已启用且对应物理入口节点也启用的端点列表（按 SortOrder 排序，排除 socks5 独立业务线）
func (u *User) GetActiveEndpoints() []*Endpoint {
	var res []*Endpoint
	for _, ep := range u.Endpoints {
		if ep.IsActive && ep.Node != nil && ep.Node.IsActive && ep.Node.Protocol != "socks5" {
			res = append(res, ep)
		}
	}
	sort.SliceStable(res, func(i, j int) bool {
		return res[i].SortOrder < res[j].SortOrder
	})
	return res
}

// DistFile 分发文件模型
type DistFile struct {
	bun.BaseModel `bun:"table:distfile"`

	ID           int64   `bun:"id,pk,autoincrement" json:"id"`
	Name         string  `bun:"name,notnull" json:"name"`
	FileType     string  `bun:"file_type,notnull" json:"file_type"` // apk | zip | text
	TemplateName *string `bun:"template_name" json:"template_name,omitempty"`
	OriginalName string  `bun:"original_name" json:"original_name"`
	StoredName   string  `bun:"stored_name,notnull" json:"stored_name"`
	DownloadName *string `bun:"download_name" json:"download_name,omitempty"`
	Size         int64   `bun:"size,notnull" json:"size"`
	IsActive     bool    `bun:"is_active,notnull,default:true" json:"is_active"`
	Remark       *string `bun:"remark" json:"remark,omitempty"`
	SourceURL    *string `bun:"source_url" json:"source_url,omitempty"`
	CachedAt     *string `bun:"cached_at" json:"cached_at,omitempty"`
	CreatedAt    string  `bun:"created_at" json:"created_at"`
}

// UserDownloadLog records a successful file download authenticated by a user token.
type UserDownloadLog struct {
	bun.BaseModel `bun:"table:user_download_log"`

	ID           int64     `bun:"id,pk,autoincrement" json:"id"`
	UserID       int64     `bun:"user_id,notnull" json:"user_id"`
	UserName     string    `bun:"user_name,notnull" json:"user_name"`
	FileID       int64     `bun:"file_id,notnull" json:"file_id"`
	FileName     string    `bun:"file_name,notnull" json:"file_name"`
	DownloadedAt time.Time `bun:"downloaded_at,nullzero,notnull,default:current_timestamp" json:"downloaded_at"`
}

// Template 模板模型
type Template struct {
	bun.BaseModel `bun:"table:template"`

	ID            int64     `bun:"id,pk,autoincrement" json:"id"`
	Target        string    `bun:"target,notnull" json:"target"` // sing-box | mihomo
	Name          string    `bun:"name,notnull" json:"name"`
	ContentFormat string    `bun:"content_format,notnull" json:"content_format"` // json | yaml
	Content       string    `bun:"content,notnull" json:"content"`
	Version       int       `bun:"version,notnull" json:"version"`
	UpdatedAt     time.Time `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// TemplateHistory 模板历史记录
type TemplateHistory struct {
	bun.BaseModel `bun:"table:templatehistory"`

	ID         int64     `bun:"id,pk,autoincrement" json:"id"`
	TemplateID int64     `bun:"template_id,notnull" json:"template_id"`
	Target     string    `bun:"target,notnull" json:"target"`
	Version    int       `bun:"version,notnull" json:"version"`
	Content    string    `bun:"content,notnull" json:"content"`
	Remark     string    `bun:"remark" json:"remark"`
	CreatedAt  time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
}

// TemplateBranch 模板分支（独立副本，创建后与原模板无关）
type TemplateBranch struct {
	bun.BaseModel `bun:"table:template_branch"`

	ID            int64     `bun:"id,pk,autoincrement" json:"id"`
	Name          string    `bun:"name,notnull" json:"name"`
	Target        string    `bun:"target,notnull" json:"target"`                 // sing-box | mihomo
	ContentFormat string    `bun:"content_format,notnull" json:"content_format"` // json | yaml
	Content       string    `bun:"content,notnull" json:"content"`
	Remark        *string   `bun:"remark" json:"remark,omitempty"`
	IsActive      bool      `bun:"is_active,default:true" json:"is_active"`
	CreatedAt     time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt     time.Time `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// AppSetting 全局设置模型
type AppSetting struct {
	bun.BaseModel `bun:"table:appsetting"`

	Key   string `bun:"key,pk" json:"key"`
	Value string `bun:"value,notnull" json:"value"`
}

// SingboxRelease sing-box 内核制品库（与 DistFile 独立，模板仍走 template 单一来源）。
// 首版仅 windows/amd64，stable/beta 双通道，内核公开匿名下载 + sha256 校验。
type SingboxRelease struct {
	bun.BaseModel `bun:"table:singbox_release"`

	ID         int64     `bun:"id,pk,autoincrement" json:"id"`
	Version    string    `bun:"version,notnull" json:"version"`
	Arch       string    `bun:"arch,notnull,default:'amd64'" json:"arch"`
	Platform   string    `bun:"platform,notnull,default:'windows'" json:"platform"`
	Channel    string    `bun:"channel,notnull,default:'stable'" json:"channel"`
	StoredName string    `bun:"stored_name,notnull" json:"-"`
	SHA256     string    `bun:"sha256,notnull" json:"sha256"`
	Size       int64     `bun:"size,notnull" json:"size"`
	IsActive   bool      `bun:"is_active,notnull,default:true" json:"is_active"`
	Remark     *string   `bun:"remark" json:"remark,omitempty"`
	CreatedAt  time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt  time.Time `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}

// XrayRelease xray 内核制品库（与 singbox_release 独立结构对等）。
// windows/amd64，stable/beta 双通道，内核公开匿名下载 + sha256 校验。
type XrayRelease struct {
	bun.BaseModel `bun:"table:xray_release"`

	ID         int64     `bun:"id,pk,autoincrement" json:"id"`
	Version    string    `bun:"version,notnull" json:"version"`
	Arch       string    `bun:"arch,notnull,default:'amd64'" json:"arch"`
	Platform   string    `bun:"platform,notnull,default:'windows'" json:"platform"`
	Channel    string    `bun:"channel,notnull,default:'stable'" json:"channel"`
	StoredName string    `bun:"stored_name,notnull" json:"-"`
	SHA256     string    `bun:"sha256,notnull" json:"sha256"`
	Size       int64     `bun:"size,notnull" json:"size"`
	IsActive   bool      `bun:"is_active,notnull,default:true" json:"is_active"`
	Remark     *string   `bun:"remark" json:"remark,omitempty"`
	CreatedAt  time.Time `bun:"created_at,nullzero,notnull,default:current_timestamp" json:"created_at"`
	UpdatedAt  time.Time `bun:"updated_at,nullzero,notnull,default:current_timestamp" json:"updated_at"`
}
