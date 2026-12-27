// 与后端 API 对齐的 TypeScript 类型定义

export interface Node {
  id: number
  tag: string
  endpoint_code?: string | null
  status?: string
  node_name?: string | null
  protocol: 'tuic' | 'vless' | 'anytls'
  inbound_tag?: string | null
  server_address: string
  server_port: number
  method?: string | null
  security?: string | null
  sni?: string | null
  transport_type?: 'direct' | 'http' | 'ws' | 'quic' | 'grpc' | 'httpupgrade' | 'xhttp' | string | null
  path?: string | null
  is_active: boolean
  is_agentless?: boolean
  public_key?: string | null
  short_id?: string | null
  fingerprint?: string | null
  flow?: string | null
  congestion_control?: string | null
  remark?: string | null
  network_mode?: 'direct' | 'nat' | 'proxy' | 'load_balancer' | string | null
  advertised_address?: string | null
  advertised_port?: number | null
  listen_address?: string | null
  listen_port?: number | null
  verification_status?: 'pending' | 'verified' | 'rejected' | 'legacy' | string | null
  last_verified_at?: string | null
}

export interface Agent {
  id: string
  name: string
  status: 'online' | 'offline' | 'disabled'
  state?: 'online' | 'xray_offline' | 'offline' | 'disabled'
  last_heartbeat_at?: string | null
  is_online: boolean
  xray_status?: string | null
  xray_online?: boolean
  xray_updated_at?: string | null
  metadata: string
  binding_count: number
  config_revision?: string
  applied_config_revision?: string
  last_config_error?: string
  config_status?: 'synced' | 'pending' | 'error' | string
  xray_version?: string
  public_ip?: string
  system_stats?: string
  topology_config?: string
  created_at: string
  updated_at: string
}

export interface AgentCommand {
  id: string
  agent_node_id: string
  action: string
  payload: string
  status: 'pending' | 'succeeded' | 'failed' | string
  output: string
  error: string
  created_at: string
  completed_at?: string | null
}

export interface RealityKeypair {
  private_key: string
  public_key: string
  short_ids: string[]
}

export interface AgentBinding {
  endpoint_id: number
  endpoint_tag: string
  endpoint_name: string
  protocol: string
  is_active: boolean
  status: string
  verification_status?: string | null
  verified_at?: string | null
  last_sync_at?: string | null
  last_error?: string | null
  last_verify_error?: string | null
  claim_token?: string | null
  claim_token_expires_at?: string | null
}

export interface AgentInstallToken {
  id?: string
  bootstrap_id?: string
  token_prefix: string
  status: string
  expires_at: string
  consumed_at?: string | null
  consumed_ip?: string | null
  command?: string
  command_url?: string
  script_url?: string
}

export interface EndpointBinding {
  agent_id: string
  agent_name: string
  agent_status: string
  state?: string
  is_online: boolean
  xray_status?: string | null
  xray_online?: boolean
  xray_updated_at?: string | null
  last_heartbeat_at?: string | null
  status: string
  verification_status?: string | null
  verified_at?: string | null
  last_sync_at?: string | null
  last_error?: string | null
  last_verify_error?: string | null
}

export interface Endpoint {
  id?: number
  grant_id?: string
  user_id?: number
  node_id: number
  tag: string
  uuid: string
  password?: string | null
  is_active?: boolean
  is_urltest?: boolean
  sort_order?: number
  remark?: string | null
  node?: Node
}

// 用户基础信息。凭证材料（uuid/密码）已收口到 Credential 正表、
// 端点绑定收口到 AccessGrant：列表接口的 endpoints 是 Grant 的只读投影
// （每条带 grant_id 与所属凭证的 uuid/password），不再有用户级 uuid/password。
// is_active 为后端预留的整户熔断字段（见 docs/user-status.md）：API 仍返回，
// 前端不展示、不消费。
export interface User {
  id: number
  name: string
  token: string
  is_active: boolean
  remark?: string | null
  config_override?: string | null
  node_ids: number[]
  endpoints?: Endpoint[]
  template_branch_id?: number | null
  download_count: number
  last_download_at?: string | null
}

export interface TemplateBranch {
  id: number
  name: string
  target: string
  content_format: string
  content: string
  remark?: string | null
  is_active: boolean
  created_at: string
  updated_at: string
}

export interface Template {
  id: number
  name: string
  target: string
  content_format: string
  content: string
  version: number
  updated_at: string
}

export interface TemplateHistory {
  id: number
  template_id: number
  target: string
  version: number
  content: string
  remark?: string
  created_at: string
}

export interface UserDownload {
  id: number
  file_id: number
  file_name: string
  downloaded_at: string
}

// 正表凭证（credentials）：商城单每单一个，手工开户经 credential_mode=new 建一个。
// password 不下发（后端 json:"-"），编辑时只能填新值覆盖。
export interface Credential {
  id: string
  user_id: number
  scheme: string
  display_name?: string | null
  uuid_value?: string | null
  username?: string | null
  status: string
  is_default?: boolean
  expires_at?: string | null
  revoked_at?: string | null
  created_at: string
  updated_at: string
}

// 正表授权（access_grants）：用户×节点的授权，挂过期/流量/订单归属。
export interface AccessGrant {
  id: string
  user_id: number
  endpoint_id: number
  credential_id: string
  endpoint?: Node | null
  display_name?: string | null
  tag_override?: string | null
  status: string
  format?: string | null
  is_urltest: boolean
  sort_order: number
  remark?: string | null
  delivered_at?: string | null
  starts_at?: string | null
  expires_at?: string | null
  plan_type?: string | null
  speed_limit_mbps: number
  client_limit: number
  traffic_reset_at?: string | null
  cycle_seconds: number
  cycle_quota_bytes: number
  traffic_quota_bytes: number
  traffic_used_bytes: number
  created_at: string
  updated_at: string
}

export interface CredentialRotateResult extends Credential {
  affected_grant_ids?: string[]
  affected_endpoint_ids?: number[]
}

// 独立创建凭证（无入口机）：建 pending_binding 孤立凭证，后续经 existing 模式绑接入点。
// email 可手输（含 @）；留空由后端生成 c_<credential_id>@manual。uuid/username/password 可选自动生成。
export interface CredentialCreateInput {
  user_id: number
  scheme: 'vless' | 'tuic' | 'socks'
  email?: string
  uuid_value?: string
  username?: string
  password?: string
}

export interface CredentialDeploymentView {
  credentialId: string
  endpointId: number
  endpointTag?: string
  agentNodeId: string
  agentName?: string
  desiredState: string
  appliedState: string
  revision: string
  lastSyncAt?: string | null
  lastError?: string | null
  agentOnline: boolean
  xrayOnline: boolean
  agentState: string
}

export interface AccessGrantCreateInput {
  user_id: number
  endpoint_id: number
  // 现有凭证绑定模式（默认）：必填 credential_id。
  credential_id?: string
  // 原子开户模式："new" 新建凭证并绑定（credential_id 必须留空）；
  // uuid_value/username/password 可选，缺省按端点协议自动生成。
  credential_mode?: 'existing' | 'new'
  uuid_value?: string
  username?: string
  password?: string
  status?: string
  display_name?: string | null
  remark?: string | null
  starts_at?: string | null
  expires_at?: string | null
  traffic_reset_at?: string | null
  cycle_seconds?: number
  cycle_quota_bytes?: number
  traffic_quota_bytes?: number
  speed_limit_mbps?: number
  client_limit?: number
  plan_type?: string | null
}

export interface AccessGrantUpdateInput {
  status?: string
  display_name?: string | null
  remark?: string | null
  starts_at?: string | null
  clear_starts_at?: boolean
  expires_at?: string | null
  clear_expires_at?: boolean
  traffic_reset_at?: string | null
  clear_traffic_reset_at?: boolean
  cycle_seconds?: number
  cycle_quota_bytes?: number
  traffic_quota_bytes?: number
  traffic_used_bytes?: number
  reset_traffic?: boolean
  speed_limit_mbps?: number
  client_limit?: number
  plan_type?: string | null
}

export interface CredentialGrantView {
  id: string
  endpointId: number
  endpointTag?: string
  displayName?: string | null
  status: string
  format?: string | null
  remark?: string | null
  startsAt?: string | null
  expiresAt?: string | null
  trafficResetAt?: string | null
  cycleSeconds: number
  cycleQuotaBytes: number
  trafficQuotaBytes: number
  trafficUsedBytes: number
  trafficUpdatedAt?: string | null
  speedLimitMbps: number
  clientLimit: number
  planType?: string | null
  // 商城订单引用；空/缺失 = 手工开通。
  externalRef?: string | null
}

export interface CredentialTargetAgentView {
  endpointId: number
  endpointTag?: string
  agentNodeId: string
  agentName?: string
  agentOnline: boolean
  agentState: string
}

export interface CredentialOverview {
  credentialId: string
  scheme: string
  displayName?: string | null
  uuidValue?: string | null
  username?: string | null
  status: string
  revokedAt?: string | null
  expiresAt?: string | null
  desiredState: string
  appliedState: string
  agentOnline: boolean
  endpointBound: boolean
  combinedState: string
  grants?: CredentialGrantView[]
  deployments?: CredentialDeploymentView[]
  targetAgents?: CredentialTargetAgentView[]
}

export interface AgentDeploymentView {
  credential_id: string
  credential_name?: string | null
  username?: string | null
  credential_status: string
  endpoint_id: number
  endpoint_tag?: string
  agent_node_id: string
  desired_state: string
  applied_state: string
  revision: string
  last_sync_at?: string | null
  last_error?: string | null
  grant_id?: string | null
  grant_status?: string | null
  grant_expires_at?: string | null
  agent_online: boolean
  xray_online: boolean
  agent_state: string
  online: boolean
}

export type FileType = 'apk' | 'zip' | 'text'

export interface DistFile {
  id: number
  name: string
  file_type: FileType
  template_name?: string | null
  original_name: string
  download_name?: string | null
  size: number
  is_active: boolean
  remark?: string | null
  source_url?: string | null
  cached_at?: string | null
  created_at: string
}

export type SingboxChannel = 'stable' | 'beta'

export interface SingboxRelease {
  id: number
  version: string
  arch: string
  platform: string
  channel: SingboxChannel
  sha256: string
  size: number
  is_active: boolean
  remark?: string | null
  created_at: string
  updated_at: string
}

export type XrayRelease = SingboxRelease

export interface ServiceReleaseLog {
  id: number
  subscription_id: string
  credential_id?: string | null
  endpoint_id: number
  external_ref?: string | null
  caller_ip: string
  request_id?: string | null
  http_status: number
  business_code: number
  error_code?: string | null
  message?: string | null
  delivered: boolean
  deployment_count: number
  agent_online: boolean
  latency_ms: number
  created_at: string
}

export interface ServiceReleaseLogPage {
  items: ServiceReleaseLog[]
  total: number
  page: number
  limit: number
  page_size: number
  total_pages: number
}

export interface ServiceReleaseLogStats {
  total: number
  success: number
  binding_missing: number
  not_found: number
  delivered: number
  agent_offline: number
}

// Mall 侧全量请求审计（service_request_logs）：/api/service/* 的 HTTP 层记录。
export interface ServiceRequestLog {
  id: number
  method: string
  route: string
  resource?: string | null
  caller_ip: string
  request_id?: string | null
  http_status: number
  latency_ms: number
  request_body?: string | null
  response_body?: string | null
  created_at: string
}

export interface ServiceRequestLogPage {
  items: ServiceRequestLog[]
  total: number
  page: number
  limit: number
  total_pages: number
}

export interface ServiceRequestLogStats {
  total: number
  success_2xx: number
  client_4xx: number
  server_5xx: number
}

// 统一请求审计日志（request_logs）：Mall 入站、Agent 入站、Noder 出站。
export interface RequestLog {
  id: number
  source: 'mall' | 'agent' | 'noder'
  direction: 'inbound' | 'outbound'
  method: string
  route: string
  resource?: string | null
  caller_ip: string
  request_id?: string | null
  http_status: number
  latency_ms: number
  request_body?: string | null
  response_body?: string | null
  created_at: string
}

export interface RequestLogPage {
  items: RequestLog[]
  total: number
  page: number
  limit: number
  total_pages: number
}

export interface RequestLogStats {
  total: number
  mall_in: number
  agent_in: number
  noder_out: number
  success_2xx: number
  client_4xx: number
  server_5xx: number
}

// Noder→Mall 回调外发箱（webhook_events），放行日志看不到的另一半。
export interface WebhookEvent {
  id: number
  event_id: string
  event_type: 'subscription.delivered' | 'subscription.provision_failed' | 'subscription.exhausted' | 'subscription.expired' | string
  subscription_id: string
  external_order_no?: string | null
  status: 'pending' | 'retry' | 'sent' | 'failed'
  attempts: number
  next_retry_at?: string | null
  last_error?: string | null
  created_at: string
  updated_at: string
  payload?: string
}

export interface WebhookEventPage {
  items: WebhookEvent[]
  total: number
  page: number
  limit: number
  total_pages: number
}

export interface WebhookEventStats {
  total: number
  pending: number
  retry: number
  sent: number
  failed: number
}

// 待采购池：access_grants WHERE status=pending_procurement（onDemand 占位）。
export interface PendingSubscription {
  subscriptionId: string
  externalOrderNo: string
  externalUserId: string
  country: string
  countryCode?: string
  landingGroup?: string
  nodeRef?: string
  productTitle?: string
  planType: string
  durationDays: number
  trafficLimitBytes: number
  waitingSeconds: number
  createdAt: string
}

export interface PendingSubscriptionPage {
  items: PendingSubscription[]
  total: number
  page: number
  limit: number
  total_pages: number
}

// 等待 Agent 派发：access_grants status=pending 且有期望部署（deferred 分支）。
export interface DispatchAgentInfo {
  agentId: string
  agentName: string
  agentOnline: boolean
  lastHeartbeatAt?: string | null
}

export interface AwaitingDispatchSubscription {
  subscriptionId: string
  externalOrderNo: string
  externalUserId: string
  country: string
  countryCode?: string
  landingGroup?: string
  nodeRef?: string
  productTitle?: string
  planType: string
  durationDays: number
  trafficLimitBytes: number
  waitingSeconds: number
  createdAt: string
  endpointId?: string
  endpointName?: string
  agentOnline?: boolean
  agents: DispatchAgentInfo[]
  appliedState?: string
  lastError?: string
  stalled?: boolean
}

export interface AwaitingDispatchPage {
  items: AwaitingDispatchSubscription[]
  total: number
  page: number
  limit: number
  total_pages: number
}

// 等待派发汇总（侧边栏徽标轮询用）：总数 / agent 离线卡单数 / 超时数 / 部署失败数。
export interface AwaitingDispatchStats {
  total: number
  agent_offline: number
  stalled: number
  failed: number
}

export interface SubNodeItem {
  id: number
  node_name: string
  protocol: string
  server_address: string
  server_port: number
  outbound: Record<string, unknown>
}
