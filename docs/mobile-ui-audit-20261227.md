# Noder 前端移动端 UI 审计报告

- 日期：2026-12-27
- 对象commit：`0449b39`（feat/agent-xray-control 并入后的工作区 HEAD；内嵌 `static/` 与源码同源）
- 路由范围：全部 15 个屏（13 个顶层视图 + `/agents/:id` + tools 三子页）+ 解锁屏，共 16 项
- 截图：同名目录 [`mobile-ui-audit-20261227/`](mobile-ui-audit-20261227/)，共 76 张 PNG
- 判定门槛（用户确认的发布闸）：页面横向溢出/遮挡截断、触控目标 ≥44px、正文 ≥14px、主操作首屏可达、顶栏粘顶合 `web/guidline/nav.md`、弹窗不超视口

## 结论

**总体：不合格（按发布闸字面标准）。**

- **布局层**：16 项中 10 项有条件合格（布局成立，仅触控/字号不达闸线），6 项不合格（桌面表格横滑进场、详情页溢出/不可达，见下）。
- **字面全绿：0 项。** 触控高度与字号是全站系统性不达标（G1/G2），不是单页问题；把这两项降为建议级（不作发布阻断），则 10 项改判合格、6 项仍不合格。
- **最严重的问题不在样式，在可达性**：内嵌构建的二级路由（`/agents/:id`、`/tools/*` 深链刷新 + 应用内进 Agent 详情）因相对 base 解析错误而白屏/弹回，这是 P0-1，与本次「0449b39 新增 Agent 控制台」直接相关，详情页在当前产物里实际进不去。

判定口径说明（避免误读）：

- 「不合格」= 存在阻断级布局/功能问题（页面横溢、关键操作列被推到屏外需横滑表格、页面进不去）；
- 「有条件合格」= 布局、溢出、弹窗、主操作、粘顶均过，唯触控 <44px 或正文 <14px 未达闸线（数值逐页列在表格证据列）。

## P0 / P1 问题

### P0-1 二级路由相对路径解析错误：深链白屏 + Agent 详情应用内不可达

证据链（全部实测于本地内嵌构建 `127.0.0.1:8081`）：

1. 直达 `GET /agents/c6a3…`：浏览器请求 `/agents/assets/index-*.js`，服务端 SPA 回退返回 `200 text/html`，控制台报 `Failed to load module script: Expected a JavaScript… but server responded with MIME type "text/html"`，页面白屏（截图 `agent-detail-390-top.png` 首拍即白屏，后被 dev 旁路截图覆盖；MIME 证据在 §复现）。
2. 应用内点「Xray 控制」：URL 先到 `/agents/{id}` 随即弹回 `/agents`，并弹 toast `Unexpected token '<', "<!DOCTYPE "… is not valid JSON`——详情页 `loadAgent()` 请求 `./api/agents/{id}` 在二级路径下被解析为 `/agents/api/agents/{id}`，同样拿到 index HTML（`curl` 验证返回 HTML 而非 JSON）。
3. 根因：`web/vite.config.ts:21` `base: './'` → `web/src/api.ts:4-8` `apiBase()` 得 `'.'`，相对当前路径拼接；一级路由（`/nodes` 等相对解析到根）恰好能跑，二级路由全错。后端 SPA 回退对 `.js`/API 路径也回 HTML，错误被放大成静默假成功。

影响面：`/agents/:id` 深链刷新必白屏；在内嵌产物中点「Xray 控制」必弹回——即 0449b39 新增的 Agent 控制台在当前构建里用户进不去（dev 模式下正常，见方法说明）。`/tools/watermark|transfer|qrcode` 深链刷新同理白屏（应用内跳转因纯本地工具无 API 调用而可用）。

复现：

```bash
curl -s -o /dev/null -w '%{http_code} %{content_type}\n' http://127.0.0.1:8081/agents/assets/index-Kf-3lMaQ.js
# 200 text/html  ← 应为 application/javascript
curl -s http://127.0.0.1:8081/agents/api/agents/<任一id> | head -3
# 返回 index.html（<!DOCTYPE html>…）
```

修复方向（本轮只审不改）：构建 `base` 改绝对路径或由服务端注入 base，`apiBase()` 不再产生 `'.'` 前缀；SPA 回退对 `/assets/*`、`/api/*` 返回 404 而非 index；修后需回归深链刷新 + 应用内跳转两条路径。

### P1-1 Agent 详情页头行横向溢出（dev 下亦然）

经 Vite dev（`:5273`，BASE 为 `/`）旁路渲染后详情页可打开，但页面级横向溢出为全场唯一正值：@390 `scrollWidth - innerWidth = +76px`，@360 `+106px`。溢出元凶：头部 flex 行（`返回 Agent 列表` + 名称 + UUID code），实测该行宽 454px、右端 466px（390 视口）；UUID 虽有 `truncate` 类，但作为 flex item 缺 `min-w-0`，截断未生效，UUID 在屏右被硬裁（见 `agent-detail-390-top.png` 头行）。其余表单区（入站/出站/路由/JSON 域）纵向堆叠正常。截图：[`agent-detail-390-top.png`](mobile-ui-audit-20261227/agent-detail-390-top.png)、[`agent-detail-390-scrolled.png`](mobile-ui-audit-20261227/agent-detail-390-scrolled.png)、[`agent-detail-390-scrolled2.png`](mobile-ui-audit-20261227/agent-detail-390-scrolled2.png)、[`agent-detail-360-top.png`](mobile-ui-audit-20261227/agent-detail-360-top.png)

### P1-2 桌面表格在移动端整表横滑，操作列被推出屏外

以下页面表格总宽 935–1209px，装在 `overflow-x:auto` 容器里，手机上只见前 1–2 列，「操作」列（编辑/删除/交付/重发等主操作）必须横滑表格才能点到，且容器无渐隐/阴影等可滑提示。代码库已有正确先例（nodes/files 是移动卡片），这些页面未跟进：

| 页面 | 表格宽 @390（容器宽 354） | @360（容器宽 324） | 证据截图 |
|---|---|---|---|
| agents | 1010px（操作列 `min-w-[340px]`） | 1010px | `agents-390-top.png` |
| users | 935px（UUID/PWD 芯片已半截在屏外） | 935px | `users-390-top.png` |
| pending | 968px（订单号列被压到逐行竖排三行） | 968px | `pending-390-top.png` |
| release-logs | 1209px（状态列 478px，吃下长错误码不换行） | 1209px | `release-logs-390-top.png` |
| request-logs | 1012px | 1012px | `request-logs-390-top.png` |
| files（sing-box/xray 内核表） | 680px ×2（`desktop-table`） | 680px | 在文件卡片下方区域 |
| templates 分支管理弹窗内表 | 弹窗内「格式/操作」列被裁在弹窗右沿外 | — | `templates-390-branch-modal.png` |

## 全站系统性问题（每页复现）

### G1 触控目标普遍 <44px

实测分布（元素矩形，小者最甚）：复选框 13×13、modal 关闭键宽 15、搜索框高 20、UUID/PWD 芯片高 23、图标按钮（编辑/删除）28×28、`.btn` 高 29–31、顶栏三钮 36×36（`h-9`）、Menu 40×40、设置页输入框高 38、tools 按钮高 27–34。注：复选框所在行 label 与搜索框外层 padding 的实际可点区大于元素矩形，上表为元素本体尺寸；即便如此，按钮类主体 (<44 的占比逐页见表）远超发布闸线。顶栏 53px 高（规范 50px + 边框）与 36px 圆钮在真机上可用但低于闸线。

### G2 正文普遍 12–13px，未达 ≥14px 闸线

首屏可见文本叶子元素字号分布：多数页面以 12/13px 为主（request-logs 60 个 12px 叶子；徽标 10–11.5px；tools 10–12px，eyebrow 9.9px）。这是设计系统字阶的系统选择，与 G1 一起构成「0 页字面全绿」的原因。若产品实际标准是「≥12px 可读」，建议把闸线改成 ≥12px 并把真正的正文（表格内容列、说明段落）与徽标/角标分开定级，否则闸线无区分度。

## 通过项（做对的）

- **顶栏粘顶**：全部内嵌页面滚动 900px 后 `position:sticky; top:0` 保持，高度 53px（规范 50px + 边框），未见穿透。
- **移动抽屉导航**：Menu 打开 `mobile-drawer-dialog`，面板约占宽 85%、导航行全宽可点、角标正常（`nodes-390-drawer.png`）。页内 Tab（pending 双池、release 双视图、tools 三页签）横向排布未溢出；页内 Tab 滚动吸附未逐页单独验（顶栏吸附已验）。
- **页面级横溢**：内嵌构建全部一级路由 `document.scrollWidth - innerWidth = -10`（无页面横滚；-10 为无头 Chromium 滚动条宽的基线差）；仅 agent-detail 为正值。
- **弹窗贴合视口**：实测弹窗矩形均在 390 视口内——新增用户 374×645、上传文件 367×776（内部滚动）、新增 Agent、新增节点 374（34→810）、Token 设置、放行详情 374×602、分支管理 366（12→378）。例外见 P1-2 最后一行与放行详情内长错误码裁切（P2）。
- **主操作首屏可达**：添加节点、新增 Agent、新增用户、上传分发文件均在首屏；例外：settings 的「保存」在折叠线下（页高 1099，需滚约 255px，P2）。
- **浅色主题抽查**：nodes/settings @390 浅色无横溢、对比正常（`nodes-390-light-top.png`、`settings-390-light-top.png`）。
- **长文本边界**：节点卡片对长 SNI/路径能换行不顶宽（`nodes-390-scrolled.png`）；71 字符长 tag 在卡内尾部被裁、无省略号（P3，`nodes-390-longname.png`）；备注：卡片标题显示 `tag` 而非 `node_name`（`NodesView.vue:216`），长 `node_name` 在列表不渲染、仅搜索可达。
- **解锁屏**：全宽「进入」按钮、卡片居中（`unlock-screen-390.png`）；但「显示」小字按钮 24×18、口令输入框本体高 22（外层 wrap 含 padding 后约 38），闸线下不达标。

## 逐页判定表

视口 390×844 与 360×740 双档结论一致者只列一次；不一致处注明。触控/字号列为首屏实测（390），360 同档结论未变。

| 页面（路由） | 判定 | 关键证据 |
|---|---|---|
| 解锁屏（伪装天气） | 有条件合格 | 无横溢；显示口令 24×18、输入框高 22、字号 12.5px×10；`unlock-screen-390.png` |
| 节点 nodes | 有条件合格 | 卡片堆叠、主操作首屏、粘顶 OK；触控 23/24 <44（复选 13、icon-btn 28、搜索高 20）、字号 12px×9 / 13px×27；长 tag 尾裁 P3 |
| Agents 列表 | **不合格** | 表格 1010px 横滑、操作列屏外（P1-2）；触控 40/40 <44（多为 13px 复选框） |
| Agent 详情 | **不合格** | 内嵌不可达 P0-1；dev 下头行溢出 +76/+106px P1-1 |
| 用户 users | **不合格** | 表格 935px 横滑（P1-2）；新建弹窗 374×645 贴合 ✓；触控 25/26 <44，UUID 芯片高 23 |
| 文件 files | 有条件合格 | 文件卡移动端正常、共享口令两行换行不溢出；内核表 680px 横滑（次级区域）；上传弹窗英文硬编码（P2，见下）；按钮高 31 |
| 模板 templates | 有条件合格 | 列表+编辑器无横溢；分支弹窗内表列裁切（P1-2 末行）；按钮高 31、字号 12px |
| 待采购 pending | **不合格** | 表格 968px 横滑；订单号列竖排；筛选区堆叠正常；Tab 按钮高 28–30 |
| 放行日志 release-logs | **不合格** | 表格 1209px 横滑、状态列 478px；详情弹窗贴合但长错误码在弹窗右沿被裁、「复制」钮压边（P2） |
| 请求日志 request-logs | **不合格** | 表格 1012px 横滑；字号 12px×60 主导；分页按钮高 31 |
| Webhook 设置 settings | 有条件合格 | 表单卡全宽堆叠无横溢；「保存」在首屏下（需滚约 255px，P2）；输入高 38、复选框 16 |
| 回调事件 webhooks | 有条件合格 | 无表格横滑（卡片/统计堆叠）；按钮高 29–36、字号 12–13px |
| 使用指引 help | 有条件合格 | 静态长文无横溢、代码块不顶宽；仅顶栏 36px 触控与描述 12.8px 不达闸线 |
| 工具-水印 watermark | 有条件合格 | 无横溢；页签正常；字号 10–12px（eyebrow 9.9px）、顶栏触控不达 |
| 工具-转换 transfer | 有条件合格 | 无横溢；小按钮高 27（11.2px 字）不达闸线 |
| 工具-二维码 qrcode | 有条件合格 | 无横溢、生成钮首屏；按钮高 34–36 |

## P2 / P3 清单（不阻断但建议修）

1. settings「保存」沉底：页高 1099px 时保存钮在折叠线下，建议底部吸附保存条（`settings-390-top.png`）。
2. 文件上传弹窗全英文硬编码（`Upload & Distribute` / `Select Type` …），与中文界面冲突，应走 i18n（`files-390-create-modal.png`）。
3. 放行详情弹窗：长错误码单行裁切于弹窗右沿无省略提示；「复制」钮部分压出弹窗右下角（`release-logs-390-detail-modal.png`）。
4. Token 弹窗口令框下方孤挂一枚 🔒（疑图标定位残留），视觉突兀（`nodes-390-token-modal.png`）。
5. pending/webhooks 的详情路径：点击后未出现 `.modal` 弹窗（疑行内展开或 Popover），截图仅存档（`pending-390-detail-modal.png`、`webhooks-390-detail-modal.png`）——本次按「弹窗不超视口」未判该路径，需人工点验展开态是否截断。
6. 长 tag（≥60 字符）在节点卡尾部被裁且无省略号；真实 tag 通常短，定 P3（`nodes-390-longname.png`）。
7. 节点卡标题只显示 `tag`：`node_name` 再长也不影响列表，仅搜索命中——若产品预期显示名优先，此为行为偏差而非样式问题，建议确认。

## 方法与环境

- 后端：本地构建二进制直跑 `:8081`，临时 SQLite（`/tmp/opencode/noder-audit/data.db`，跑完已停服），`ADMIN_SECRET_TOKEN` 为本地临时口令，未使用任何生产凭据/数据。
- 造数：API 建节点 12（含长名/长 tag 边界行）、用户 9、Agent 2（+拓扑 PUT + 指令 1 条）、文件 6、模板分支 3、模板 3（服务自带）；直插 SQLite 补日志类无 API 入口的数据：放行日志/统一请求日志/请求审计各 8、Webhook 事件 8、待采购 grant 5 + 待派发 4、内核制品行 2+2。
- 前端：内嵌 `static/`（与 `web/` 源码同 commit）直出；Agent 详情因 P0-1 在内嵌不可达，改经 Vite dev `:5273`（代理同一后端）旁路渲染量测布局，其判定已标注来源。
- 截图：Playwright(Chromium) 390×844、360×740，中文深色全量，浅色抽查 nodes/settings@390；每页首屏+滚动后各一张，关键弹窗单拍。全部 76 张在本目录。
- 量测：DOM 矩形实测（文档横溢、右溢元素、≥44 触控计数、叶子文本字号分布、sticky 状态、弹窗矩形）。
- 已知口径与残留：
  - 无头 Chromium 滚动条基线：各页 `docOverflowX=-10`，以 `>0` 为真溢出；
  - 触控尺寸为元素本体，不含 label 行/外层 padding 的实际可点区，复选框口径偏严；
  - 字号统计含徽标/角标/代码等非正文叶子，未按语义细分（闸线本身亦未细分）；
  - 审计中在 fixtures 上误点一次 webhooks「重发全部失败（2）」（仅本地临时库，该批事件由 failed 转 sent），不影响界面判定；
  - 英文 locale 未审；页内 Tab 滚动吸附未逐项验；真机触摸/手势流未覆盖（桌面 Chromium 模拟视口）。

## 勘误与后续复测（审计后补记）

- **并行修改声明**：基线审计测的是我本地构建的后端内嵌产物，即已提交 `0449b39` 的 `static/`（`index-Kf-3lMaQ.js`，旧 CSS 无 `max-md` 规则）。审计期间（11:39–11:41）工作区出现并行修复（见 `docs/mobile-ui-fix-plan-20261227.md`，29 文件在途未提交）：`vite base` 改 `/`、`apiBase` 守卫、SPA 回退对资产路径返 404、`static/` 重建（11:41:58，`index-CKOazxHg.js`，含 `max-md` 规则）。故「P1-2 表格横滑」描述的是已提交产物行为，现行磁盘源码/产物已含移动卡片，以现行树复测为准。
- 基线触控/字号为细指针（`pointer: fine`）口径量测；真机粗指针下 `.btn` 系有 44px 下限。自动复测脚本已改用 `hasTouch` 模拟粗指针，两组触控数字不可直接差值，方向一致。
- **独立复测**（`scripts/mobile-audit/run.sh`，测现行磁盘产物）：P0 三查全 PASS；原 6 页不合格中 5 页转有条件合格，仅剩 agent-detail（见下）；全部弹窗可触发且贴合视口。复测入口与判定口径见 `scripts/mobile-audit/README.md`，输出在 `docs/mobile-ui-audit-rerun/`（gitignore 的再生成目录）。
- **残留分歧（未闭环）**：agent-detail 头行横溢——独立复测 @390 `+137px`、@360 `+167px`（行容器实测宽 515px 顶出父级 356px，UUID code 全宽 252px 未截断；计算样式探针：父级 `column+stretch`、行 `min-width:0`、code `ellipsis` 计算值均已生效，行宽仍按内容 max-content）。与修复计划 §11「溢出 0」未复现，其验证截图中 UUID 同样顶至屏边无省略号。建议在行容器再加硬约束（如 `w-full` + header `overflow:hidden` 或 code 百分比 `max-width`）后，以 `scripts/mobile-audit/run.sh --only=agent-detail` 复测到 0 为准。
- **残留已修复（2026-12-27 复测补记）**：`web/src/views/AgentDetailView.vue` 头部改为两行布局——移动端（`<640px`）第一行「返回 Agent 列表 + 名称（`min-w-0 truncate`）」、第二行 UUID 独占一行（全宽截断），`sm:` 以上恢复单行；外层加 `min-w-0 max-w-full` 硬约束。`pnpm build` 重建 `static/`（`index-CsYpTjdp.js` / `index-hhBH703q.css`）后复测：`--only=agent-detail` 退出码 0、双视口横溢 `-10`（基线）、P0 三查仍 PASS；桌面 1280px 单行回归正常；全量 `scripts/mobile-audit/run.sh` 退出码 0，16 页无「不合格」（仅软性触控/字号提示）。
