# 用户接入点与凭证统一编辑工作指南

> 日期：2026-12-20
> 状态：P0、P1、P2-A 已落地（弹窗保留嵌套过渡形态，扁平化后置，见 §5；P2-B 接入点换绑默认不做）
> 定位：把已定稿的领域模型（`docs/spec/domain_model_er.md`）落到管理台交互上——正名行内两个入口、统一接入点创建、明确共享/孤立凭证的编辑规则，并给出分阶段可勾选清单。本文不改变领域模型；如与代码现状冲突，以代码为准并回写本文。
> 关联代码：`web/src/components/UserFormModal.vue`、`UserCredentialsModal.vue`、`UserTable.vue`、`internal/handler/domain.go`、`internal/handler/users.go`、`internal/handler/domain_credential_test.go`

---

## 0. 一页结论

1. **领域模型已经成熟，不需要重做。** Credential 是用户名下的独立资源；AccessGrant（接入点）引用它；一个凭证可被多个接入点共享，也可暂时不被任何接入点引用（孤立）。
2. **行内两个入口保留，但必须正名**：铅笔 = 编辑用户本体；钥匙 = 编辑用户的接入点与凭证。旧版“添加用户时内嵌端点卡片”那套已被钥匙弹窗替代（提交 `b86c80c`），不要回退。
3. **接入点是一套编辑体验、两个保存边界**：新建接入点是一个表单、一次原子提交（新建或选择已有凭证）；编辑时，接入点参数与凭证材料分属两个聚合、分别保存，凭证材料改动必须展示影响范围。
4. **实施分三段**：P0 文案正名（无接口变化）→ P1 统一新建/编辑接入点体验（前端为主）→ P2 两个决策门（独立创建凭证、接入点换绑凭证），默认不做，立项后再设计。

---

## 1. 术语表（全项目统一称呼）

| 术语 | 代码对象 | 含义 | 易混点 |
|---|---|---|---|
| 用户本体 | `User` | 姓名、备注、订阅/下载 Token、`config_override` | Token 是控制面准入（`/sub`、`/dl`），不是节点材料 |
| 入口机 | `Endpoint`（代码中类型名 `Node`） | 机器级实体：地址、端口、协议 | “节点”一词在代码中指机器，在下面“用户节点”中指实例，两者不可混 |
| 凭证 | `Credential` | 用户名下的独立认证材料资源：scheme、UUID/用户名/密码 | 归属 User，不归属任何单台入口机 |
| 接入点 | `AccessGrant`（前端称“有效实例”） | 用户对某台入口机的访问授权：状态、周期、配额、到期等参数，并引用一个凭证 | 界面文案统一称“接入点”，代码标识符不改名 |
| 用户节点 | 动态组装 | Endpoint + AccessGrant + 其引用 Credential 材料的运行时视图，没有独立表（见 `domain_model_er.md` §5） | 不是持久化实体 |
| 凭证身份 | `credential_id` | 稳定 ID，派生部署邮箱 `c_<credential_id>@<入口标识>`，用于 Agent 部署与计量 | 与可轮换的 `uuid_value` 不是一回事 |
| 凭证材料 | `uuid_value` / `username` / `password` | 实际用于节点认证的秘密，密码不回显 | 用户 Token 与此无关 |

## 2. 已定稿的业务规则与不变量

以下规则已在后端实现并有测试覆盖，本指南的所有前端改动必须遵守，不得放松：

- **R1 归属**：Credential 只属于一个 User，禁止跨用户共享/选择（后端校验 `credential.user_id == user_id`，`domain.go` CreateAccessGrant）。
- **R2 引用完整性**：AccessGrant 必须同时有 User、Endpoint、Credential；Credential 可以没有 AccessGrant，此时为孤立（待绑定）状态。
- **R3 共享语义**：同一 Credential 可被同一用户的多个 AccessGrant 引用。编辑材料等于修改源头，影响全部引用它的接入点及 Agent 部署，必须在界面明示影响范围。
- **R4 身份与材料分离**：换 UUID 只改 `uuid_value` 材料，不改变 `credential_id` 与派生邮箱，计量键稳定。
- **R5 删除语义分层**：删接入点只删 grant，凭证保留为孤立资源（可复用或单独删除）；删凭证仅允许孤立凭证。后端测试 `TestDeleteOrphanCredential` 覆盖“有 grant 时拒删、删光 grant 后可删”。
- **R6 商城锁定（方案 A）**：`external_ref` 非空的 grant 为商城所有，Node 通用写接口一律拒绝修改（前端禁用 + 后端 409）；含商城 grant 的凭证同样锁定换料，且不能再被手工绑定新接入点，只能用 `credential_mode=new` 建独立凭证。后端测试 `TestMallManagedAccessGrantLocked`。
- **R7 唯一性**：同一 `(endpoint_id, credential_id)` 不允许两条 active/pending grant；同一入口机上再开实例必须换新凭证（后端 409）。
- **R8 材料按协议**：vless/anytls 用 UUID，tuic 用 UUID+密码，socks 用用户名+密码。新建凭证时显式传入材料优先，缺省按协议自动生成（`buildManualCredential`，`domain.go`）。
- **R9 绑定不可变（现状）**：grant 的 `endpoint_id`/`credential_id` 不在更新接口内（`AccessGrantUpdateInput` 无这两个字段），创建后不可换绑。P1 不改此规则；换绑单独立项（见 §7 P2）。
- **R10 密码只写**：密码不下发、不回显；编辑时留空不改、填新值覆盖；凭证更新只传改过的字段，保存后自动重新下发到已绑定 Agent。

## 3. 历史沿革：为什么不能回退到旧端点卡

旧版添加/编辑用户弹窗内嵌 `UserFormEndpoints`/`UserFormEndpointCard`，每行自带 `node_id/tag/is_active/is_urltest/uuid/password` 并可排序。问题在于行内 UUID 字段制造了“隐性共享”：批量加节点时同一个默认 UUID 被复制到多行，看起来各行独立，实际同源；后来改一行，其余行静默分叉；删行即销毁该行材料（可能正是别行同源材料）。

提交 `b86c80c` 已删除这套组件并收口为钥匙弹窗唯一权益入口，同时后端让 `POST/PUT /api/users` 拒绝废弃字段，任何前端改动都**禁止**把 uuid/password/endpoints/node_ids 重新加回用户表单（回归测试 `TestUserWriteRejectsDeprecatedFields`）。

## 4. 现状盘点（代码事实）

### 4.1 后端：已就绪，P0/P1 基本不动

| 能力 | 状态 | 证据 |
|---|---|---|
| 凭证/接入点增删改查、观测总览 | 已有 | `domain.go` 路由 `/api/credentials`、`/api/access-grants`；`GET /api/admin/users/{id}/credentials` |
| 新建接入点选已有凭证（`credential_mode=existing`） | 已有 | `CreateAccessGrant`，含同用户、TUIC 密码、商城锁定、重复绑定校验 |
| 新建接入点同时新建凭证（`credential_mode=new`，可选手输材料） | 已有 | `buildManualCredential`：材料显式优先、缺省按协议生成，与建 grant 原子同提交 |
| 材料轮换差分提交 + 自动下发 | 已有 | `UpdateCredential` / `TestUpdateCredentialRotateUUID` |
| 孤立凭证删除、商城锁定 | 已有 | `TestDeleteOrphanCredential`、`TestMallManagedAccessGrantLocked` |
| 独立创建凭证（无接入点） | 已有（P2-A 落地后） | `POST /api/credentials`（`CreateCredential`，AdminAuth）：`user_id`/`scheme`/可选材料，部署邮箱可手输、留空生成 `c_<credential_id>@manual`，状态 `pending_binding`；前端凭证池「新建凭证」表单 |
| 接入点换绑凭证/改入口机 | **不支持** | 更新入参无 `credential_id`/`endpoint_id` |

### 4.2 前端：模型正确，呈现滞后

| 问题 | 现状 |
|---|---|
| 入口命名 | 铅笔只改本体但叫“编辑”；钥匙 tooltip/标题仍叫“查看全量凭证”，没有体现“编辑接入点” |
| 内部两处编辑 | 凭证头“换 UUID”与实例行“管理”是两个割裂入口；用户按“一个节点”心智操作时要开两处 |
| 创建路径分叉 | “新建独立凭证”在弹窗顶部、“给已有凭证绑实例”藏在各凭证卡内，是同一件事的两种模式却分在两处；新建表单未暴露可选手输的 UUID/用户名/密码（后端已支持） |
| 共享影响提示不足 | 材料编辑提示只写“已保存将下发”，不列出将被影响的接入点/入口机清单；共享计数、孤立“待绑定”状态均无显式徽章 |
| 部署信息归属 | deployments 挂在凭证卡底部，与具体接入点（endpoint）对应不直观；但数据本身可按 `endpointId` 过滤到接入点卡 |

## 5. 目标信息架构

行内保留双入口、正名（不合并成一个按钮，用户本体的事与接入点的事生命周期不同）：

```text
用户行操作
├─ 基本信息（铅笔） → UserFormModal：name / remark / Token / config_override
└─ 接入点（钥匙）   → 接入点弹窗：接入点列表 + 凭证池（同一弹窗，两个分区）
```

接入点弹窗目标布局（P1）：

```text
{用户名} 的接入点与凭证                                [＋ 新建接入点]

接入点（AccessGrant）
┌ 节点卡：入口机名 (协议) · 状态 · 来源(手工/商城·锁定)
│         周期 · 已用/配额(进度条) · 到期
│         引用凭证：scheme · UUID(可复制) · 用户名 · [被 N 个接入点共享]
│         该入口机部署：desired/applied、Agent 在线、last_sync/error
│         [编辑接入点] [删除接入点]
└ …

凭证池（Credential，用户独立资源）
┌ 凭证卡：scheme · 组合状态 · desired/applied
│         材料：UUID、用户名（密码不回显）
│         绑定范围：<N 个接入点清单> 或 <待绑定（孤立）>
│         来源：手工 / 商城(含商城 grant 时全卡锁定)
│         [编辑材料] [以此新建接入点] [删除凭证，仅孤立时出现]
└ …
```

实施顺序允许过渡：P0 只正名与补提示；P1 再把列表扁平化为“接入点为主列表 + 凭证池”。若工期紧，P1 可先保留“凭证卡 → 其下接入点”的现有嵌套（数据本就是嵌套总览），只完成统一新建表单与影响提示，扁平化后置——但文案与规则必须先按本指南对齐。

## 6. 交互与保存规则（P1 验收口径）

### 6.1 保存边界：一套界面，两个聚合分别保存

| 动作 | 接口 | 说明 |
|---|---|---|
| 保存基本信息 | `PUT /api/users/{id}` | 与接入点弹窗无关，不夹带材料字段 |
| 新建接入点 | `POST /api/access-grants` 一次提交 | `credential_mode=new` 时可带手输材料（留空自动生成），同一事务建凭证+grant+部署期望；`existing` 时传 `credential_id` |
| 编辑接入点参数 | `PUT /api/access-grants/{id}` | 状态/周期/配额/已用清零/到期/限速等；不触碰凭证材料、不触发材料下发文案 |
| 编辑凭证材料 | `PUT /api/credentials/{id}` 差分 | 只传改过的字段与非空新密码；保存即下发到全部绑定 Agent |

禁止把“编辑接入点”做成一次点击同时改两个聚合的假事务。若同一张节点卡内同时展示两段表单、两个保存按钮各自独立，这是合格的；禁止无提示的串行双写。

### 6.2 共享与孤立的提示规则

- 材料编辑区顶部按绑定范围动态提示：
  - 孤立（0 个接入点）：`该凭证尚未绑定任何接入点，修改仅更新材料，不产生下发。`
  - 共享（≥2 个）：`该凭证被 N 个接入点共享，换料将同时影响：<入口机清单>，各端旧材料立即失效。` 保存按钮文案用“确认换料并下发”，不要用普通“保存”混过去。
  - 单绑定（1 个）：`保存后将下发到 <入口机>。`
- 引用凭证的接入点卡上显示共享计数徽章；从接入点卡点“编辑材料”应滚动/展开到对应凭证卡的编辑区，而不是在节点卡内复制一份可编辑材料字段（复制即重回旧模型的多源真相）。
- 删除接入点成功后提示：`接入点已删除，其引用凭证保留为孤立凭证，可继续复用或删除。`
- 孤立凭证卡显示“待绑定”徽章，并提供“以此新建接入点”（预填 `existing` 模式）作为主动作。

### 6.3 商城锁定在界面上的映射

- 商城来源接入点卡：参数编辑、删除全部禁用，显示“商城 · 已锁定，去商城后台处理”。
- 含商城 grant 的凭证卡：换料、删除、以及“以此新建接入点”全部禁用（后端 existing 模式绑新实例亦 409），提示“请新建独立凭证或前往商城后台”。
- 禁用只是体验层，安全边界仍以后端 409 为准（R6）。

### 6.4 新建接入点表单（统一入口）

一个表单完成，字段顺序：

1. 入口机（现有节点下拉，默认第一个未被同凭证占用的端点仅为 UX 提示，不作硬过滤）；
2. 接入点参数（状态、周期、配额、生效/到期，与现有 grant 表单一致）；
3. 凭证模式分段选择：
   - **新建凭证**：按所选入口机协议展示可选材料字段（vless/anytls：UUID；tuic：UUID+密码；socks：用户名+密码），每项标注“留空自动生成”，带随机按钮；提交时空值不传，后端生成。
   - **选择已有凭证**：下拉只列本用户的凭证，显示 scheme、材料摘要、绑定数；商城锁定凭证置灰并注明原因；与所选入口机协议不兼容的（按 §2 R8 映射，如 socks 入口机选 vless 凭证）置灰并注明“协议不匹配”。后端 existing 模式目前只硬校验 TUIC 密码存在，建议同步补 scheme 兼容校验并加测试，见 §7 P1-B3。
4. 提交后刷新总览并定位到新建接入点；重复绑定错误（409）时提示“该入口机已绑定此凭证，请为同一入口机新建独立凭证”。

## 7. 分阶段任务清单

### P0 — 正名与提示（无接口与数据变化，可独立先行）

- [x] `UserTable.vue`：铅笔 tooltip 改“基本信息”，钥匙 tooltip 改“接入点与凭证”（`users.credentials.actionTip`，zh/en 同步）。
- [x] 弹窗标题：`users.credentials.title` 改“{name} 的接入点与凭证”；分区标题 `instancesTitle` 改“接入点（入口机参数）”。
- [x] `UserFormModal.vue`：`credentialsHint` 改为引导新用户保存后点行内“接入点”完成开通（不再只说钥匙图标）；Token 标签明确为“订阅/下载 Token”，避免与节点凭证混淆（`UserFormCredentialInput` 组件名可保留，仅在注释中说明其服务的只是 Token）。
- [x] 凭证卡头增加绑定范围徽章：`N 个接入点` 或 `待绑定（孤立）`（数据取总览 `grants.length`，零后端改动）。
- [x] 材料编辑提示按绑定范围分三档文案（§6.2），替换现在单一的 `editHint` 硬编码（保留 key 或拆分为 `editHintOrphan/Single/Shared`，zh/en 同步）。
- [x] 删除接入点成功文案区分“凭证保留为孤立”语境（`instanceDeleted` 补充说明）。

验收：用户页两个行内入口 tooltip 能准确回答“这个改什么”；新建用户后可由提示一步进入接入点弹窗；明暗主题与窄屏弹窗不溢出（遵循 `web/AGENTS.md`：新代码优先 Tailwind 语义类、复用已有组件）。

### P1 — 统一创建与编辑体验（前端为主，后端仅补一项校验）

- [x] P1-A 统一新建接入点表单（§6.4）：合并现“顶部独立新建”与“卡内绑定新实例”两条路径为一个入口；`saveIndependentGrant`/`saveNewGrant` 收敛为一个提交函数按模式组装 payload（扩展现有 `AccessGrantCreateInput` 已有字段，无 API 变化）。前端只做非必填校验，UUID 格式等交给后端 400 回显。
- [x] P1-B1 接入点卡材料区只读化：显示引用凭证摘要、共享计数、“编辑材料”跳转到凭证卡编辑区；移除节点卡内重复的材料可编辑副本（现状本就无副本，保持即可，改的是入口动线）。
- [x] P1-B2 部署信息按接入点归位：凭证卡底部的 deployments 改为按 `endpointId` 过滤进对应接入点卡；凭证卡只留 desired/applied 与 Agent 总状态。
- [x] P1-B3（后端小项）existing 模式补 scheme 与入口机协议兼容校验（映射见 R8），与 TUIC 密码校验并列，补 `domain_credential_test.go` 用例；不兼容返回 400 说明期望 scheme。
- [x] P1-C 孤立凭证动线：凭证池中孤立卡给“以此新建接入点”（预填 existing），删除按钮保留仅孤立可见。

验收：见 §8 场景 1–10 全绿；`cd web && pnpm lint && pnpm build` 通过；后端相关测试通过。

### P2 — 决策门（默认不做，评审通过才立项）

**决策门 A：是否需要独立创建凭证（主动预置资源池）？**
现状孤立凭证只能被动产生。若业务要“先建凭证、后选型绑定”，才需要：

- [x] 后端新增 `POST /api/credentials`（AdminAuth）：入参 `user_id`、`scheme`、可选材料；校验用户存在、按 scheme 校验/生成材料；状态 `pending_binding`；首个凭证 `is_default` 逻辑与 `buildManualCredential` 对齐。
- [x] 先决设计问题：`buildManualCredential` 的派生邮箱带入口机后缀，独立凭证没有入口机，邮箱后缀规则须先定（不得与既有派生冲突、不得在后绑入口机时变更），并评估 Agent 部署/计量对邮箱的依赖后再编码。**结论（落地时定）**：部署邮箱由运营者手输（须含 `@`，非 socks 时同时落 `username`/`display_name`，部署期 `credentialEmail` 优先采用、绑定入口机后不变）；留空自动生成 `c_<credential_id>@manual`（靠 credential_id 保证唯一，后缀不参与出口路由匹配）。手输无自动唯一保证，故创建时做全局唯一校验（`username`/`display_name` 重复 409）。
- [x] 前端凭证池“新建凭证”表单（无入口机与 grant 参数），创建后孤立卡出现，提供后续绑定入口。
- [x] 测试：建孤立凭证 → 选它新建接入点（existing）成功；跨用户选择被拒；商城凭证不受影响（`TestCreateStandaloneCredential`；商城锁定由既有 `TestMallManagedAccessGrantLocked` 覆盖）。

**决策门 B：是否需要接入点换绑凭证/改入口机？**
默认结论：不做。绑定不可变保护了计量与部署连续性；真要换绑应作为独立迁移操作设计（旧部署撤销、新部署下发、配额/已用/到期如何迁移需明示），不得混进参数编辑表单顺手切换。

决策门 A 已立项落地后，孤立凭证定位更新为：**既可被动产生（删光 grant、商城待绑定），也可经「新建凭证」主动预置——两者均为可复用绑定、可单独编辑、可删除的待绑定资源**；决策门 B（换绑）仍不做。

## 8. 测试与验收场景

后端（在仓库根执行）：

```bash
go test ./internal/handler/ -run 'TestUpdateCredentialRotateUUID|TestMallManagedAccessGrantLocked|TestDeleteOrphanCredential|TestAccessGrantLifecycleAndTrafficManagement|TestCreateAccessGrantNewCredentialManual|TestCreateAccessGrantNewCredentialValidation|TestUserWriteRejectsDeprecatedFields' -count=1
```

前端：`cd web && pnpm lint && pnpm build`，并人工回归明暗主题与窄屏（弹窗内部滚动、卡片堆叠）。

场景清单：

1. 新建用户空壳 → 接入点弹窗新建接入点（vless，UUID 留空自动生成）：凭证池与接入点列表各出现一条，部署 desired=active。
2. 同一用户再新建接入点并选择已有凭证（另一入口机）：共享计数变为 2，两接入点材料摘要一致。
3. 共享状态下编辑凭证材料：影响清单列出两个入口机；确认后两边部署期望同步更新，已用流量等 grant 参数不变。
4. 编辑单个接入点参数（配额/到期）：不触发材料下发提示，UUID 不变。
5. 删除某接入点：凭证变孤立并显示“待绑定”；用它再新建接入点成功；或孤立时删除凭证成功；有绑定时删除凭证入口不可见且后端拒绝。
6. 同一入口机 + 同一凭证重复新建 active 接入点：后端 409，界面提示换新凭证。
7. 新建接入点手输非法 UUID（new 模式）：400 且无半成品凭证/grant（原子性）。
8. 商城来源接入点与凭证：界面全禁用；手工对其绑新实例/换料接口返回 409 并提示去商城后台。
9. TUIC 入口机选无密码能力的不兼容凭证（P1-B3 后）：选择器置灰 + 后端 400 双重拦截。
10. 新建接入点选 socks 入口机并手输用户名/密码（new 模式）：以手输为准；留空则自动生成且密码不回显。

## 9. 风险与回滚

- P0/P1 为纯前端改动（P1-B3 除外），无数据迁移，回滚只需回退提交；不触碰订阅渲染与 Agent 同步逻辑。
- 最大风险是共享凭证误操作：§6.2 的影响清单 + 明示确认文案是唯一防线，不得为“方便”省略。
- 商城锁定必须前后端双保险，禁止为通过界面而放宽后端校验。
- 扁平化重排只改总览数据的前端派生方式，不新增读取接口；若 P1 排期紧可按 §5 过渡方案先行，规则与验收口径不变。

## 10. 非目标与禁止事项

- 禁止把 UUID/密码字段加回用户创建/编辑接口或 `UserFormModal`（旧模型回退，§3）。
- 禁止同一材料在每个接入点上存可独立编辑的副本（多源真相）。
- 禁止删接入点时连带删凭证，也禁止删有引用的凭证。
- 禁止把用户 Subscription Token 的轮换与凭证换料合并为一个动作或一条提示。
- 禁止跨用户选择凭证；禁止为“统一”改动 Credential/AccessGrant 的后端聚合边界与 D10 商城契约。

## 11. 待确认决策（无回复时取默认）

| 编号 | 问题 | 默认 |
|---|---|---|
| D1 | 孤立凭证是主动预置池还是被动残留？ | 两者并存：被动残留 + 经「新建凭证」主动预置（P2-A 已落地，部署邮箱手输/自动 `@manual`） |
| D2 | 新建接入点的新凭证是否暴露手输材料？ | 暴露为可选字段，留空自动生成 |
| D3 | 接入点是否可换绑凭证/改入口机？ | 不做（P2-B 另行立项） |
| D4 | 弹窗先扁平化还是先保留嵌套？ | 排期允许则扁平化；否则嵌套过渡（§5）。落地时取嵌套过渡：保留“凭证卡 → 其下接入点”形态，仅完成统一新建表单、影响提示与部署归位（前端派生过滤，不新增接口），扁平化后置 |
| D5 | 组件/文件是否更名为 `UserAccessPointsModal`？ | P1 不改名，只改标题文案，避免无谓 churn |

## 12. 相关文件索引

- 领域定义：`docs/spec/domain_model_er.md`（§1–§5 为本文规则出处）、`docs/attach-mall.md`（D10 订单项粒度）、`docs/user-status.md`（用户级停用与下层对象的边界）
- 后端：`internal/handler/domain.go`（路由、建凭证、锁定、校验）、`internal/handler/users.go`（用户写接口废弃字段拒绝）、`internal/handler/domain_credential_test.go`
- 前端：`web/src/components/UserCredentialsModal.vue`（接入点弹窗，现 1000+ 行，P1 主要改此文件）、`UserFormModal.vue`、`UserTable.vue`、`web/src/views/UsersView.vue`、`web/src/api.ts`（`userCredentialsOverview`、`credentials`、`accessGrants`）、`web/src/types.ts`（`CredentialOverview`、`AccessGrantCreateInput`）、`web/src/locales/zh-CN.ts` 与 `en-US.ts`

## 附录 A：当前 API 契约速查

```text
GET    /api/admin/users/{id}/credentials     观测总览：凭证数组（内嵌 grants、deployments）
PUT    /api/credentials/{id}                 换料/状态（差分；含商城 grant 时 409）
DELETE /api/credentials/{id}                 仅孤立凭证可删
POST   /api/access-grants                    建接入点：credential_mode=existing（传 credential_id）
                                              或 new（可选 uuid_value/username/password）
PUT    /api/access-grants/{id}               改接入点参数（无 credential_id/endpoint_id）
DELETE /api/access-grants/{id}               删接入点（保留其凭证）
POST/PUT /api/users                          只接受本体字段，废弃字段 400
```

## 附录 B：状态 × 操作矩阵

| 对象状态 | 改参数 | 改材料 | 删除 | 新建接入点时可被选 |
|---|---|---|---|---|
| 孤立凭证（手动） | — | ✅ 无下发影响 | ✅ | ✅ |
| 共享凭证（手动，≥2 接入点） | — | ✅ 须列影响清单 | ❌ 先解绑全部接入点 | 视协议兼容，✅ |
| 含商城 grant 的凭证 | — | ❌ 409 | ❌ | ❌ 409（须 new） |
| 手工接入点 | ✅ | —（去凭证层） | ✅（凭证转孤立） | — |
| 商城接入点 | ❌ 409 | — | ❌ 409 | — |
