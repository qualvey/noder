# Noder Endpoint 与 Agent 绑定查询契约

> 状态：已实现（Noder `/api/service/endpoints`）
> 用途：供 Mall 等服务调用方读取可交付 Endpoint 及其 Agent 绑定状态。

## 1. 接口

```http
GET /api/service/endpoints
X-Service-Token: <token>
Accept: application/json
```

- 使用 Noder 的服务端鉴权；`token` 必须与 `mall_service_secret`（或部署配置中的服务密钥）一致。
- 缺少或错误的 Token 返回 HTTP `401`。
- 接口只读，不返回 UUID、密码、服务端配置等凭证或敏感字段。
- Endpoint 指 Noder 的 `node` 记录，其 `endpoint_code` 用于 `POST /api/service/subscriptions/provision`
  的 `endpointId`（默认编码/纯数字 ID/语义编码三形态）及控制台 `deliver-to-order`/`assign` 选点。

## 2. 成功响应

HTTP `200`：

```json
{
  "code": 200,
  "data": [
    {
      "id": 1,
      "tag": "tuic-01",
      "node_name": "TUIC 高速专线 01",
      "protocol": "tuic",
      "is_active": true,
      "status": "active",
      "binding_count": 0,
      "bound_agents": []
    },
    {
      "id": 2,
      "tag": "vless-02",
      "node_name": "VLESS REALITY 专线 02",
      "protocol": "vless",
      "is_active": true,
      "status": "active",
      "binding_count": 1,
      "bound_agents": [
        {
          "id": "ag_hk_01",
          "name": "香港线路机 01",
          "status": "online"
        }
      ]
    }
  ]
}
```

没有 Endpoint 时，`data` 返回空数组，不返回 `null`。列表应包含启用与停用的 Endpoint，便于调用方识别并排查不可用项。

| 字段 | 类型 | 定义 |
|---|---|---|
| `id` | integer | Noder Endpoint ID，对应 `node.id`。 |
| `tag` | string | Endpoint 的稳定标识，对应 `node.tag`。 |
| `node_name` | string | 展示名称，对应 `node.node_name`。 |
| `protocol` | string | 节点协议，如 `vless`、`tuic`。 |
| `is_active` | boolean | 管理开关，对应 `node.is_active`。 |
| `status` | string | Endpoint 生命周期状态，对应 `node.status`；可交付状态为 `active`。 |
| `binding_count` | integer | 此 Endpoint 上 `status=active` 的绑定记录数。它统计绑定关系，不代表 Agent 当前在线。 |
| `bound_agents` | array | 对应的 active binding 列表；无 active binding 时为空数组。 |
| `bound_agents[].id` | string | Agent ID，对应 `agent_nodes.id`。 |
| `bound_agents[].name` | string | Agent 名称，对应 `agent_nodes.name`。 |
| `bound_agents[].status` | string | Agent 当前状态，例如 `online`、`offline` 或 `disabled`。离线 Agent 仍可能有 active binding。 |

`binding_count` 应与 `bound_agents.length` 一致。列表不暴露绑定错误详情、控制 Token 或心跳时间。建议按 Endpoint 的 `sort_order`、再按 `id` 升序返回，保证结果稳定。

## 3. 判断是否可用于 landing 放行

查询方不得仅凭 `is_active=true` 判断 landing 已就绪。至少应检查：

1. Endpoint `is_active=true` 且 `status=active`；
2. `binding_count > 0`；
3. 至少一个绑定 Agent 的 `status=online`。

上述结果是查询时的快照，不保证后续放行一定成功。最终状态以控制台 `POST /api/admin/subscriptions/{id}/deliver`（待采购池为 `POST /api/admin/subscriptions/{id}/assign`）为准；绑定在查询后被移除时，放行仍可能返回 `40902`（无绑定内转交付则 `active` + `provision_failed`）。Agent 健康还应以 Noder 的在线判定为准（当前在线判定基于近 90 秒心跳），不应只信任调用方缓存。

## 4. 错误响应约定

| HTTP | JSON `code` / `error` | 含义 |
|---|---|---|
| `401` | `401` / `UNAUTHORIZED` | 服务 Token 缺失或无效。 |
| `500` | `500` / `INTERNAL_ERROR` | 查询失败；调用方可按自身重试策略处理。 |

Endpoint 列表查询成功但没有匹配项时仍返回 `200` 和空数组。不得将数据库查询失败伪装成空列表。

## 5. 方案 B：自动选择 Endpoint（已落地为 `onDemand` 吃空单 + `assign` 内转交付）

`provision` 允许 `endpointId` 为空 + `onDemand:true`（建 `pending_procurement` 占位，
待控制台 `POST /api/admin/subscriptions/{id}/assign` 选点交付；`country` 透存供待采购池展示）：

```json
{
  "externalUserId": "mall-user-123",
  "externalOrderNo": "order-item-456",
  "endpointId": "",
  "onDemand": true,
  "country": "HK",
  "planType": "exclusive",
  "durationDays": 30,
  "trafficLimitBytes": 107374182400
}
```

### 5.1 候选池与调度

`onDemand:true` 空端点表示由运维后续在待采购池调度，不是 ID 为 0 的真实 Endpoint。运维在控制台按 `country`/`planType`/等待时长挑选后，用 `assign` 落定具体 Endpoint：

1. 排除 `is_active=false` 或 `status != active` 的 Endpoint；
2. 仅保留至少存在一条 active binding 且 Agent 健康的 Endpoint（免 Agent/`socks5` 节点除外，直接交付）。健康至少要求 Agent 未禁用、状态在线，并且心跳在最近 90 秒内；
3. `country` 为展示/筛选条件（`assign` 时运维按池中 `country` 选点，不做区域别名强制校验）；
4. 同端点多订阅展示区分：历史 grant 数 +1，首份无后缀，永不重用（`tag_override` 由服务端生成）；
5. 在满足条件的候选项中按 Noder 定义的健康度/容量/线路质量评分选出一条。评分数据和优先级必须可观测、可测试；如评分相同，使用确定性 tie-break（例如优先级后轮询），避免每次重试随机换线。

“最佳线路机”不能仅由 `is_active` 或 binding 数量推断。若 Noder 尚无 RTT、容量或出口探测数据，第一版只能按健康、管理员优先级和负载等可用信号选路，并应在接口文档中声明该排序不等价于端到端质量保证。

如果没有符合条件的候选项，`provision`（有端点但无绑定）返回 `202` + 入队 `provision_failed(NO_AGENT_BINDING)`（见 `docs/api.md` §5.1），不得静默成功；`assign` 选到无绑定端点时置 `active` + 入队 `provision_failed` 并返回 `agentBound:false`。

### 5.2 幂等与放行

- 先按 `externalOrderNo`（`external_ref`）查询已有订阅，再进行调度。幂等重放必须返回首次选择并持久化的 Endpoint，不能重新选线。
- 首次调度选出的真实 `endpoint_id` 必须写入 grant，并在 `provision`/`assign` 响应中返回；后续对账（`GET /api/service/subscriptions/{id}`）、`extend`/`quota`/`revoke` 均使用该 ID。
- 自动选择只负责确定 Endpoint 并创建 `pending`；landing 仍须经过控制台 `deliver`/`assign` 的 active binding 检查。未能放行时按既有规则返回 `40902 BINDING_MISSING`，不得把 pending 订阅标记为 active。
- `endpointId` 为空时须带 `onDemand:true`（吃空单建 `pending_procurement` 占位，待 `assign` 内转交付）；`region` 不是现有请求字段，目标国家用 `country` 透存供待采购池展示。

## 6. 当前排查提示：Endpoint 1

目前 Endpoint `1` 缺少 `status=active` 的 Agent binding。因而它不适合作为 landing 放行目标；调用控制台 `POST /api/admin/subscriptions/{id}/deliver` 或 `POST /api/admin/subscriptions/{id}/assign` 时会触发 HTTP `409`/`404`（`BINDING_MISSING`/`ENDPOINT_NOT_FOUND`），无绑定内转交付则置 `active` + 入队 `provision_failed（NO_AGENT_BINDING）`。

排查与修复：

1. 检查 Endpoint 1 对应的 `endpoint_agent_bindings`，确认存在指向正确 `agent_nodes.id` 的 active binding；
2. 确认 Agent 未被禁用，且持续向 Noder 上报心跳；
3. 检查 Agent 心跳/同步日志及 Endpoint 配置，修复后重新查询本接口；
4. 绑定恢复后，对原订阅在控制台安全重试 `deliver`（待采购池为 `assign`）；放行幂等，状态以 Noder 响应为准。

增加或恢复 binding 不会自动完成已有订阅的放行，调用方仍须重试 `deliver`/`assign`。

## 7. 实现状态与兼容性

Noder 已在受 `ServiceAuth` 保护的服务路由中注册 `GET /api/service/endpoints`。自动选线方案 B 已落地为
`provision onDemand` 吃空单（`pending_procurement`）+ 待采购池 `GET /api/admin/subscriptions/pending` +
`POST /api/admin/subscriptions/{id}/assign` 内转交付；`provision endpointId` 支持三形态寻址。

本文 endpoint-list 响应使用 JSON `code: 200`。现有部分 `/api/service/*` 成功响应使用 `code: 0`；调用方应按具体接口契约解析 JSON 业务码，不要将其与 HTTP 状态码混淆。

单元测试覆盖鉴权、无绑定 Endpoint、active/inactive binding、在线/离线 Agent、停用 Endpoint 的返回，以及稳定排序。
