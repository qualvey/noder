# Noder 前端移动端 UI 修复计划

- 日期：2026-12-27
- 来源：[`docs/mobile-ui-audit-20261227.md`](mobile-ui-audit-20261227.md)（对象 commit `0449b39`，双视口 390×844 / 360×740，76 张截图）
- 状态：已执行完毕（2026-12-27，用户确认按第 2 节推荐默认：D1 `base: '/'`、D2 分级闸、D3 断点 768）。复审记录见 §11，截图存 [`mobile-ui-fix-verify-20261227/`](mobile-ui-fix-verify-20261227/)
- 关联规范：`web/guidline/nav.md`（移动端 `<768px`、顶栏 50px 粘顶）、仓库 `AGENTS.md`（Tailwind 接现有 CSS 变量 token、新代码 Tailwind、选择器一律 `AppSelect`、改到哪迁到哪）

## 1. 总原则

1. **按阻断级排序施工**：P0（页面进不去）→ P1（溢出/操作列屏外）→ G1/G2 系统性触控/字阶 → P2/P3 顺手项。每阶段独立 commit、独立可回滚，`web/` 改动同一 commit 内重建 `static/`（内嵌产物与源码同源，沿用审计基线惯例）。
2. **不另起设计系统**：`web/src/styles.css:6-31` 的 `@theme` 语义 token 已接入（`AGENTS.md` 步骤 2 实际已落地，复选框未勾选属台账滞后），新代码只用这些语义类名（`bg-soft`/`text-muted`/`border-glass` 等），禁止写死颜色。
3. **移动卡片抄已验证先例**：`FileTable.vue`（桌面 table + `<640px` 卡片、同一批 emit）与 `NodesView` 卡片是现成范式；`LoadingSpinner.vue` / `EmptyState.vue` 已存在（步骤 1 组件已抽），新卡片直接复用，不再复制 spinner/空态。
4. **桌面端零回归**：移动改动一律限于断点内或 `pointer: coarse` 媒体查询，≥768px 的表格、FLIP 行动画、顶栏布局不改。
5. **字符串走 i18n**：卡片字段标签复用现有列头 key，不新增硬编码中文/英文。

## 2. 待确认决策（开工前定，直接影响工作量）

| 编号 | 决策 | 推荐默认 | 理由 / 代价 |
|---|---|---|---|
| D1 | P0 的 base 策略：`base: '/'` 绝对路径 vs 服务端运行时注入 base | **`'/'`** | 生产为根路径反代（README：`reverse_proxy noder-web:8000` / 宿主机 nginx `127.0.0.1:8000`），全仓未见子路径部署的实际证据，`'./'` 的子路径兼容是预防性写法却把二级路由全部打死。代价：若日后真要子路径部署，需改走注入式 base（服务端按 `X-Forwarded-Prefix` 或配置注入 `<base>` + 运行时 `BASE_URL`），届时另开工单。注入式现在做要动 `mountSPA` 的 HTML 拼装 + 前端两处读注入值，工作量约 2 倍且更易回归。 |
| D2 | 发布闸 G1（触控 ≥44px）/G2（正文 ≥14px）的口径 | **分级闸**：主操作与导航触控 <44px 仍阻断；正文闸只管内容文本（表格内容列、说明段落、卡片 meta），徽标/角标/代码/UUID 等 mono 标识豁免；纯装饰小字（eyebrow、角标数字）降为建议级 | 审计原话：字阶是系统性设计选择，按字面闸则「闸线无区分度」。字面全绿等于全站按钮、表格、表单重排一遍。分级闸下 G1/G2 的真实工作量收敛为第 6 节的一个居中样式 pass，而不是逐页返工。若用户坚持字面闸，工时按全站审计重估。 |
| D3 | 移动卡片断点：现有先例 `<640px` vs `nav.md` 的移动端 `<768px` | **统一 768px**（`max-width: 767px`） | `MobileTopbar` 用 Tailwind `md:hidden`（<768px 显示），641–767px 区间现在是「移动顶栏 + 桌面表格横滑」的错位带。新卡片一律 768，并把 `FileTable.vue:222` 的 640 一并抬到 767 对齐（顺手项，同一 commit 内验证）。 |

## 3. Phase 0 — P0-1 二级路由相对 base 白屏（独立先行，阻断全部后续验收）

### 根因（审计已实证，代码点复核）

- `web/vite.config.ts:21` `base: './'` → `web/src/api.ts:4-8` `apiBase()` 返回 `'.'` → `fetch('./api/...')` 在 `/agents/:id` 下解析为 `/agents/api/...`；assets 同理去请求 `/agents/assets/*.js`。
- `cmd/server/main.go:251-273` `mountSPA` 的 NotFound 处理只对**路径前缀**为 `/api` 等的请求返 JSON 404；`/agents/api/...`、`/agents/assets/*.js` 都不匹配，最终被兜底成 `200 text/html` 的 index，错误被放大成假成功。
- 影响面：`/agents/:id` 深链刷新 + 应用内「Xray 控制」进详情（`0449b39` 的 Agent 控制台在当前产物里进不去）；`/tools/watermark|transfer|qrcode` 深链刷新同病。

### 改动清单

| 文件 | 改动 |
|---|---|
| `web/vite.config.ts:21` | `base: './'` → `base: '/'`，注释改为说明根路径部署前提（子路径需求见 D1 后续工单） |
| `web/src/api.ts:4-8` | `apiBase()` 对 `'/'` 与 `''` 均归一为 `''`，禁止再产生 `'.'`；保留 `utils.ts:134-137` `apiLinkPrefix()` 的 `'.'`/`''` 守卫不动（防御，零成本） |
| `cmd/server/main.go` `mountSPA` | 兜底前加排除：路径带文件扩展名（`.js/.css/.png/.svg/.ico/.woff2` 等）或以 `/assets/`、`/static/` 开头、且嵌入 FS 中不存在时，返回 **404**（纯文本/JSON 均可）而非 index。保留现有 `/api`、`/dl`、`/sub`、`/node`、`/mihomo`、`/xray` 前缀 404 与「文件存在则直出」逻辑不变 |
| `cmd/server/main_test.go`（新建，`package main`） | 覆盖：`/assets/missing.js` → 404 且非 `text/html`；`/agents/some-id` → 200 `text/html`；`/api/不存在` → 404 JSON；真实 asset 路径存在性由构建产物决定，不在单测写死 hash 名 |
| `web/vite.pages.config.ts` | **不动**：Cloudflare Pages 工具站是独立根路径构建（`base: './'`、无二级路由），与内嵌产物无关，单列一句防误改 |

### 验收（本阶段关口，两条路径都必须在内嵌构建上验，不许用 Vite dev 旁路）

```bash
go run ./cmd/server &                     # 或本地既有二进制，先 pnpm build 重建 static/
curl -s -o /dev/null -w '%{http_code} %{content_type}\n' http://127.0.0.1:<port>/agents/assets/index-*.js
# 期望：404（修复前为 200 text/html）
curl -s http://127.0.0.1:<port>/api/agents/<任一id>    # 期望 JSON，不再是 <!DOCTYPE html>
```

- 浏览器：直达刷新 `/agents/:id`、`/tools/watermark`、`/tools/transfer`、`/tools/qrcode` 四条深链不白屏；应用内 Agents 列表点「Xray 控制」进入详情不再弹回、无 `Unexpected token '<'` toast；一级路由 `/nodes` 等仍正常。
- `cd web && pnpm build && pnpm lint` + `go test ./...` 全绿。

## 4. Phase 1 — P1-1 Agent 详情页头溢出（小改，先摘）

- 位置：`web/src/views/AgentDetailView.vue:434-439`。外层 `.section-header` 本身有 `flex-wrap`，但内层 `flex items-center gap-3 min-w-0` 的子项（名称 `truncate`、`code` UUID `truncate`）缺 `min-w-0`，flex item 默认 `min-width:auto`，截断永不生效（@390 实测该行 454px、页面溢出 +76px，@360 +106px）。
- 改法：内层容器加 `flex-1`，名称与 UUID 各加 `min-w-0 truncate`，返回钮加 `shrink-0 whitespace-nowrap`；若 360px 下仍挤，再允许该行 `flex-wrap` 让 UUID 落第二行（二选一以实测为准，不预设）。
- 验收：内嵌构建 @390/@360 `document.scrollWidth - innerWidth <= 0`；UUID 可省略号截断、点击/复制路径不受影响（详情页无复制钮则仅展示）。

## 5. Phase 2 — P1-2 桌面表格移动卡片化（主体工作，逐页独立 commit）

### 通用做法（每页同一套）

- 桌面 `<table class="data-table">` 原样保留，加 `desktop-table` 语义；移动端新增卡片列表（`hidden` ≥768px 显示于 <768px），与 `FileTable.vue:94-122` 同构：卡片头（主标识 + 状态徽标）→ meta 行（原表格列转 `label: value`，长值 `break-all`/`overflow-wrap:anywhere`）→ 操作行（原操作列全部按钮，同一批 handler/emit，禁止另写一套逻辑）。
- 卡片内不横滑、不嵌 `overflow-x:auto`；复选框选择场景卡片上保留逐行复选框（见 users 行）。
- 空态/加载统一 `EmptyState`/`LoadingSpinner`；分页、筛选、Tab 逻辑不动（审计已确认 Tab 与筛选区堆叠正常）。

### 逐页清单

| # | 页面 / 文件 | 表格规模（@390） | 卡片字段映射要点 | 风险点 |
|---|---|---|---|---|
| 2.1 | Agents 列表 `web/src/views/AgentsView.vue:326` | 1010px，操作列 `min-w-[340px]` | 头：名称 + 状态徽标；meta：ID（mono 截断+复制）、心跳/Xray 时间、绑定数；操作：控制/部署/删除全保留 | 同文件 `:524` 部署弹窗内表一并处理（弹窗内堆叠行：凭证/端点/期望/已生效/同步/错误），否则弹窗内仍横滑 |
| 2.2 | Users `web/src/components/UserTable.vue:169` | 935px | 头：用户名 + 状态；meta：凭证 UUID/PWD 芯片（保留复制，芯片本体不冒充按钮）、绑定节点、下载数；操作行保留 | **多选语义**：全选复选框与批量条必须在移动端可用，逐行复选框进卡片头；绑定节点 Popover 在触屏是点开而非 hover，须实点验证不被表格容器裁剪（现浮层已 Teleport 到 body，预期可沿用） |
| 2.3 | Pending 双池 `web/src/views/PendingPoolView.vue:279` | 968px（订单号列被压成逐行竖排） | 按 Tab 分两套字段：采购池（订单号 `break-all`、产品、用户、套餐、国家、采购方式、配额、等待、状态、操作）/ 待派发池（端点、Agent、已生效…）；两套共用卡片组件、字段集随 `tab` 切换 | 审计 P2-5：该页详情点击后未见 `.modal`，须在本阶段人工点验展开/Popover 态在 390 不截断（属验证项，发现截断就地修） |
| 2.4 | Release logs `web/src/views/ReleaseLogsView.vue:431` + 请求 tab `:536` | 1209px（状态列 478px，长错误码不换行顶宽） | 头：状态徽标 + 错误码（放开换行，这是 478px 列宽的根因，桌面表头 cell 同步加 wrap）；meta：订阅 ID（复制）、端点、已交付/Agent 点、延迟、时间；操作：详情/复制 | 详情弹窗长错误码右沿裁切与「复制」钮压边（P2-3）随本页一并修：详情行值域加 `min-w-0 break-all`，弹窗已在视口内（374px 实测），只修内边距/换行 |
| 2.5 | Request logs `web/src/views/RequestLogsView.vue:352` | 1012px，12px 叶子 60 个（全场字号最密） | 只读为主：头方法 + 状态码徽标；meta：路由/资源（`break-all`）、来源/方向（mall tab 无这两列，条件渲染保留）、调用方、延迟、时间；操作：展开 body/复制 | 展开态（请求/响应 body）须在卡片内纵向展开，不许再开横滑容器；字号按 D2 分级后内容升 14px |
| 2.6 | 内核表 `web/src/components/SingboxKernelPanel.vue:197`、`XrayKernelPanel.vue:196` | 680px ×2（已挂 `desktop-table` 类但**无移动卡片**，类名虚标） | 头：版本 + 通道徽标；meta：SHA256（mono 截断+复制）、大小、状态、备注；操作：启用切换/删除 | 两 Panel 结构镜像，卡片只跟一份写法、改两处；禁止为此先做大重构合并两文件 |
| 2.7 | 模板分支弹窗 `web/src/components/TemplateBranchModal.vue:356` | 弹窗内「格式/操作」列裁在弹窗右沿外 | 弹窗内小表改堆叠行：名称头 + `target · format · 状态` meta 行 + 操作行；不套独立卡片边框，避免弹窗套娃 | 弹窗本身贴合视口（366px 实测）不动，只改内表 |

验收（每页）：内嵌构建 @390/@360 页面级无横溢（`<= -10` 基线内）、操作列按钮不横滑可达、桌面 ≥768px 表格外观与现行一致（截图对比审计原图）、弹窗类页面（2.1 部署/2.7）弹窗矩形仍在视口内。

## 6. Phase 3 — G1/G2 系统性触控与字阶（依 D2 分级闸，一居中 pass）

集中在少数全局样式点修，不逐页散打；一律用移动端限定（`@media (max-width: 767px)` 或 `(pointer: coarse)`），桌面稠密布局不受影响。

- **触控（`.btn` 高 29–31、`btn-sm` 28、顶栏钮 36、图标钮 28、modal 关闭键宽 15、搜索框高 20、设置页输入 38）**：
  - `styles.css` 给 `.btn`、`.btn-sm` 在 coarse 下设 `min-height: 44px`；`IconButton.vue` 的 `.icon-btn-sm`（28×28）同改；`MobileTopbar.vue` 三钮 `h-9 w-9` → `h-11 w-11`（顶栏高 53px 规范不变，44px 钮放得下）。
  - `.modal-close`（现仅字号、无命中盒）给 padding/min 44px；`SearchInput` 高度补足 44px（核外层 padding 是否已计入可点区，以实测矩形为准）。
  - 复选框本体 13–16px **保留视觉尺寸**，闸线改按其 `label` 行实际可点区判（审计已注明口径偏严）；卡片内复选框行保证整行可点。
- **字阶（内容升至 14px）**：在 Phase 2 触碰过的页面把内容文本的 `text-xs`(12px) 升 `text-sm`(14px)——重点是日志类内容列与说明段落；`.data-table` 正文已是 `0.875rem`(14px) 不动。徽标（`.badge`/`.status-badge`）、eyebrow、mono 标识（UUID/SHA/订单号）按 D2 豁免，维持 11–12px。
- 验收：按分级闸复测——主操作/导航钮矩形 ≥44px、内容文本叶子 ≥14px（徽标/代码除外并单独计数披露）；浅色主题抽查 nodes/settings/agent-detail 无对比度倒退。

## 7. Phase 4 — P2/P3 顺手项（搭车批次，不单独开工）

| 项 | 位置 | 改法 |
|---|---|---|
| 设置页「保存」沉底（页高 1099px，折叠线下 ~255px） | `SettingsView.vue:177` | 移动端底部吸附保存条（`sticky bottom-0` + 安全区 padding，毛玻璃底），保存/清回环境变量两钮同条；桌面端维持原位 |
| 上传弹窗英文硬编码 | `locales/zh-CN.ts:539,541,569`（非组件写死，系中文 locale 值抄了英文） | 三个值改中文（标题/步骤一/分发钮），en-US 原值不动，两 locale 键对齐校验 |
| Token 弹窗口令下孤挂 🔒 | `MobileTokenModal.vue:45`（`TokenPopover.vue:47` 同形 toggle） | 先看实机定位：toggle 钮脱离输入框 wrap 多半是绝对定位残留；修法为并入输入框组内、命中区随 Phase 3 的 44px |
| 节点卡长 tag 尾裁无省略号 | `NodesView.vue` 卡片标题行（`.node-title`） | 标题加 `min-w-0 truncate`（注意与 Phase 1 同一类 flex 坑），仅展示层；`tag` vs `node_name` 显示优先级（现 `tag \|\| node_name`，`:216`）属行为确认项，**默认不改**，用户确认预期后再议 |
| pending/webhooks 详情展开态 | 见 2.3 | 仅验证，无截断不动代码 |
| 解锁屏「显示」24×18、口令框 22px | `UnlockScreen.vue` | 随 Phase 3：toggle 命中区 44px、输入框 coarse 下 min-height 44px |

## 8. 施工顺序与 commit 划分

```
1. fix(web+server): base 绝对路径 + SPA 404 排除 + 回归测试        ← Phase 0，单独发布验证
2. fix(ui): Agent 详情头行 min-w-0 截断                          ← Phase 1
3. feat(ui): Agents/Users/Pending 卡片（各一 commit，可续）        ← Phase 2.1–2.3
4. feat(ui): Release/Request 日志卡片 + 内核表卡片 + 分支弹窗堆叠行  ← Phase 2.4–2.7
5. style(ui): coarse 触控 44px + 内容字阶 14px（分级闸）          ← Phase 3
6. fix(ui): P2 批次（设置保存条/i18n/Token 钮/长 tag 截断）        ← Phase 4
7. 复审：复跑审计量测脚本更新逐页判定表                          ← 关口
```

每步前端 commit 同步重建 `static/`；后端/Go 测试随 Phase 0 commit。任一步骤可独立回滚（不跨阶段纠缠）。

## 9. 验证总清单（最终关口，沿用审计方法以便可对照）

- 构建：`cd web && pnpm build && pnpm lint`、`go test ./...` 全绿。
- 内嵌构建回放（非 dev）：本地二进制 + 临时库造数（脚本与审计同配方：节点/用户/Agent×2/文件/模板/日志直插各 8 条量级），Playwright 390×844 与 360×740：16 项逐页量 `scrollWidth-innerWidth <= 0`、sticky 顶栏、弹窗矩形、主操作首屏、深链四条 + 应用内「Info 控制」入页。
- 分级闸复测（D2）：触控 ≥44px 只判主操作/导航；正文 ≥14px 只判内容文本，徽标/代码单列披露（不再出现「0 页全绿」式无区分度结论）。
- 浅色抽查：nodes / settings / agent-detail 三页 @390。
- 人工点验：Users 绑定节点 Popover、Pending/Webhooks 详情展开、Release 详情弹窗复制钮、Templates 分支弹窗移动态（脚本量不到的四处）。

## 10. 明确不做（防范围蔓延）

- 不改桌面端表格信息架构、不动 FLIP 行动画、不合并 Singbox/Xray 两 Panel、不改 `vite.pages.config.ts` 与 Cloudflare 工具站。
- 不做子路径部署适配（D1 若选注入式则单开计划）；不因 P3 的 `node_name` 疑问改节点卡标题逻辑。
- 英文 locale 本轮不审（审计残留项沿袭）；真机手势流不覆盖，结论仍限模拟视口径。

## 11. 复审记录（2026-12-27 执行后实测）

构建与测试：`pnpm build`（vue-tsc）+ `pnpm lint` 通过；`go test ./...` 全绿（含新增 `cmd/server/main_test.go` SPA 兜底用例）；`static/index.html` 资产引用已是绝对路径 `/assets/...`。

内嵌构建（审计同源临时库副本，Chrome DevTools 390×844 / 360×740、`mobile,touch` 模拟粗指针）：

| 项 | 结果 |
|---|---|
| P0 深链 | 直达刷新 `/agents/:id`、`/tools/watermark|transfer|qrcode` 均正常渲染（修复前白屏）；假资产路径 `/agents/assets/*.js` 由 `200 text/html` 变为 `404 application/json`；应用内点「Xray 控制」进入详情不弹回、无错误 toast |
| P1-1 详情头 | @390/@360 `scrollWidth-innerWidth = 0`（修复前 +76/+106px），UUID 省略号截断 |
| P1-2 表格页 | @390 全部 14 路由页面级溢出 = 0；agents/users/pending（含双池两 Tab）/release-logs（双 Tab）/request-logs/files 内核表 @390 可见 `data-table` 数为 0（卡片模式），操作按钮不横滑可达；模板分支弹窗移动态堆叠行在视口内 |
| G1/G2（分级闸） | 粗指针下 `.btn` 系最小高度实测 44px，顶栏四钮 44×44、顶栏高 50px 不变；卡片内容文本为 14px 级（`text-sm`），徽标/mono 标识豁免；解锁屏与 Token 弹窗 eye-toggle 补齐 44px 命中区（Token 弹窗 🔒 孤挂根因是 `MobileTokenModal` 缺 `.eye-toggle` 样式，已补） |
| P2 批次 | 设置页保存条移动端吸附底部（滚动后 Save 钮在视口内）；上传弹窗中文 locale 英文值 22 处已译中文；放行详情弹窗行内溢出量 0（矩形 374px 在视口内）；节点长标题省略号截断（`node_name` 显示优先级未改，仍待产品确认） |
| 桌面回归 | @1280 六个表格页桌面表正常显示、溢出为滚动条基线（-10），卡片不重复渲染 |

残留说明：复审在浅色主题下完成（模拟器默认），深色未单独复跑抽查；Users 绑定节点在移动卡片改为内联列表（不复刻桌面 Popover），桌面 Popover 触屏行为未在真机验；Webhooks 详情路径无 `.modal` 一项仅确认页面本身无溢出，展开态点验留待真机。
