# 用户启用/停用状态说明（预留字段）

> 结论先行：`User.is_active` / `User.status` 仅是后端预留的**整户级熔断字段**，目前没有任何已接通的业务场景会触发停用，前端不应展示该状态。真正承载业务停用的机制在下层对象（AccessGrant / Credential / ClientDevice / Agent）。

## 1. 现象

用户表（`user`）有两个同步字段：

| 字段 | 类型 | 默认值 | 定义位置 |
|---|---|---|---|
| `is_active` | bool | `true` | `internal/model/models.go` 中 `User` 结构体 |
| `status` | string | `'active'`，另一取值为 `'disabled'` | 同上 |

创建用户时不传 `is_active` 默认启用；显式传 `false` 则同步写 `status='disabled'`（`internal/handler/users.go` 的 `CreateUser`）。更新用户时 `is_active` 与 `status` 互相同步，只接受 `active|disabled`（同文件 `UpdateUser`）。API 响应同时返回两个字段（`UserReadResp`，其中 `status` 由 `effectiveUserStatus` 推导：优先取已存 `status`，为空时按 `is_active` 派生）。

前端此前据此在用户列表显示「已启用/已停用」徽章，并参与模糊搜索——这与实际业务脱节（见下文决策）。

## 2. 目前没有业务场景会触发用户停用

对全仓代码的核查结论：**唯一能把用户写成停用的路径是管理员直接调用 `PUT /api/users/{id}` 传 `{"is_active": false}` 或 `{"status": "disabled"}`（或直接改库）**。不存在以下任何触发源：

- **无自动停用**：没有定时任务、到期、流量超限、续费失败等逻辑写用户状态。
- **无 UI 入口**：管理台用户表单（`web/src/components/UserFormModal.vue`）的保存 payload 只含 `name/remark/config_override/token`，从不发送 `is_active/status`，界面上无法停用/启用用户。
- **无商城契约**：Mall 侧接口（`POST /api/service/users/register`、`/api/service/subscriptions/{provision,extend,quota,revoke}`、`cancel-by-external-order-no`，见 `internal/handler/service_socks5.go` 的 `RegisterServiceRoutes`）没有用户冻结/解冻字段；注册与 provision 建用户时固定 `IsActive: true`（`internal/handler/service.go`、`internal/handler/service_subscription.go` 的 `findOrCreateServiceUser`）。
- **退款/撤销不动用户**：订阅撤销只把 AccessGrant 置 `revoked`、Credential 置 `revoked` 并下发撤销部署（`internal/handler/service_subscription.go` 的 `RevokeSubscription`），User 行不受影响。

## 3. 真正的业务停用都在下层

| 业务场景 | 实际机制 | 状态位置 |
|---|---|---|
| 退款、退订、强制收回 | grant + credential 置 `revoked`（按订单隔离，同用户其他订阅不受影响） | AccessGrant / Credential |
| 到期 | grant 派生 `expired` | AccessGrant |
| 流量用尽 | grant 派生 `exhausted`（`traffic_exhausted`） | AccessGrant |
| 单个凭证停用 | credential `status=disabled`，部署期望下发 `disabled`（`internal/handler/domain.go`） | Credential |
| 踢设备下线 | `ClientDevice.Kicked` | ClientDevice |
| 节点/机下线 | Agent `status=disabled`（有管理台开关）；Endpoint `is_active=false` | Agent / Endpoint |

因此，一个用户的所有订阅都已到期/撤销时，用户行依然是启用状态——这是预期行为，不要据此认为数据不一致。

## 4. 消费侧闸门（为何保留后端字段）

停用一旦发生，后端所有准入入口都会全局阻断，这是预埋且有效的：

- **订阅链接**：`/sub`、`/mihomo`、`/xray`、`/node`、`/api/user/verify` 等经 `getActiveUser` / `resolveSubGrant` 校验 `is_active`（`internal/handler/subscription.go`），停用返回 401。
- **Client API v1**：登录、刷新、鉴权中间件、心跳准入（`evaluateClientAllowed`）均查用户状态，停用返回 `403 DISABLED` 或心跳 `reason=DISABLED`（`internal/handler/client.go`、`docs/client-api-v1.md`）。
- **测试规格**：TC-USER-003 将「用户停用全局订阅阻断」定为 P0 用例（`docs/testing/test_cases.md`）。

注意一个已知边界：用户停用**不会联动 Agent 部署**。停用不生成 `desired=disabled/revoked` 部署，Agent 拉取部署时只校验 grant/credential 可用性（`internal/handler/agent_sync.go` 的 `buildDeploymentItem`），已下发到 Xray 的凭证不会被撤下。它是控制面准入闸，不是数据面熔断。

## 5. 唯一潜在相关业务：封禁 / 临时停用（未接通）

从语义上，用户级开关唯一有价值的用途是**整户级可逆冻结**：账号 token 泄露、被滥用或共享、商城侧账号被风控冻结时，一次性阻断该用户全部订阅与客户端登录，同时保留 grant/credential/订单关系，解冻即恢复。而逐个 `revoke` 是不可逆的（revoked 后 `extend` 返回 40901），无法表达「先冻结、待核查后恢复」。

该用途目前**没有任何接通**：无触发接口、无管理台操作、无审计记录（无停用原因/操作人/时间字段，`UpdateUser` 也不落日志，与订阅 revoke 的 `reason/operator` 日志形成对照）。

## 6. 本次决策（2026-12-20）

1. **前端移除用户启用/停用展示**：用户列表删除状态列（`web/src/components/UserTable.vue`），模糊搜索不再以启用/停用词匹配用户（`web/src/views/UsersView.vue`），状态列相关 i18n key 一并移除。后端 API 仍返回 `is_active/status`，前端类型中保留该字段仅作契约对齐，不消费、不展示（`web/src/types.ts` 的 `User` 接口）。
2. **后端字段与闸门保留不动**：不删除字段、不改创建/更新接口、不改订阅/客户端校验逻辑，避免破坏未来封禁/临时停用能力的接通基础与既有契约。
3. **其他对象的启用/停用展示不受影响**：Endpoint、Agent、DistFile、内核版本、TemplateBranch、Credential 均有真实开关与业务语义，照常展示（`common.enabled/disabled` 等文案继续保留）。

## 7. 若将来启用该能力，需先补齐

- **触发源**：商城侧按 `external_id` 的冻结/解冻契约，或管理台受控操作入口，二选一并明确语义边界。
- **管理台**：开关 + 二次确认 + 状态筛选（设计稿 `.stitch/designs/users-redesign-prompt.md` 已有统计卡/筛选描绘，但未落地、且不应在无触发源时先行上线）。
- **审计**：停用原因、操作人、停用/恢复时间落库。
- **Agent 联动**：停用时为该用户全部 credential 生成 `desired=disabled` 部署并随拉取生效，恢复时再下发 `active`。
- **一致性**：保持 `is_active` 与 `status` 双写同步；任何读路径不得只信其中一个字段而与另一端不一致（当前后端校验为「任一停用即阻断」）。

## 8. 相关文件索引

- 模型与接口：`internal/model/models.go`（`User`）、`internal/handler/users.go`（创建/更新/读投影、`effectiveUserStatus`）
- 准入闸门：`internal/handler/subscription.go`、`internal/handler/client.go`、`docs/client-api-v1.md`、`docs/api.md`
- 下层停用：`internal/handler/service_subscription.go`（revoke/cancel）、`internal/handler/domain.go`（credential 状态与部署期望）、`internal/db/domain.go`（grant 可用性）
- 前端（本次移除展示）：`web/src/components/UserTable.vue`、`web/src/views/UsersView.vue`、locale 中 `users.colStatus` 等 key
- 测试规格：`docs/testing/test_cases.md` TC-USER-003、`docs/testing/test_strategy.md`
