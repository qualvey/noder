# Noder API 参考

本文档描述 Noder 当前服务端实际注册的 HTTP API。示例中的
`http://localhost:8000` 均可替换为部署地址。

## 1. 基本约定

- 默认监听地址：`http://0.0.0.0:8000`；端口可通过 `PORT` 修改。
- JSON 接口使用 `Content-Type: application/json`。
- 管理接口鉴权：`X-Admin-Token: <ADMIN_SECRET_TOKEN>`，也支持
  `Authorization: Bearer <ADMIN_SECRET_TOKEN>`。
- 用户侧接口使用查询参数 `token`，不需要管理员请求头。
- 错误响应统一为 `{ "detail": "错误说明" }`。
- 常见状态码：`200` 成功，`400` 参数无效，`401` 鉴权失败，`404` 不存在或
  没有可用节点，`409` 冲突，`500` 服务端错误。

## 2. 资源模型

### Node（节点）

节点只保存服务器和协议参数，不保存用户凭证。字段如下：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | integer | 节点 ID，服务端生成 |
| `tag` | string | 节点标识，必填 |
| `node_name` | string | 展示名称；为空时回退为 `tag` |
| `protocol` | string | `vless`、`tuic` 或 `anytls`，默认 `vless` |
| `server_address` | string | 服务器地址，必填 |
| `server_port` | integer | 服务器端口，必填 |
| `security` | string | `vless` 支持 `tls`/`reality`；`tuic` 固定为 `tls` |
| `sni` | string | TLS SNI |
| `transport_type` | string | 传输方式；非 TUIC 默认 `direct`，支持 `xhttp` |
| `path` | string | 传输路径 |
| `public_key` | string | Reality 公钥 |
| `short_id` | string | Reality Short ID |
| `fingerprint` | string | uTLS 指纹，如 `chrome` |
| `flow` | string | VLESS 流控，常用 `xtls-rprx-vision` |
| `congestion_control` | string | TUIC：`bbr`、`cubic`、`new_reno` |
| `is_active` | boolean | 是否参与订阅，默认 `true` |
| `remark` | string | 备注 |

VLESS 使用 Reality 时需要同时提供 `public_key`、`short_id`、`sni` 和
`fingerprint`。服务端会校验必填字段、固定值和枚举值。

`xhttp` 仅支持 VLESS + TLS，必须填写反代域名 `sni`，不支持 Reality。
该传输层仅由 Xray 渲染；Sing-box 和 Mihomo 订阅会明确返回不支持错误。

### User（用户）

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | integer | 用户 ID |
| `name` | string | 用户名，必填 |
| `token` | string | 订阅/下载凭证，自动生成或手动指定且必须唯一 |
| `uuid` | string | 专属 UUID；不提供时自动生成 |
| `password` | string | 专属密码；不提供时自动生成 |
| `is_active` | boolean | 是否启用，默认 `true` |
| `node_ids` | integer[] | 绑定节点，数组顺序决定订阅顺序 |
| `config_override` | string | JSON 字符串，目前只允许 `route`、`dns` |
| `remark` | string | 备注 |

用户响应包含 UUID 和密码，应按敏感信息处理。

用户端点（`endpoints`）的 `is_active` 字段控制该端点是否参与订阅节点渲染；关闭后端点仍保留，但不会出现在 Sing-box、Mihomo、Xray 或节点列表输出中。`is_urltest` 仅控制端点是否加入 Sing-box 的 `urltest` 组。

### DistFile（分发文件）

`file_type` 为 `apk`、`zip` 或 `text`。ZIP 可指定 `template_name`，用户用
Token 下载时进行个性化渲染；远程文件还包含 `source_url`、`cached_at`。

## 3. 管理 API

以下接口均需要管理员鉴权。

### Agent `/api/agents`（新增）

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/agents` | 查询 Agent 列表（含 `is_online`/`binding_count`，支持 `?status=&state=&q=&page=&limit=`；`state=online\|xray_offline\|offline\|disabled` 为派生三态过滤，`is_online` 为就绪语义 `conn && xray`，unknown 按离线） |
| `POST` | `/api/agents` | 创建 Agent，返回一次性 `control_token`（`{id?, name}`） |
| `GET` | `/api/agents/{id}` | 查询单个 Agent（含 `state/xray_status/xray_online/xray_updated_at`） |
| `PUT` | `/api/agents/{id}` | 更新 `name`/`status`（`disabled` 后拒绝 `X-Agent-Token`） |
| `DELETE` | `/api/agents/{id}` | 删除 Agent；有 active 绑定时 `409`，`?force=true` 强制解绑并清理 `credential_deployments` |
| `POST` | `/api/agents/{id}/token/rotate` | 轮换 `control_token`，旧 token 立即失效 |
| `GET` | `/api/agents/{id}/bindings` | 查询该 Agent 绑定的端点 |
| `POST` | `/api/agents/{id}/bindings` | 绑定端点 `{"endpoint_id":1}` 或 `{"endpoint_ids":[1,2]}` 幂等 |
| `DELETE` | `/api/agents/{id}/bindings/{endpointId}` | 解绑 |
| `PUT` | `/api/agents/{id}/topology` | 保存全量 Xray 拓扑（inbounds/outbounds/routing/dns/policy/log），结构校验通过后递增 `config_revision`；agent 拉取后应用并回报，`config_status=synced\|pending\|error` 派生展示 |
| `POST` | `/api/agents/{id}/xray/action` | 排队运维指令（`start_xray\|stop_xray\|restart_xray\|upgrade_xray\|fetch_logs`），agent 下次心跳领取执行 |
| `GET` | `/api/agents/{id}/commands` | 查询运维指令记录（含 `status/output/error`） |
| `POST` | `/api/agents/{id}/inbounds/{tag}/bind-endpoint` | 把拓扑中的入站绑定为端点（不存在则按入站参数创建 endpoint 并建 active 绑定） |
| `POST` | `/api/agents/tools/reality-keypair` | 生成 REALITY X25519 密钥对与 short_ids |
| `GET` | `/api/endpoints/{id}/bindings` | 端点视角：查询绑定的 Agent（含 `state/xray_online`，`is_online` 为就绪语义） |
| `POST` | `/api/endpoints/{id}/bindings` | 端点视角：绑定 `{"agent_id":"ag_xx"}` 或 `{"agent_ids":[...]}` |
| `DELETE` | `/api/endpoints/{id}/bindings/{agentId}` | 端点视角：解绑 |
| `POST` | `/api/agents/{id}/install-token` | 生成 15 分钟内有效、一次性 bootstrap token；响应含推荐安装命令 |
| `GET` | `/api/agents/{id}/install-tokens` | 查看该 Agent 的 bootstrap token 审计状态，不返回明文 token |
| `DELETE` | `/api/agents/{id}/install-tokens/{tokenID}` | 撤销尚未消费的 bootstrap token |

详见 `docs/spec/agent-admin-spec.md`。

### Agent 一键安装 Bootstrap API

安装命令默认使用 `curl ... install.sh | sudo bash -s -- --token ...`，长期
`control_token` 只在交换接口响应中下发一次。bootstrap 明文仅在管理员生成命令
的响应中出现，服务端只保存 SHA-256，默认 TTL 为 15 分钟。

| 方法 | 路径 | 鉴权 | 说明 |
| --- | --- | --- | --- |
| `GET` | `/api/agent/install.sh` | 无 | 返回通用安装脚本 |
| `GET` | `/api/agent/install/{bootstrapToken}` | URL token | 返回预填 token 的便捷脚本；URL 形态可能进入访问日志 |
| `POST` | `/api/agent/bootstrap/exchange` | body token | 一次性交换 Agent 配置、control token、下载地址和 SHA-256 |
| `POST` | `/api/agent/bootstrap/complete` | bootstrap id | 可选地记录安装结果 |

`exchange` 请求至少包含 `token` 与 `arch`（`amd64`/`arm64`），成功后同一 token
再次请求返回 `409 TOKEN_CONSUMED`。安装二进制地址与校验值由
`AGENT_RELEASE_URL_*`、`AGENT_RELEASE_SHA256_*` 环境变量配置，脚本未拿到校验值
时会拒绝安装。

### 节点 `/api/nodes`

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/nodes` | 查询节点列表 |
| `GET` | `/api/nodes/{id}` | 查询单个节点 |
| `POST` | `/api/nodes` | 创建节点 |
| `PUT` | `/api/nodes/{id}` | 部分更新节点，未提交字段保留 |
| `DELETE` | `/api/nodes/{id}` | 删除节点并清理用户绑定 |

创建示例：

```json
{
  "tag": "东京-01",
  "protocol": "vless",
  "server_address": "example.com",
  "server_port": 443,
  "security": "reality",
  "sni": "www.example.com",
  "public_key": "PUBLIC_KEY",
  "short_id": "SHORT_ID",
  "fingerprint": "chrome"
}
```

### 用户 `/api/users`

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/users` | 查询用户列表（含 `node_ids` 与 Grant 只读投影 `endpoints`） |
| `GET` | `/api/users/{id}` | 查询单个用户 |
| `POST` | `/api/users` | 仅创建用户基础信息（不绑定节点/凭证） |
| `PUT` | `/api/users/{id}` | 仅更新基础字段；未知字段（含已废弃的 `endpoints`/`node_ids`/`uuid`/`password`）返回 400 |
| `DELETE` | `/api/users/{id}` | 删除用户及其凭证与授权 |

节点绑定与凭证开通统一走正表接口：手工开户用
`POST /api/access-grants` 带 `credential_mode: "new"` 原子建凭证+授权
（`external_ref` 为 NULL）；商城单由 `provision` 每单建独立凭证+授权。

方案 A 锁定：商城来源 grant（`external_ref` 非空）在 Node 管理台默认锁定。
通用接口 `PUT /api/access-grants/{id}`、`DELETE /api/access-grants/{id}` 以及
`PUT /api/credentials/{id}` 若实际改变商城 grant/credential 的字段（值未变的全量
回填除外）返回 `409`，提示去商城管理后台修改；向含商城 grant 的 credential 以
`existing` 模式绑新实例同样返回 `409`，手工开通请用 `credential_mode: "new"`。
服务契约 `extend/quota/revoke` 与待采购池 `assign`、控制台放行不在此范围内。

创建请求示例：

```json
{
  "name": "alice",
  "is_active": true,
  "config_override": "{\"route\":{\"auto_detect_interface\":true}}"
}
```

`config_override` 必须是合法 JSON 字符串；更新时传 `null` 可清空。传
`node_ids: []` 或 `null` 会解除全部节点绑定。

### 文件 `/api/files`

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/files` | 查询文件列表 |
| `POST` | `/api/files` | `multipart/form-data` 上传文件 |
| `POST` | `/api/files/upload` | 上传别名 |
| `POST` | `/api/files/remote` | JSON：从 URL 创建远程缓存 |
| `POST` | `/api/files/text` | JSON：创建文本文件 |
| `GET` | `/api/files/{id}/text` | 读取文本内容 |
| `PUT` | `/api/files/{id}/text` | 更新文本内容 |
| `PUT` | `/api/files/{id}` | 更新元数据/启用状态 |
| `POST` | `/api/files/{id}/refresh` | 刷新远程缓存 |
| `DELETE` | `/api/files/{id}` | 删除文件 |

上传字段：`file`（必填）、`name`、`file_type`、`remark`、`template_name`、
`download_name`、`force`。`file_type` 可为 `apk`、`zip`、`text` 或 `auto`；
同名且 SHA-256 相同的文件再次上传返回 `409`，设置 `force=true` 才覆盖。
单文件默认上限为 100 MB。远程文件请求示例：

```json
{"url":"https://example.com/client.zip","name":"客户端","file_type":"zip"}
```

创建文本：`{"name":"说明","content":"hello","download_name":"说明.txt"}`；
更新文本：`{"content":"new content"}`。

### 模板 `/api/templates`

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/templates` | 查询模板列表 |
| `GET` | `/api/templates/{id}` | 查询模板详情 |
| `PUT` | `/api/templates/{id}` | 更新内容并生成新版本 |
| `GET` | `/api/templates/{id}/history` | 查询历史版本 |
| `POST` | `/api/templates/{id}/rollback/{version}` | 回滚并生成新版本 |

更新模板请求：`{"content":"...","remark":"调整 DNS"}`。

### 设置与共享下载凭证

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/settings` | 查询全部设置 |
| `PUT` | `/api/settings` | JSON 对象批量更新设置 |
| `GET` | `/api/settings/shared-token` | 查询共享下载 Token |
| `POST` | `/api/settings/shared-token/reset` | 重置共享下载 Token |
| `GET` | `/dl/token` | 查询共享 Token（兼容路径） |
| `POST` | `/dl/token/reset` | 重置共享 Token（兼容路径） |

## 4. 用户侧 API

### 订阅与节点

| 方法 | 路径 | 响应 |
| --- | --- | --- |
| `GET` | `/sub?token={token}` | Sing-Box JSON，`application/json` |
| `GET` | `/mihomo?token={token}` | Mihomo YAML，`text/yaml` |
| `GET` | `/xray?token={token}` | Xray JSON，追加 VLESS + Reality outbound |
| `GET` | `/node?token={token}` | 节点及 Sing-Box outbound 数组 |
| `GET` | `/api/user/nodes?token={token}` | Sing-Box outbound 数组 |
| `GET` | `/api/user/verify?token={token}` | 用户摘要及 `singbox_config` |


/xray?token={token} 

```json
{"detail":"Xray only supports vless, got 'tuic'"}
```
渲染xray 节点时，跳过tuic ,　而不是直接不渲染，有vless就可以渲染

以上接口只使用启用用户和启用节点。Token 缺失、无效或用户停用返回 `401`；
没有启用节点返回 `404`。

`/api/user/verify` 成功响应结构：

```json
{
  "valid": true,
  "user_name": "alice",
  "token": "...",
  "node_ids": [1, 2],
  "nodes": [{"id": 1, "node_name": "东京-01", "protocol": "vless"}],
  "singbox_config": {}
}
```

### 文件下载 `/dl/{id}`

```text
GET /dl/{id}?token={user_token}
```

`token` 可使用用户 Token 或共享下载 Token。启用用户 Token 下载 ZIP 时，
服务端会按用户凭证渲染模板；使用 `download=1` 或 `raw=1` 可跳过 ZIP 引导页
并直接返回文件。响应包含 `Content-Disposition`。

## 5. 服务侧 API（Mall 自动化交付，契约 v3.1 对称解耦+按需采购）

> 契约来源：Mall ↔ Noder 通信契约规范 v3.1（2026-11-20，全场景解耦与按需采购架构）。
> v3.1 **完全替代**旧 snake_case 合约（`activate`/`release` 两阶段、`code:0` + HTTP 200、
> `order_item_id` 幂等、`format`/`exit_route_tag` 二元键）。旧接口已从服务端移除，
> Mall 侧以本节为准。`docs/attach-mall.md` 与 `docs/spec/mall-attach-noder.md` 中与本节冲突的内容以本节为准。

统一前缀 `/api/service/*`，鉴权 `X-Service-Token: <SECRET_TOKEN>`，
数据格式 `application/json; charset=utf-8`。响应 `code` 与 HTTP 状态对齐（`202`/`200`），不再使用 `code: 0`。

v3.1 核心变化（相对旧合约）：

- **两类履约形态（Mall 无脑推单，Noder 按参数判断）**：A（自动化池：`provision` 带
  `endpointId` → 202 → Webhook 结案）与 B（按需采购：`provision` 不带 `endpointId` +
  `onDemand:true` 建 `pending_procurement` 占位 → 202 → 运维在 Noder 录机后调
  `POST /api/admin/subscriptions/assign` 或 `deliver-to-order` 绑定端点交付 → Webhook
  结案）。交付动作只属于 Noder 控制台，不在 `/api/service` 服务契约内。是否按需只看
  `provision` 参数，不再另设通知接口（`POST /api/service/orders/notify` 已废弃，见 §5.1d）。
- **端点寻址三形态兼容**：`endpointId` 支持默认编码（`ep-1`）、纯数字节点 ID（`"1"`，
  服务端兼容 `endpoint_code = ? OR id = ?`）、语义化业务编码（`ep-us-la-01`）。
- **字段 camelCase**：`externalUserId` / `externalOrderNo` / `endpointId` / `durationDays` 等。
- **幂等键**：`externalOrderNo`（UNIQUE，重放返回同一订阅，不重建）。
- **计费时钟仍由 Noder 持有**（旧 D4 延续）：`expiresAt = provision_time + durationDays`；
  `startsAt` 为实际交付时间。
- **`extend` 只延时间、`quota` 只加额度**：旧 `extend` 捆绑额度的语义已拆分。
- **`planType` / `speedLimitMbps` / `clientLimit` 仅接收落库、不执行**（能力缺口，见 §5.6）。

### 5.0 端点业务编码与查询 `GET /api/service/endpoints`

`node` 新增 `endpoint_code` 唯一业务编码（如 `ep-us-la-01`）。`provision` 按编码解析，
未知编码返回 `40401 ENDPOINT_NOT_FOUND`（§5.1 错误表）。

`GET /api/service/endpoints` 保持不变（需 `X-Service-Token`），响应每项新增 `endpoint_code`
字段；其余字段与绑定语义见 [Endpoint 与 Agent 绑定查询契约](../docs/dev/noder-endpoint-binding-spec.md)。

```http
GET /api/service/endpoints
X-Service-Token: <service_token>
```

**成功响应（HTTP 200）**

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

字段对应 `node.id/tag/node_name/protocol/is_active/status`。`binding_count` 只统计 `endpoint_agent_bindings.status=active` 的绑定；`bound_agents` 列出这些绑定对应的 Agent。Agent 的 `status` 独立反映在线状态，因此离线 Agent 仍可能出现在列表中并计入绑定数。Endpoint 按 `sort_order`、`id` 升序；没有 Endpoint 时 `data` 是空数组。此接口按契约返回 JSON `code: 200`（不同于其他服务接口常用的 JSON `code: 0`）。

鉴权失败返回 HTTP `401`；查询失败返回 HTTP `500`。详细约定见 [Endpoint 与 Agent 绑定查询契约](../docs/dev/noder-endpoint-binding-spec.md)。

### 5.1 原子化预留开通 `POST /api/service/subscriptions/provision`

创建订阅实例。若用户在 Noder 未开户则自动初始化（`externalUserId` 唯一）。**统一返回 `202` 异步受理**，
就绪后由 Webhook（§5.5）通知 Mall 结案；Mall 收到 202 后即向买家展示“开通中 / 等待网络调度”。

**Request**

```json
{
  "externalUserId": "usr_99812",
  "externalOrderNo": "ORD-20261120155924d3b8164c",
  "endpointId": "ep-us-la-01",
  "planType": "exclusive",
  "durationDays": 30,
  "trafficLimitBytes": 107374182400,
  "speedLimitMbps": 100,
  "clientLimit": 2
}
```

| 字段 | 必填 | 校验 | 说明 |
|---|---|---|---|
| `externalUserId` | 是 | `1..64` | Mall 用户 ID；Noder 侧 `findOrCreate` |
| `externalOrderNo` | 是 | `UNIQUE` | 幂等键；重放返回同一 `subscriptionId`，不重建 |
| `endpointId` | 是 | 默认编码 / 纯数字 ID / 语义编码三兼容，存在且启用 | 否则 `40401 ENDPOINT_NOT_FOUND` |
| `planType` | 是 | `exclusive\|light_share` | 仅接收落库，不参与调度（缺口见 §5.6） |
| `durationDays` | 是 | `>0` | 计费时长；`expiresAt = provision_time + durationDays`（Noder 时钟） |
| `trafficLimitBytes` | 是 | `>=0` | `0 = 不限量` |
| `onDemand` | 否 | `bool` | 吃空单开关：`true` 时允许 `endpointId` 为空，建 `pending_procurement` 占位 grant 后直接 `202`（不部署、无 webhook，待内转交付） |
| `country` / `countryCode` | 否 | `<=16` | 采购目标国家（如 `US`），大写落库，供待采购池展示（`countryCode` 优先） |
| `landingGroup` | 否 | `<=64` | 落地组（如 `us-la`），落库供待采购池展示/选点 |
| `nodeRef` | 否 | `<=64` | 期望节点引用（如 `node_us_01`），运维采购参考 |
| `productTitle` | 否 | `<=128` | 商品标题（如 `美国洛杉矶独享 100M`），待采购池展示 |
| `speedLimitMbps` | 否 | `>=0` | 仅接收落库，不下发限速（缺口见 §5.6） |
| `clientLimit` | 否 | `>=0` | 仅接收落库，不做设备数闸门（缺口见 §5.6） |

**Response 202**

```json
{
  "code": 202,
  "message": "provisioning_accepted",
  "data": {
    "subscriptionId": "sub_noder_8871ab9c",
    "externalOrderNo": "ORD-20261120155924d3b8164c",
    "status": "pending",
    "estimatedDeliverySeconds": 60
  }
}
```

**Failure（HTTP 状态 + `{code, message, error}`）**

```json
// 400 参数错误
{"code":40001,"error":"INVALID_ARGUMENT","message":"endpointId is required"}
// 404 端点编码未知或已停用
{"code":40401,"error":"ENDPOINT_NOT_FOUND","message":"endpoint 'ep-us-xx-99' not found"}
// 409 幂等冲突由 DB 兜底：externalOrderNo 已存在时返回 200 + 现订阅，不重建
{"code":200,"message":"already_provisioned","data":{"subscriptionId":"sub_noder_8871ab9c","status":"active"}}
```

投递路由：socks/免 Agent 端点当场交付并入队 `subscription.delivered`；需 Agent 的端点先下发
期望部署，待 Agent 上报 `applied=active` 后自动交付；无绑定的入队 `subscription.provision_failed`
（`NO_AGENT_BINDING`），运维绑定后走控制台放行（§5.1b）结案。

**吃空单（onDemand）**：`{"endpointId":"", "onDemand":true, ...}` → `202`，`data={subscriptionId, externalOrderNo, externalUserId, status:"pending_procurement"}`。
建无端点占位 grant（`endpoint_id=0`，凭证名不带端点后缀，部署时按实际绑定端点派生），不下发部署、不入队 webhook。
不带 `onDemand` 的空 `endpointId` 仍 `400`；直接放行空单（`POST /api/admin/subscriptions/{id}/deliver`）`409`，
必须经 `deliver-to-order` 带 `endpointId` 内转交付（绑定端点后 `active` + `delivered` 事件）。

### 5.1b 按订阅放行 `POST /api/admin/subscriptions/{id}/deliver`（Noder 控制台）

> 交付动作由 Noder 侧运维事实触发（机器上线/端口就绪），**不属于 Mall 服务契约**，
> 只挂在 `/api/admin/*`，鉴权 `X-Admin-Token`；Mall 侧不可调用，只通过 §5.5 Webhook 拿到结果。

运维在控制台录入裸机参数后调用，将 `pending` 置为 `active`
（`startsAt=now`），并入队 `subscription.delivered`。`{id}` 支持
`subscriptionId` 或 `externalOrderNo`。`active` 重放幂等 `200`；`revoked` → `40901`；
`expired`/`exhausted` → `40902`（先 `extend`/`quota`）。

```json
{"code":200,"message":"delivered","data":{"subscriptionId":"sub_noder_8871ab9c","status":"active","startsAt":"2026-11-20T16:00:00Z"}}
```

### 5.1c 按订单交付 `POST /api/admin/subscriptions/deliver-to-order`（按需补交付，Noder 控制台）

> 同样只在 `/api/admin/*` 暴露（`X-Admin-Token`）。Mall 不感知 `endpointId`/录机时机，
> 不调用此接口；Mall 订单保持 `paid` 待采购，由 Noder 交付完成后用 Webhook 结案。

两种用法：① `provision(onDemand:true)` 占位单已存在时，绑定 `endpointId` 内转交付；
② 无占位单的兜底直建（运维传全参现场建授权与凭证并置 `active`）。一律入队
`subscription.delivered` 回调 Mall 结案。重复点击幂等（返回现订阅）。

```json
// Request
{"externalOrderNo":"ORD-20261120155924d3b8164c","externalUserId":"usr_99812","endpointId":"ep-uk-01","durationDays":30,"trafficLimitBytes":107374182400}
// Response 200
{"code":200,"message":"delivered_and_webhook_queued","data":{"subscriptionId":"sub_noder_8871ab9c","externalOrderNo":"ORD-20261120155924d3b8164c","status":"active"}}
```

`endpointId` 三形态兼容同 §5.1；`durationDays` 缺省 `30`，
`trafficLimitBytes` 缺省 `0`（不限量）。`externalUserId` 必填（无占位单时建用户用；
有占位单且已绑定用户时可省略回退）。

历史订单收件箱（§5.1d，已废弃）若留有该订单行，缺失的采购字段仍会用它补齐；
新单以请求参数为准。交付成功后收件箱行（如有）置 `delivered` 并记录 `subscriptionId`。

### 5.1d Mall 订单事实通知 `POST /api/service/orders/notify`（已废弃 ⛔）

> **已废弃**：服务端一律回 `410 GONE`（`code:41001, error:GONE`）。按需采购不再走
> "先通知后交付"，Mall 有订单一律调 `provision`（无货时 `endpointId` 为空 +
> `onDemand:true`，采购字段 `country/countryCode/landingGroup/nodeRef/productTitle`
> 随 `provision` 一并透存，供待采购池展示与 `assign`/`deliver-to-order` 使用）。
> `mall_orders` 表与 `GET /api/admin/orders`（`/orders` 页面）保留，只读历史，不再写入。

### 5.1e 待采购池 `GET /api/admin/subscriptions/pending`（Noder 控制台）

> 仅 `X-Admin-Token`。查 `access_grants WHERE status=pending_procurement`（onDemand 吃空单占位），
> 按 `created_at` 升序（等最久的在前）。前端页面：`/pending`（待采购池），“完成”按钮调 §5.1f。

鉴权 `X-Admin-Token`；可选 `q`（订单号/用户/国家/组/商品模糊）/`country`/`landingGroup`/`page`/`limit`。

```json
// Response 200
{"code":0,"message":"success","data":{"items":[
  {"subscriptionId":"sub_noder_8871ab9c","externalOrderNo":"ORD-20261120155924d3b8164c",
   "externalUserId":"usr_99812","country":"US","countryCode":"US",
   "landingGroup":"us-la","nodeRef":"node_us_01","productTitle":"美国洛杉矶独享 100M",
   "planType":"exclusive",
   "durationDays":30,"trafficLimitBytes":107374182400,
   "waitingSeconds":86400,"createdAt":"2026-11-20T16:00:00Z"}],
 "total":1,"page":1,"limit":20,"total_pages":1}}
```

### 5.1f 内转交付 `POST /api/admin/subscriptions/{id}/assign`（Noder 控制台）

> 仅 `X-Admin-Token`。`{id}` 支持 `subscriptionId` 或 `externalOrderNo`。
> 把 `deliver-to-order` 的绑定逻辑搬过来：回填 `endpoint_id` + 端点域凭证名，
> 再走 Agent 下发 + `delivered` webhook；无可用绑定时仍置 `active` 并入队 `provision_failed`
>（复用 `deliverGrant`/`enqueueProvisionFailed`）。`GET` 池里的“完成”按钮只传
> `subscriptionId + endpointId` 即调此接口。

```json
// Request
{"endpointId":"ep-uk-01"}
// Response 200
{"code":200,"message":"assigned","data":{"subscriptionId":"sub_noder_8871ab9c",
 "externalOrderNo":"ORD-20261120155924d3b8164c","status":"active",
 "endpointId":"ep-uk-01","agentBound":true}}
// 无绑定时 message=assigned_provision_pending，data 另含 "warning":"NO_AGENT_BINDING"
```

已 `active` 且端点一致时幂等 `200`；`revoked` → `40901`；`expired`/`exhausted` 或非
`pending_procurement` → `40902`；端点未知/停用 → `40401`；回调未配置 → `50301`
（绑定已落库，保持 `pending_procurement` 可重试）。

### 5.1g 保活对账 `GET /api/service/subscriptions/{id}`（Mall → Noder）

> 鉴权 `X-Service-Token`。`{id}` 支持 `subscriptionId` 或 `externalOrderNo`。
> 返回存储态 + 推导态 + 流量 + 到期，**不泄露 `token`/`subUrl`/账密**，供 Mall 对账/展示轮询。
> `extend`/`quota`/`revoke` 幂等（`subscription_operations` 去重，`revoke` 重放 `200`）与
> 出站 Webhook HMAC + 退避 5 次不变；出站 `X-Noder-Timestamp`（毫秒）由 Mall 在 **300s 窗**
> 内验签，入站暂无签名要求（Mall→Noder 仍只验 `X-Service-Token`，如需加签另行约定）。

```json
// Response 200
{"code":200,"message":"ok","data":{"subscriptionId":"sub_noder_8871ab9c",
 "externalOrderNo":"ORD-20261120155924d3b8164c","status":"active",
 "effectiveStatus":"active","endpointId":"ep-uk-01","planType":"exclusive",
 "country":"US","countryCode":"US","landingGroup":"us-la",
 "nodeRef":"node_us_01","productTitle":"美国洛杉矶独享 100M",
 "expiresAt":"2026-12-20T16:00:00Z",
 "trafficQuotaBytes":107374182400,"trafficUsedBytes":0,
 "deliveredAt":"2026-11-20T16:05:00Z","startsAt":"2026-11-20T16:05:00Z"}}
```

不存在 → `40402`；`status` 为存储态，`effectiveStatus` 为推导态
（`revoked` > `expired` > `exhausted` > 存储态）。

### 5.2 订阅续期 `POST /api/service/subscriptions/{id}/extend`

延长已激活或已过期订阅的有效截止日期。**只延时间，不动额度**（加额度走 §5.3）。

`{id}` 为 `subscriptionId`。`expired` 可续费救回；`revoked` 返回 `40901`；`pending`
调续期允许且保持 `pending`（还需交付）。每次续费 Mall 生成新的 `externalOrderNo`（新续费订单），
重放返回当前快照，本地不二次累加。

**Request**

```json
{
  "durationDays": 30,
  "externalOrderNo": "ORD-20261220091100f1a2334b"
}
```

| 字段 | 必填 | 校验 | 说明 |
|---|---|---|---|
| `durationDays` | 是 | `>0` | `newExpiresAt = max(now, expiresAt) + durationDays` |
| `externalOrderNo` | 是 | `UNIQUE`（续费幂等键） | 重放返回当前快照 |

**Response 200**

```json
{
  "code": 200,
  "message": "extended",
  "data": {
    "subscriptionId": "sub_noder_8871ab9c",
    "newExpiresAt": "2027-01-19T15:59:24Z"
  }
}
```

### 5.3 追加流量包 `POST /api/service/subscriptions/{id}/quota`

追加流量限额。`addTrafficBytes` 必须为正（`<=0` → `40002`）；只加不减。
`resetExhaustedStatus: true` 时，若订阅此前因超量被关断，Noder 累加后自动解除网关流控恢复放行；
`false` 则仅累加、状态不变。`revoked` 返回 `40901`；`pending` 允许且保持 `pending`。

**Request**

```json
{
  "addTrafficBytes": 53687091200,
  "resetExhaustedStatus": true
}
```

**Response 200**

```json
{
  "code": 200,
  "message": "quota_added",
  "data": {
    "subscriptionId": "sub_noder_8871ab9c",
    "totalQuotaBytes": 161061273600,
    "status": "active"
  }
}
```

### 5.4 强制撤销与销毁 `POST /api/service/subscriptions/{id}/revoke`

买家退款、关单或管理员违规查封时调用。物理回收端口、清除代理证书、释放配额。
已撤销再调返回 `200`（退款/Outbox 重试安全）。`reason` / `operator` 可选（空 body 亦可）。

**Request**

```json
{
  "reason": "user_self_refund",
  "operator": "system_auto"
}
```

**Response 200**

```json
{
  "code": 200,
  "message": "revoked",
  "data": {
    "subscriptionId": "sub_noder_8871ab9c",
    "releasedAt": "2026-11-20T16:02:11Z"
  }
}
```

`{id}` 支持 `subscriptionId` 或 `externalOrderNo`；不存在 → `40402 SUBSCRIPTION_NOT_FOUND`；
已撤销 → `40901 SUBSCRIPTION_REVOKED`（`revoke` 自身重放返回 `200 revoked`，退款/Outbox 重试安全）。

### 5.4.1 按外部订单号撤销 `POST /api/service/subscriptions/cancel-by-external-order-no`

Mall 退款链路在尚未拿到 `subscriptionId`（provision 已受理、Webhook 未回调）时的幂等撤销入口。
与 `revoke` 的区别：本接口只按 `externalOrderNo` 寻址，不依赖 `subscriptionId`；
无论业务单从未存在还是已撤销，都返回 `200`，调用方无需先查后删。
撤销后订阅从待采购池移除，凭证与 Agent 出口期望部署一并撤销，释放占用资源。

**Request**（`X-Service-Token`）

```json
{
  "externalOrderNo": "ORD-20261121213917d2e027aa:oi-...",
  "reason": "buyer_refund"
}
```

**Response 200（首次撤销）**

```json
{
  "code": 200,
  "message": "cancelled",
  "data": {
    "externalOrderNo": "ORD-20261121213917d2e027aa:oi-...",
    "subscriptionId": "sub_xxx",
    "status": "cancelled",
    "releasedAt": "2026-11-21T21:42:00Z"
  }
}
```

**幂等/未找到**

| 场景 | `message` | `data` |
|---|---|---|
| 同一 `externalOrderNo` 重复调用 | `already_cancelled` | 原撤销快照（`subscriptionId` / `status:"cancelled"` / 首次 `releasedAt`） |
| 业务单不存在或已清理 | `not_found` | `subscriptionId:""`、`status:"not_found"`、`releasedAt:""` |

以上均为 `HTTP 200` + `code:200`，Mall 可安全忽略。`reason` 仅用于审计日志。

> provision 已把 `externalOrderNo` 落入 `access_grants.external_ref` 并建唯一索引
> `access_grant_external_ref_idx`，本接口据此反查，与现有 `revoke` 共用撤销实现语义。
> 管理侧 `GET /api/admin/subscriptions/pending?externalOrderNo=...` 可按同一业务单号兜底排查孤儿卡单。

### 5.5 Noder → Mall 事件（Webhook 契约）

Mall 暴露接收端点 `POST /api/v1/internal/noder/webhook`（Mall 侧实现）。
Noder 在订阅状态跃迁时主动推送，Mall 验签后结案/标红/提醒。Noder 侧保证 at-least-once
投递 + `eventId` 稳定（重试不换号），Mall 按 `eventId` 做 24 小时去重。

**Noder 侧配置（`AppSetting`）**

| Key | 说明 |
|---|---|
| `mall_webhook_url` | Mall 接收端点完整 URL |
| `noder_webhook_secret` | HMAC 签名密钥（与 Mall 线下约定，不进代码库） |
| `admin_alert_webhook_url` | 管理员告警通道（可选；`provision_failed` 的 `technicalDetail` 抄送，未配置则只记日志） |

**签名头规范**

- `X-Noder-Timestamp`：13 位毫秒 Unix 时间戳。
- `X-Noder-Signature`：`sha256=` + `HMAC-SHA256(secret, Timestamp + "." + RawBody)`。

**投递语义**：本地事件表（`eventId` 唯一）+ 指数退避重试（v3.1 契约：`1m/5m/15m/1h/6h`，
最多 5 次，`webhookBackoff`）；`provision_failed` 同时抄送管理员告警
（`technicalDetail` 仅发管理员通道，不进买家文案）。以下事件与 v3.1 契约一一对应：

| `eventType` | Noder 触发点 | Mall 消费行为 |
|---|---|---|
| `subscription.delivered` | Agent 自动部署就绪，或运维在 Noder 控制台录入裸机参数并点击放行 | 订单 `completed`，资产 `active`，保存订阅 Token/URL，发就绪通知 |
| `subscription.provision_failed` | 目标机离线、端口冲突耗尽、母鸡脚本报错、超时排队失败 | 资产标失败，点亮自助退款按钮；`technicalDetail` 转管理员告警 |
| `subscription.exhausted` | 周期清算检测到配额耗尽并执行关断 | 资产关断展示，加油包/续费入口引导 |
| `subscription.expired` | 到达 `expiresAt` 并关闭端口 | 资产到期展示，续费入口引导 |

Payload 字段以 v3.1 契约为准：`delivered` 携带 `subscriptionId` / `externalOrderNo` /
`externalUserId` / `status` / `startsAt` / `expiresAt` / `token`（按订阅 `sub_tok_*`，与 grant
同生命周期）/ `subUrl`（`{base}/sub/{token}` path 形态，另附 `userToken` / `subUrlLegacy`
供存量兼容）/ `nodeTitle` / `protocol`，另透传 `planType` / `speedLimitMbps` / `clientLimit`；
`protocol`；`provision_failed` 携带 `errorCode` / `publicReason`（买家文案）/ `technicalDetail`
（管理员）；`exhausted` 携带 `usedBytes` / `quotaBytes` / `exhaustedAt`；`expired`
携带 `expiredAt`。**脱敏矩阵（Noder 侧发送保证）**：`publicReason` 只含买家可读文案，
禁止出现内网 IP/端口、SSH/dial 错误、endpoint id、Agent id、栈信息；`technicalDetail`
承载完整内部定位信息，仅发管理员告警通道（`admin_alert_webhook_url`）与 Webhook 事件
`technicalDetail` 字段，禁止落买家侧日志。断言见 `TestDesensitizationMatrix`。

**订阅拉取**：`GET /sub?token=` 存量兼容；v3.1 新增 `GET /sub/{token}` path 形态，
`delivered.subUrl` 即此形态。`sub_tok_*` 按**单份授权**收窄：只渲染该 grant 对应的单个
出参（tag/UUID/账密均取自该 grant 的 credential，不含同用户其他订阅）；revoked/expired/
超量关断均拒绝（`401/403`），即使用户名下仍有其他有效订阅（按订单隔离）。socks5 订阅无
sing-box 出参，返回 `404`（与整户口径一致）。

### 5.6 策略属性执行语义（v3.1 契约修正，替代“缺口”说法）

- **`clientLimit` 已在三处执行**：登录/心跳/设备列表取 `min(全局 client_device_limit, 有效 grant
  的 clientLimit>0 最小值）`（`effectiveClientLimit`）；`<=0` 视为不限。
- **`speedLimitMbps` / `planType` 执行语义（contract-amend）**：`provision` /
  `deliver-to-order` 校验并落库，`delivered` payload 原样透传，Agent 期望部署
  `grant` 段携带 `plan_type` / `speed_limit_mbps` / `client_limit` 供 Agent/网关执行
  admission 与展示。包级实时整形（tc/Xray 下发）排期网关层，在此之前 Mall 不得向买家
  承诺实时限速已生效——本条为契约条文，非缺口。
- **人工节点放行动作（仅 Noder 控制台，X-Admin-Token）**：`POST /api/admin/subscriptions/deliver-to-order`
  （控制台【按订单交付】表单在放行日志页）+ `POST /api/admin/subscriptions/{id}/deliver`
  （按订阅放行）+ `POST /api/admin/subscriptions/{id}/assign`（待采购池内转交付，
  §5.1f）+ `GET /api/admin/subscriptions/pending`（待采购池，§5.1e）。这些动作由运维
  录机/上线事实触发，**已从 `/api/service` 服务契约移除**，Mall 不可调用，只通过
  §5.5 Webhook 感知交付结果。
- **对账查询接口**：`GET /api/service/subscriptions/{id}`（§5.1g，`X-Service-Token`），
  返回存储态 + 推导态 + 流量 + 到期，不泄露 token，供 Mall 对账/展示轮询。
- **错误包络**：成功包络按 v3.0（`code` 对齐 HTTP）；失败码表沿用 `40001` / `40401` /
  `40402` / `40901` / `40902` + `error` 字段，待联调确认。
- **旧接口下线窗口**：旧 `activate` / `release` / `GET /subscriptions/{id}` / 旧字段形状的
  `extend` / `quota` / `revoke` 已从服务端移除（v3.0 完全替代）；`ServiceReleaseLog` 历史审计查询
  接口（`/api/admin/service-release-logs`）保留。

### 5.7 新旧合约对照表

| 旧合约（已废弃） | v3.0 新合约 | 说明 |
|---|---|---|
| `POST .../subscriptions/activate`（`external_id`/`endpoint_id:int`/`format`/`exit_route_tag`/`duration_seconds`/`traffic_quota_bytes`/`order_item_id`），同步返回 `delivered` | `POST .../subscriptions/provision`（`externalUserId`/`externalOrderNo`/`endpointId:string`/`planType`/`durationDays`/`trafficLimitBytes`/`speedLimitMbps`/`clientLimit`），一律 `202` | 两步放行取消，改为异步 + Webhook 结案 |
| `POST .../subscriptions/{id}/release` | （删除，被 Webhook `subscription.delivered` 替代） | 自动秒开由 Agent 部署就绪触发；人工节点由控制台放行触发 |
| `GET .../subscriptions/{id}` | `GET /api/service/subscriptions/{id}`（§5.1g 对账查询，不泄露 token） | 轮询对账改为事件驱动，查询仅供对账/排障 |
| `extend {duration_seconds, traffic_quota_bytes, order_item_id}` 时间+额度捆绑 | `extend {durationDays, externalOrderNo}` 只延时间 | 额度拆分到 `quota` |
| `quota {delta_bytes, order_item_id}` | `quota {addTrafficBytes, resetExhaustedStatus}` | 新增解封开关 |
| `revoke {reason?}` → `{subscription_id, status}` | `revoke {reason, operator}` → `{subscriptionId, releasedAt}` | 字段对齐 |
| 幂等键 `order_item_id`（`external_ref`） | 幂等键 `externalOrderNo` | 续费每次用新订单号（旧 `subscription_operations` 语义延续） |
| `code: 0` + HTTP 200 | `code` 对齐 HTTP（`202` / `200`） | 包络变更 |

## 6. Agent 控制面 API（xray-agent）

统一前缀 `/api/agent/v1`，鉴权 `X-Agent-Token: <control_token>`（`AgentAuth`），外壳 `{code,message,data}` 或 `{code,error,message}`。实现见 `internal/handler/agent_sync.go:19`、`internal/handler/agent_auth.go:29`。

### 6.0 通用约定

| 项 | 说明 |
| --- | --- |
| 鉴权头 | `X-Agent-Token: <agent.control_token_ciphertext>`，缺失/错误返回 `401` `{code:401,error:"ERR_INVALID_TOKEN"}`；`status=disabled` 的 Agent 直接 `401` |
| 越权 | `endpoint_id` 非绑定时返回 `403` `{code:403,error:"ERR_FORBIDDEN",message:"agent not bound to endpoint"}`（`internal/handler/agent_auth.go:60`） |
| 成功外壳 | `{code:0,message:"success",data:{...}}` |
| 失败外壳 | `{code:<httpStatus>,message:"...",error:"ERR_*"} `，通过 `internal/handler/agent_sync.go:839` 的 `respondAgentErr` 返回 |

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/api/agent/v1/heartbeat` | 心跳上报，驱动 `agent_nodes.status=online`、`last_heartbeat_at`、`xray_status` 与 `grant.readiness.agent_online`（就绪语义 `conn && xray`） |
| `GET` | `/api/agent/v1/deployments` | 拉取期望部署（支持 `endpoint_id`/`since_revision`/`limit`/`cursor` 增量分页） |
| `POST` | `/api/agent/v1/deployments/report` | 上报 `applied_state`，单调 `revision` 冲突检测 |
| `POST` | `/api/agent/v1/traffic/report` | 流量上报，`report_id` 去重 24h 幂等 |
| `POST` | `/api/agent/v1/state/sync` | 全量对账，返回 `drift`（add/update/remove）与 `conflicts` |
| `GET` | `/api/agent/v1/config` | 拉取全量 Xray 拓扑（含 `dns/policy/log` 透传）与 `revision` |
| `POST` | `/api/agent/v1/config/report` | 回报拓扑应用结果 `{revision, applied, error}`，驱动 `applied_config_revision/last_config_error/config_status` |
| `POST` | `/api/agent/v1/commands/{id}/result` | 回报运维指令执行结果 `{status:succeeded\|failed, output, error}`；待执行指令随心跳响应 `pending_commands` 下发，心跳响应另带 `latest_config_revision` |

详见 `docs/spec/noder-alignment.md` 与 `docs/e2e/xray-agent-integration.md`。

### 6.1 心跳 `POST /api/agent/v1/heartbeat`

Agent 定时（建议 15s）上报，Noder 置 `status=online`、`last_heartbeat_at=now`、`metadata`，
并按 `xray_running/xray_status` 刷新 `xray_status/xray_updated_at`，对 `endpoints[].ready=true` 的绑定刷新 `endpoint_agent_bindings.last_sync_at`。

**Request**

```http
POST /api/agent/v1/heartbeat
X-Agent-Token: <control_token>
Content-Type: application/json
```

```json
{
  "agent_version": "1.0.0",
  "xray_version": "1.8.24",
  "hostname": "line-hk-01",
  "capabilities": ["xray.vless", "xray.vmess", "xray.trojan", "xray.shadowsocks", "traffic"],
  "xray_running": true,
  "endpoints": [
    {"endpoint_id": 2, "inbound_tag": "in-443", "ready": true}
  ]
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `agent_version` | 否 | Agent 版本，写入 `metadata` |
| `xray_version` | 否 | Xray-core 版本 |
| `hostname` | 否 | 主机名 |
| `capabilities` | 否 | 能力集 |
| `xray_running` | 否 | **三态主信号**：`true`→xray online，`false`→xray offline；缺失=老 Agent，按 `xray_offline` 处理。详见 `docs/spec/agent-xray-status.md` |
| `xray_status` | 否 | 兼容字符串：`healthy/online/running/up/ok`→online，`degraded/down/offline/stopped/unhealthy/error/failed`→offline，`unknown`/空→不覆盖；与 `xray_running` 并存时以前者为准 |
| `endpoints` | 否 | 端点就绪列表；`ready=true` 时刷新 `last_sync_at` |
| `endpoints[].endpoint_id` | 是 | 端点 ID |
| `endpoints[].inbound_tag` | 否 | 入站 Tag |
| `endpoints[].ready` | 否 | 是否就绪 |

**Response 200**

```json
{"code":0,"message":"success","data":{"server_time":"2026-11-10T04:00:00Z","sync_interval_sec":15}}
```

| 字段 | 说明 |
| --- | --- |
| `server_time` | RFC3339 服务端时间 |
| `sync_interval_sec` | 建议下次拉取间隔，固定 `15` |

**Failure**

```json
{"code":401,"error":"ERR_INVALID_TOKEN","message":"missing X-Agent-Token"}
{"code":401,"error":"ERR_INVALID_TOKEN","message":"invalid agent token"}
```

### 6.2 拉取期望部署 `GET /api/agent/v1/deployments`

**Request**

```http
GET /api/agent/v1/deployments?endpoint_id=2&since_revision=1710000000100&limit=500&cursor=0
X-Agent-Token: <control_token>
```

| 参数 | 必填 | 说明 |
| --- | --- | --- |
| `endpoint_id` | 否 | 按端点过滤；缺省返回该 Agent 全部 `status=active` 绑定的端点 |
| `since_revision` | 否 | 仅返回 `CAST(revision AS INTEGER) > since_revision` 的条目 |
| `limit` | 否 | 默认 `500`，最大 `2000`，超出截断；内部 `limit+1` 探测 `has_more` |
| `cursor` | 否 | 基于 `offset` 的分页游标，非负整数 |

鉴权后按 `endpoint_id ASC, revision ASC, credential_id ASC` 排序（`internal/handler/agent_sync.go:146`）。

**Response 200**

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "agent_id": "ag_hk_01",
    "generated_at": "2026-11-10T04:00:00Z",
    "has_more": false,
    "next_cursor": null,
    "items": [
      {
        "deployment_key": {"credential_id": "cred_001", "endpoint_id": 2, "agent_node_id": "ag_hk_01"},
        "desired_state": "active",
        "revision": "1710000000100",
        "grant": {"grant_id": "grant_001", "status": "active", "format": "landing", "expires_at": "2026-12-09T12:00:00Z", "traffic_quota_bytes": 107374182400, "traffic_used_bytes": 200000},
        "endpoint": {"endpoint_id": 2, "inbound_tag": "in-443", "server_address": "1.2.3.4", "server_port": 443, "protocol": "vless"},
        "credential": {"credential_id": "cred_001", "scheme": "vless", "email": "c_cred_001@line-hk-01", "uuid": "8b9e59d9-...", "username": null, "password": null, "flow": "xtls-rprx-vision", "cipher": null}
      }
    ]
  }
}
```

| 字段 | 说明 |
| --- | --- |
| `desired_state` | `active`/`revoked`/`disabled`（`normalizeDesiredState`）；若 `grant` 已过期/超额或 `credential` 已撤销，会被服务端校正为 `disabled`/`revoked` |
| `revision` | 字符串单调递增，空为 `"0"` |
| `grant` | 取 `(credential_id,endpoint_id)` 最新 `active` 优先的 grant；`expires_at` 为 RFC3339，`status` 经 `effectiveGrantStatus` 计算 |
| `endpoint.inbound_tag` | 由 `node.EffectiveInboundTag()` 解析 |
| `credential.scheme` | `landing` 归一为 `vless`；`uuid`/`username`/`password`/`flow`/`cipher` 按协议填充（shadowsocks 取 `secret_config.method` 或 `node.method`） |
| `credential.email` | `c_<credential_id>@<endpoint.tag>` 幂等键（`internal/handler/agent_sync.go:314`） |
| `has_more`/`next_cursor` | `next_cursor` 为 `offset+limit` 的字符串，`has_more=false` 时为 `null` |

**Failure**

```json
{"code":401,"error":"ERR_INVALID_TOKEN","message":"unauthorized"}
{"code":403,"error":"ERR_FORBIDDEN","message":"agent not bound to endpoint"}
```

### 6.3 上报部署结果 `POST /api/agent/v1/deployments/report`

批量回传本地 Xray 收敛结果，仅在 `applied_state` 变更时调用。

**Request**

```http
POST /api/agent/v1/deployments/report
X-Agent-Token: <control_token>
Content-Type: application/json
```

```json
{
  "items": [
    {
      "credential_id": "cred_001",
      "endpoint_id": 2,
      "applied_state": "active",
      "revision": "1710000000100",
      "applied_at": "2026-11-10T04:00:05Z",
      "error": "",
      "xray_user_key": "c_cred_001@line-hk-01"
    }
  ]
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `credential_id` | 是 |  |
| `endpoint_id` | 是 | 需已绑定，否则整批 `403` |
| `applied_state` | 是 | `active`/`revoked`/`disabled`/`failed`，其他归一为 `unknown` |
| `revision` | 是 | 本次应用的期望版本；`report_rev < db_rev` 判 `stale_revision` |
| `applied_at` | 否 | RFC3339，解析失败用服务端 `now` |
| `error` | 否 | 非空写入 `last_error`，空则 `NULL` |
| `xray_user_key` | 否 | 透传字段，当前仅日志 |

**Response 200**

```json
{"code":0,"message":"success","data":{"accepted":1,"conflicts":[{"credential_id":"cred_old","endpoint_id":2,"reason":"stale_revision","current_revision":"1710000000200"}]}}
```

| `reason` | 含义 |
| --- | --- |
| `not_found` | `(credential_id,endpoint_id,agent_node_id)` 无部署 |
| `stale_revision` | `report_rev < current_rev`，拒绝更新 |
| `update_failed` | DB 更新失败 |

成功时 `SET applied_state, last_sync_at=applied_at, last_error, revision`（`internal/handler/agent_sync.go:425`）。

### 6.4 流量上报 `POST /api/agent/v1/traffic/report`

**Request**

```http
POST /api/agent/v1/traffic/report
X-Agent-Token: <control_token>
Content-Type: application/json
```

```json
{
  "report_id": "b1b0f580-c081-42cb-b70d-327c1514781a",
  "endpoint_id": 2,
  "observed_at": "2026-11-10T04:20:00Z",
  "items": [
    {"credential_id": "cred_001", "grant_id": "grant_001", "uplink_bytes": 5242880, "downlink_bytes": 5242880}
  ]
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `report_id` | 是 | 全局唯一幂等键，缺失 `400 ERR_BAD_REQUEST` |
| `endpoint_id` | 否 | 若提供则校验绑定，非绑定 `403` |
| `observed_at` | 否 | 观测时间 |
| `items[].credential_id` | 否 | 与 `grant_id` 二选一；`grant_id` 优先 |
| `items[].grant_id` | 否 | 有则 `SET traffic_used_bytes += delta, traffic_updated_at=now WHERE id=?` |
| `items[].uplink_bytes`/`downlink_bytes` | 是 | `delta = uplink+downlink`，`<=0` 跳过；无 `grant_id` 时按 `credential_id (+endpoint_id)` 批量加算 |

**去重**：`INSERT agent_traffic_reports(report_id, agent_node_id)` 冲突即判重复，直接返回 `{accepted:true}` 不再加算；后台 `DELETE created_at < now-24h` 清理（`internal/handler/agent_sync.go:519`）。

**Response 200**

```json
{"code":0,"message":"success","data":{"accepted":true}}
```

**Failure**

```json
{"code":400,"error":"ERR_BAD_REQUEST","message":"report_id is required"}
{"code":403,"error":"ERR_FORBIDDEN","message":"agent not bound to endpoint"}
```

### 6.5 全量对账 `POST /api/agent/v1/state/sync`

Agent 上报本地全量 `present` 集合，Noder 对比期望 `credential_deployments` 计算 `drift`，驱动 Agent 增删改。

**Request**

```http
POST /api/agent/v1/state/sync
X-Agent-Token: <control_token>
Content-Type: application/json
```

```json
{
  "items": [
    {"credential_id": "cred_001", "endpoint_id": 2, "applied_state": "active", "revision": "100", "present": true},
    {"credential_id": "cred_002", "endpoint_id": 2, "applied_state": "active", "revision": "200", "present": false}
  ]
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `credential_id` | 是 | 空或缺失计入 `conflicts: invalid_argument` |
| `endpoint_id` | 是 | `<=0` 计 `invalid_argument`；未绑定计 `not_bound` |
| `applied_state` | 否 | 归一 `active`/`revoked`/`disabled`/`failed`/`unknown` |
| `revision` | 否 | 字符串版本 |
| `present` | 否 | 是否在 Agent 本地存在，缺省 `true` |

**Response 200**

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "drift": [
      {"credential_id": "cred_001", "endpoint_id": 2, "action": "add", "desired_state": "active", "revision": "100", "reason": "missing_on_agent"},
      {"credential_id": "cred_002", "endpoint_id": 2, "action": "update", "desired_state": "active", "revision": "300", "reason": "revision_mismatch"},
      {"credential_id": "cred_003", "endpoint_id": 2, "action": "remove", "desired_state": "revoked", "revision": "400", "reason": "desired_revoked"},
      {"credential_id": "cred_extra", "endpoint_id": 2, "action": "remove", "reason": "not_desired"}
    ],
    "conflicts": [
      {"credential_id": "cred_x", "endpoint_id": 999, "reason": "not_bound"},
      {"credential_id": "", "endpoint_id": 2, "reason": "invalid_argument"}
    ],
    "next_sync_sec": 30,
    "server_time": "2026-11-10T04:00:00Z"
  }
}
```

| `drift.action` | 触发条件 |
| --- | --- |
| `add` | 期望 `active` 但 Agent `present=false` 或无上报 |
| `update` | `present=true` 且 `applied_state != desired` 或 `revision` 不一致 |
| `remove` | 期望 `revoked`/`disabled` 但 Agent 仍 `present=true`，或 Agent 侧多余条目 `not_desired` |

`reason` 枚举：`missing_on_agent`/`state_mismatch`/`revision_mismatch`/`desired_revoked`/`not_desired`。服务端同时 `SET last_sync_at=now, last_error`（`drift: present=false` 时写 `drift: present=false`/`drift: missing on agent`，否则 `NULL`）。

| 字段 | 说明 |
| --- | --- |
| `next_sync_sec` | 固定 `30` |
| `server_time` | RFC3339 |

**Failure**

```json
{"code":401,"error":"ERR_INVALID_TOKEN","message":"unauthorized"}
```

## 7. 客户端 API（Windows 私有客户端，P1）

> 完整字段契约以 [Client API v1 Spec](client-api-v1.md) 为准。本节只记录 Noder 已实现的路由与关键行为差异。

统一前缀 `/api/v1/client`，除登录/刷新外均需 `Authorization: Bearer <access_token>`（JWT，`exp 15min`）。错误外壳 `{code,msg,detail}`，其中 `code` 为业务码（如 `40101`）、`msg` 为英文原因（`AUTH_FAILED / TOKEN_EXPIRED / REFRESH_EXPIRED / DEVICE_KICKED / DISABLED / REVOKED / DEVICE_LIMIT_EXCEEDED / RATE_LIMITED`）。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `POST` | `/api/v1/client/auth/login` | 用户名密码换双 token 并注册/更新设备。`{username,password,device_id,device_name?,platform?}`。设备超限 `409 {code:40901,msg:DEVICE_LIMIT_EXCEEDED}`；禁用 `403 DISABLED` |
| `POST` | `/api/v1/client/auth/refresh` | `{refresh_token,device_id}`，旋转刷新 token。旧 token 立即作废，重放返回 `401 REFRESH_EXPIRED` |
| `POST` | `/api/v1/client/heartbeat` | 保活 + 准入闸门（`intent: connect\|keepalive`）。`allowed==false` 时客户端必须立即断开。`reason: OK\|EXPIRED\|TRAFFIC_EXHAUSTED\|DEVICE_LIMIT\|KICKED\|REVOKED\|DISABLED` |
| `GET` | `/api/v1/client/nodes` | 裸节点参数（本地拼装 xray.json）。`{template_version,nodes[]}`，`nodes[]` 字段同 spec §4 |
| `GET` | `/api/v1/client/devices` | 在线设备列表。`is_online = last_heartbeat_at > now-5min` |
| `POST` | `/api/v1/client/devices/:id/kick` | 踢掉指定设备，`204` 无 body。被踢设备后续调用返回 `401 DEVICE_KICKED` |

实现要点（`internal/handler/client.go`）：

- 登录密码为管理端 `POST/PUT /api/users` 的 `login_password` 字段（bcrypt 落库 `user.password_hash`）；未设置时回退比对 legacy `user.password` 明文。
- 设备表 `client_devices`（`device_uuid` 唯一，单设备单 refresh token，kick 置 `kicked=true` 并清空 token）。
- 设备上限默认 `3`，可通过 `PUT /api/settings {"client_device_limit": "{\"limit\":5}"}` 或纯数字覆盖。
- JWT 为自研 HS256（标准库，无外部依赖），密钥 `CLIENT_JWT_SECRET`（未设置时回退 `ADMIN_SECRET_TOKEN`）；编译注入 `ClientAPIBaseURL/ClientVersion` 见 spec §8。
- 心跳同时是准入闸门：用户禁用 → `DISABLED`；无可用 grant → `EXPIRED`；额度用尽 → `TRAFFIC_EXHAUSTED`；全撤销 → `REVOKED`；超设备数 → `DEVICE_LIMIT`。

## 8. 配置与安全提示

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `ADMIN_SECRET_TOKEN` | `admin-secret` | 管理 API 密钥 |
| `CLIENT_JWT_SECRET` | 回退 `ADMIN_SECRET_TOKEN` | 客户端 access_token 签名密钥，生产建议独立设置 |
| `PORT` | `8000` | HTTP 监听端口 |

Noder 侧 Webhook 相关配置存 `AppSetting`（见 §5.5）：`mall_webhook_url`（Mall 接收端点）、
`noder_webhook_secret`（HMAC 签名密钥，与 Mall 线下约定）。

生产环境务必修改 `ADMIN_SECRET_TOKEN` 并使用 HTTPS。用户 Token、UUID、密码和
共享下载 Token 会出现在 API 响应或 URL 中，不应写入公开日志。
