# Endpoint-Agent 绑定验证计划

> 日期: 2026-12-02
> 状态: Draft / 待评审
> 关联讨论: “先手动创建 Endpoint 再绑定 Agent，还是先让 Agent 注册再下发创建 Endpoint”
> 关联代码: `internal/handler/agents.go:619` `internal/handler/agent_install.go:148` `internal/handler/agent_sync.go:81` `internal/model/models.go:243` `migrations/001_refactor_domain.sql:89`

---

## 1. 背景与问题

当前绑定模型 `endpoint_agent_bindings (endpoint_id, agent_node_id) -> status=active` 是**纯声明式授权**，没有实机验证：

1. 管理员可在 `POST /api/agents/{id}/bindings` / `POST /api/endpoints/{id}/bindings` 任意将 Endpoint 与 Agent 绑定，Noder 不校验 Endpoint `server_address:server_port / inbound_tag` 是否与 Agent 真实监听一致。
2. `POST /api/agents/{id}/install-token` 在签发 bootstrap token 时若携带 `endpoints`，会直接在事务内写入 `status=active` 绑定 (`agent_install.go:268-275`)，此时 Agent 尚未完成 `exchange` 和首次 heartbeat。
3. `AgentHeartbeat` (`agent_sync.go:113-148`) 的 `projectInboundToEndpoint` 路径可在 `ready=true` 且 `endpoint_id<=0` 时**自动创建 Node 并写入 active 绑定**，属于隐式绑定。
4. 交付门禁 (`service_provision.go:393-424`, `service_subscription.go:41-46`) 仅检查“是否有 active 绑定 + Agent 是否 online”，不校验绑定是否经过实机确认。错误绑定会导致 `NO_AGENT_BINDING` / `delivered:false` 或更糟：流量发往不存在的 inbound。

用户提出的核心质疑成立：**如果 Endpoint IP/端口与 Agent 实际 inbound 对不上，绑定无约束。**

补充约束：

- `is_agentless=true` 或 `protocol=socks` 的 Endpoint 不需要 Agent (`docs/dev/agentless-endpoint-spec.md`)，本计划不改变其直通逻辑。
- `ENDPOINT_ALLOW_MULTI_AGENT=false` 默认一对一 (`config/config.go:43`)，验证流程需与该开关兼容。

---

## 2. 目标 / 非目标

### 目标

- 绑定从“管理员声明即生效”改为“声明 -> Agent 实机确认 -> 生效”两阶段。
- 明确区分 `advertised_address:advertised_port`（对外订阅下发的地址）与 `listen_address:listen_port`（Agent 本机监听），支持 NAT/端口映射/域名前置场景。
- 阻塞错误绑定进入交付，不自动创建或激活未验证的绑定。
- 存量错误绑定可被识别、告警、可修复，不静默参与 `GET /api/service/endpoints` 和 `provision/assign` 调度。

### 非目标

- 不引入 Noder 主动拨号 Agent（保持 Agent 主动建连模型 `docs/attach-agent.md §3`）。
- 不改变 `is_agentless` 节点的免绑定放行路径。
- 不在此计划内重做多 Agent 共享 Endpoint 的 HA 调度，仅保证验证开关与之正交。

---

## 3. 方案对比

### 方案 A: 先手动创建 Endpoint，再由管理员绑定 Agent（现状）

- 优点：符合现有运维心智，Endpoint 作为业务实体先存在。
- 缺点：无约束绑定，IP/端口 mismatch 无法被发现；`install-token` 时提前写 active 放大了风险。

### 方案 B: Agent 先注册，Noder 再向 Agent 下发创建 Endpoint

- 优点：Endpoint 元数据来源于 Agent 上报的真实 inbound，保证一致性。
- 缺点：业务侧（采购/销售）需要先有机器才能建 Endpoint，流程倒置；人工专线/域名前置场景无法表达。

### 推荐：A+B 融合 - 意图与验证分离

- **Endpoint 可以先创建，但只能创建为“意图/intent”**，`status=pending_verification`，不参与交付。
- **绑定可以先声明，但只能为 `pending`/`verifying`**，需 Agent 持一次性 `claim_token` 回执确认后才转 `active`。
- **Agent 先注册**，Noder 通过 `bootstrap/exchange` 下发待验证列表，Agent 逐个 `claim` 并上报 `listen` / `config_hash` / `ready`。

> 一句话：**业务意图先行，实机验证后置；验证之前不生效。**

---

## 4. 详细设计

### 4.1 状态机

**Endpoint (`node`) 新增状态：**

```
pending_verification -> active
                    \-> rejected
active -> disabled (现有)
```

- 新建 Endpoint 默认 `pending_verification`（`is_agentless=true` 除外，直接 `active`）。
- 仅 `active` 的 Endpoint 可被 `GET /api/service/endpoints` 标记为可交付候选、`provision`/`assign` 调度。

**Binding (`endpoint_agent_bindings`) 新增状态：**

```
pending -> verifying -> active
                 \---> rejected / expired
active -> disabled (解绑)
```

- `pending`: 管理员声明，未下发。
- `verifying`: 已下发给 Agent，等待 heartbeat/claim 回执。
- `active`: Agent 已用 claim_token 确认，且通过校验。
- 新增字段见 4.3。

交付门禁改为：仅 `endpoint.status=active AND binding.status=active AND isAgentOnlineForEndpoint==true` 才放行。

### 4.2 流程

```
1. 创建 Agent (POST /api/agents) -> offline, 无绑定
2. 创建 Endpoint (POST /api/nodes) -> pending_verification, 含 advertised_address/port, inbound_tag, network_mode
3. 声明绑定 (POST /api/agents/{id}/bindings) -> pending, 生成 claim_token (hash 落库, 明文仅返回一次)
4. 签发 install-token (POST /api/agents/{id}/install-token) 携带待验证 endpoint 列表，不再直接写 active
5. Agent 安装 -> POST /api/agent/bootstrap/exchange -> 获得 claim_token 列表 + endpoint 意图
6. Agent 本地创建/校验 inbound -> POST /api/agent/v1/heartbeat {endpoints:[{claim_token, inbound_tag, listen_addr, listen_port, config_hash, ready}]}
   或新增 POST /api/agent/v1/bindings/claim
7. Noder 校验：
   - claim_token 匹配且未过期
   - inbound_tag 匹配
   - network_mode 规则通过 (见 4.4)
   - Agent 已在线且 xray_status=online (可选宽松：允许先 verifying，xray 上线后自动转 active)
8. 校验通过 -> binding=active, endpoint=active, 记录 last_verified_at
9. 校验失败 -> binding=rejected, endpoint 保持 pending_verification, 返回可观测错误
```

Heartbeat 的 `projectInboundToEndpoint` 自动创建路径**降级为仅创建 pending 意图**，不再自动 active。

### 4.3 数据模型变更

**`node` 表：**

```sql
ALTER TABLE node ADD COLUMN network_mode TEXT NOT NULL DEFAULT 'direct'
  CHECK (network_mode IN ('direct','nat','proxy','load_balancer'));
ALTER TABLE node ADD COLUMN advertised_address TEXT; -- 为空则默认 server_address
ALTER TABLE node ADD COLUMN advertised_port INTEGER;
ALTER TABLE node ADD COLUMN listen_address TEXT;
ALTER TABLE node ADD COLUMN listen_port INTEGER;
-- status 扩展 pending_verification (或新增 verification_status 列，避免与 is_active 语义混淆)
ALTER TABLE node ADD COLUMN verification_status TEXT NOT NULL DEFAULT 'pending'
  CHECK (verification_status IN ('pending','verified','rejected'));
ALTER TABLE node ADD COLUMN last_verified_at TIMESTAMPTZ;
```

**`endpoint_agent_bindings` 表：**

```sql
ALTER TABLE endpoint_agent_bindings ADD COLUMN verification_status TEXT NOT NULL DEFAULT 'pending'
  CHECK (verification_status IN ('pending','verifying','active','rejected','expired'));
ALTER TABLE endpoint_agent_bindings ADD COLUMN claim_token_hash TEXT;
ALTER TABLE endpoint_agent_bindings ADD COLUMN claim_token_expires_at TIMESTAMPTZ;
ALTER TABLE endpoint_agent_bindings ADD COLUMN verified_at TIMESTAMPTZ;
ALTER TABLE endpoint_agent_bindings ADD COLUMN verified_by TEXT; -- agent_id 冗余
ALTER TABLE endpoint_agent_bindings ADD COLUMN last_verify_error TEXT;
-- 兼容：status 保留为 active/disabled, verification_status 决定是否参与调度
```

**`agent_bootstrap_tokens.install_params` 扩展：** `endpoints[].claim_token` 明文仅在 exchange 响应中下发，不持久化明文。

### 4.4 校验规则（IP/端口 mismatch 的分级处理）

| network_mode | 校验 | 示例 |
|---|---|---|
| `direct` | `advertised_address == listen_address` 且 `advertised_port == listen_port` (允许 0.0.0.0 监听时匹配任意本机 IP) | 裸金属直接暴露 |
| `nat` | 仅校验 `listen_port` 与 `advertised_port` 的映射关系需显式声明，IP 不强制相等；需记录 `nat_mapping: {external:ip:port -> internal:port}` | 家宽/云 NAT |
| `proxy` / `load_balancer` | 不校验 IP/端口相等，仅校验 `inbound_tag` + `config_hash` + Agent 存活；要求管理员填写 `front_address` | 域名+CDN/四层 LB |

校验失败时不静默 active，写入 `last_verify_error` 并通过 `GET /api/endpoints/{id}/bindings` 和 `GET /api/service/endpoints` 的 `verification_status` 暴露。

调度侧 (`service_provision.go:393`) 增加分支：

```go
if !isAgentless && (endpoint.VerificationStatus != "verified" || binding.VerificationStatus != "active") {
  // 视为 NO_AGENT_BINDING，等同无可用绑定
}
```

### 4.5 接口变更

**Admin：**

- `POST /api/agents/{id}/bindings` / `POST /api/endpoints/{id}/bindings` 返回 `verification_status=pending` + `claim_token` (仅一次)，不再直接 `active`。
- 新增 `POST /api/agents/{id}/bindings/{endpointId}/verify` (手动触发重新下发) 和 `POST /api/endpoints/{id}/verify` (查询验证状态)。
- `GET /api/agents/{id}/bindings` / `GET /api/endpoints/{id}/bindings` 增加 `verification_status`, `verified_at`, `last_verify_error`。
- `GET /api/service/endpoints` 增加 `verification_status` / `is_verified` 字段，`binding_count` 仅统计 `verified active`。

**Agent：**

- `POST /api/agent/v1/heartbeat` 扩展 `endpoints[].claim_token`, `listen_addr`, `listen_port`, `config_hash`。
- 或新增 `POST /api/agent/v1/bindings/claim` 专用于绑定确认，保持 heartbeat 幂等。
- `GET /api/agent/v1/config` 下发待验证 endpoint 意图列表。

**兼容：** 存量 `active` 绑定在迁移后标记为 `verification_status=legacy`，后台任务告警并要求在 N 天内完成一次 Agent 回执，否则自动降级为 `pending`（可配置）。

### 4.6 前端

- Endpoint 列表增加“待验证/已验证/验证失败”徽标，失败时展示 `last_verify_error`。
- 绑定操作后展示 `claim_token` 复制提示 + “等待 Agent 确认”空状态。
- `is_agentless` 节点不展示验证流程。

---

## 5. 存量数据与迁移

1. 新增列默认 `pending`，存量 `node` 且 `is_agentless=false` 且已有 `active` 绑定的，迁移脚本置 `verification_status=legacy`。
2. 提供一次性校验任务：对 `legacy` 绑定检查最近 90s heartbeat 中是否有对应 `inbound_tag` 的 `ready` 上报，有则自动转 `verified/active`，无则保持 `legacy` 并在管理台提示“需重新验证”。
3. `projectInboundToEndpoint` 历史自动创建的 Node 需审计 `server_address` 是否为 `hostname` 回退值 (`127.0.0.1`)，此类标记为 `rejected` 需人工修正。

---

## 6. 验证与回归

- **单元：** `agents_test.go:162` 绑定流、`agent_sync_test.go:68` heartbeat、`agent_install_test.go:35` bootstrap 交换，增加 pending->verifying->active 转换用例；`isAgentOnlineForEndpoint` 增加 verification_status 过滤用例。
- **契约：** `GET /api/service/endpoints` 无验证绑定的 Endpoint 不计入 `binding_count`；`provision` 无验证绑定返回 `no_binding` + `NO_AGENT_BINDING`。
- **E2E：** 真实 Agent 容器：创建 pending Endpoint -> 声明绑定 -> Agent heartbeat claim -> 验证通过 -> `deliver` 成功；NAT/Proxy 模式分别回归。
- **回归：** `is_agentless` 节点不受影响；`ENDPOINT_ALLOW_MULTI_AGENT` 开启时多绑定各自独立验证。

---

## 7. 实施里程碑

| 阶段 | 内容 | 产出 |
|---|---|---|
| M1 | 模型与迁移：新增列、状态机、兼容 legacy 标记 | migration, `model/models.go` |
| M2 | Admin 绑定改 pending + claim_token 签发 | `agents.go`, `agent_install.go` |
| M3 | Agent claim/heartbeat 校验 + endpoint 激活 | `agent_sync.go`, `projectInboundToEndpoint` 降级 |
| M4 | 交付门禁与查询接口过滤 | `service_provision.go`, `service_endpoints.go`, `service_subscription.go` |
| M5 | 前端验证状态展示 + 运维工具/告警 | `web/src/views/EndpointsView.vue`, `AgentsView.vue` |
| M6 | 存量审计脚本 + 文档更新 | `docs/spec/*`, 本计划转为执行记录 |

---

## 8. 风险与取舍

- **风险：** 存量一键 active 需运营配合重新验证，短期增加操作成本。缓解：`legacy` 宽限期 + 批量验证。
- **取舍：** 不做 Noder 主动探测 Agent 端口可达性（NAT 后不可达），验证以 Agent 自证 + claim_token 为准，信任边界清晰。
- **回滚：** 保留 `status=active` 列，`verification_status` 过滤可通过 feature flag 关闭，快速回退到旧调度逻辑。

---
## 已决策 
- [ ] `pending_verification`是独立 `verification_status` 列（避免与 `is_active` 混淆）。
- claim_token TTL 默认值（建议 30 分钟，复用 `bootstrapTokenTTLDefault=15m` 的延长版）。
---

## 10. 参考

- `docs/attach-agent.md` - Agent 职责与期望状态模型
- `docs/dev/noder-endpoint-binding-spec.md` - 当前可交付 Endpoint 查询契约
- `docs/dev/agentless-endpoint-spec.md` - 免 Agent 放行契约
- `docs/spec/domain_model_er.md` - 域模型
