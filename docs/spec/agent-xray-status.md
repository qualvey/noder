# Agent 三态对接（`online / xray_offline / offline`）

状态：已定稿（2026-11-21）。Noder 为唯一真相源，Agent 只上报存活事实。

## 1. 三态定义

| Noder 展示 `state` | 含义 | 派发门禁 `agentOnline` |
| --- | --- | --- |
| `online` | 连接在线（心跳 90s 内）且 xray 在线 | `true`，可下发/交付 |
| `xray_offline` | 连接在线，但 xray 不活或从未上报（`unknown` 按离线） | `false`，阻塞，watchdog 入队 `XRAY_OFFLINE`（事故态） |
| `offline` | 连接不存活（心跳超 90s） | `false`，watchdog 入队 `AGENT_OFFLINE` |
| `disabled` | 管理员禁用（`PUT /api/agents/{id} {"status":"disabled"}`），心跳直接 `401` | `false` |

判定（`internal/handler/agents.go:agentDisplayState`）：`disabled > offline > xray_offline > online`。

## 2. Agent 要改什么（唯一必填项）

`POST /api/agent/v1/heartbeat` 新增可选字段（缺失 = 老 Agent，按 `xray_offline` 处理）：

```json
{
  "agent_version": "1.2.0",
  "xray_version": "1.8.24",
  "hostname": "line-hk-01",
  "capabilities": ["xray.vless", "traffic"],
  "xray_running": true,
  "endpoints": [{"endpoint_id": 2, "inbound_tag": "in-443", "ready": true}]
}
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `xray_running` | 否（强烈建议填） | 主信号：`true`→xray online，`false`→xray offline。每 15s 随心跳上报 |
| `xray_status` | 否（兼容用） | 字符串形态：`healthy/online/running/up/ok`→online；`degraded/down/offline/stopped/unhealthy/error/failed`→offline；`unknown`/空→不覆盖。`xray_running` 与它同时出现时以前者为准 |

Response 不变：`{code:0,data:{server_time,sync_interval_sec:15}}`。

### Agent 侧存活探测建议（Go 伪代码）

```go
// 每次心跳前探测一次，失败即报 false，不要缓存成功状态。
running := xray.Probe() // 二选一：
//  a) вызыва API：GET http://127.0.0.1:<stats-port>/stats（需 xray 开 stats inbound）；
//  b) 进程级：xray 进程存在 && 最近一次 `GetStats`/`AddUser` 调用成功且在 60s 内。
req := Heartbeat{XrayRunning: &running, ...}
```

要点：

1. **xray 重启/崩溃必须在下一次心跳（≤15s）内翻为 `false`**，不要等 health/report。
2. `health/report` 的 `dimensions.xray` 仍可上报（排障用），但**不参与**派发门禁，门禁只看心跳。
3. 刚升级、xray 尚未启动时报 `false`，Noder 会显示 `xray_offline` 并阻塞下发——这是预期的事务语义。

## 3. Noder 行为（Agent 侧可见的影响）

* 心跳仍 `SET status='online'`（连接态），另持久化 `xray_status + xray_updated_at`（`agent_sync.go:AgentHeartbeat`）。
* `GET /api/agents`、`GET /api/agents/{id}`、`GET /api/endpoints/{id}/bindings` 新增 `state/xray_status/xray_online/xray_updated_at`；`is_online` 改为**就绪语义**（`conn && xray`），`?state=` 支持服务端过滤。
* `provision 202` 的 `dispatch.agentOnline=false` 当 `xray_offline`；`awaiting-dispatch` 徽标计入该单；watchdog 超 10min 入队 `subscription.provision_failed`，`errorCode=XRAY_OFFLINE`（连接断则为 `AGENT_OFFLINE`）。
* `deliverGrant` 仍在 `applied=active` 回执后翻 active；回执本身隐含 xray 已恢复可写。

## 4. 联调步骤

1. Agent 发 `xray_running:true` 心跳 → `GET /api/agents` 该行 `state=online`。
2. 停 xray（不断 agent）→ 15s 内 `state=xray_offline`，`agentOnline=false`；`provision` 新单进入 `waiting_agent` 且不交付。
3. 恢复 xray → 回 `online`，积压部署由 Agent `deployments` 拉取后 `report applied=active` 触发交付。
4. 断 agent（停心跳 90s）→ `state=offline`。

## 5. 升级窗口注意

* 老 Agent（不发新字段）在升级前**全部显示 `xray_offline`**（决定：unknown 算离线）。先升 Noder 再升 Agent 是安全的（阻塞生效），但运维会看到大面积黄色——属预期，不是故障。
* 回滚：Noder 回滚即恢复旧二态语义；Agent 新字段会被旧 Noder 忽略（JSON 未知字段丢弃）。
