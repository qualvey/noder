# 移动端 UI 审计复测手册

把 `docs/mobile-ui-audit-20261227.md`（2026-12-27 基线报告）的一次性审计固化为可复测脚本：修复者改完只需一条命令重跑，用输出与基线 diff 判断修没修好。

## 一键运行

```bash
scripts/mobile-audit/run.sh                  # 内嵌构建全量（15 屏 + 解锁屏 + Agent 详情应用内进入 + P0 三查）
scripts/mobile-audit/run.sh --rebuild        # 先 pnpm build 重建 static/ 再测（源码刚改、产物未跟上时）
scripts/mobile-audit/run.sh --with-dev       # 额外起 vite dev(:5273) 旁路渲染 Agent 详情（P0 未修时）
scripts/mobile-audit/run.sh --only=nodes,users   # 只测子集
```

默认测磁盘上现行 `static/` 构建产物（仓库惯例：产物与源码同源入库）；量测浏览器以 `hasTouch` 模拟粗指针（真机口径），故 `(pointer: coarse)` 下的 44px 触控修复能量得到、细指针下量不到。

前置：`go`、`node`（≥18）、`python3`、系统 Chromium（默认探 `/usr/bin/chromium`，或设 `CHROMIUM_PATH`；无系统 Chromium 时先 `npx playwright-core install chromium`）。首次运行会自动 `npm install playwright-core`（装在本目录，不污染 `web/` 依赖）。

`run.sh` 做四件事后自清理：构建后端二进制 → 在系统临时目录以全新 SQLite 起 `:8081` 本地临时口令服务 → `seed.py` 造数（节点 12/用户 9/Agent 2/文件 6/模板与分支 3+3，日志类直插 SQLite）→ `audit.mjs` 双视口量测。**只准对本地临时库跑**，脚本内已写死临时口令，不要把 `AUDIT_BASE` 指向生产。

退出码：有「不合格」页面或 P0 检查失败时为 `1`——基线现状跑出来就是 1，修复达标后应为 0。

## 输出（默认 `docs/mobile-ui-audit-rerun/`，已 gitignore）

| 文件 | 内容 |
|---|---|
| `summary.md` | P0 三项回归结果 + 逐页判定表（自动生成，不用手改） |
| `results.json` | 逐页逐视口量测明细（横溢、横滑容器、触控<44 清单摘录、字号分布、粘顶、弹窗矩形） |
| `*.png` | 每页首屏+滚动后截图（`{页}-{宽}-top/scrolled.png`），弹窗/抽屉/详情弹回有单图 |

## 判定口径（与基线报告一致）

- **不合格**：页面级横溢（`scrollWidth-innerWidth > 2`；无头 Chromium 基线为 -10）、关键表格横滑 ≥700px（agents/users/pending/release-logs/request-logs）、创建型主操作不在首屏、顶栏未粘顶、内嵌进不了 Agent 详情；
- **有条件合格**：布局全过，仅触控 <44px 或正文 <14px 不达闸线（逐页计数在 `summary.md` 与 `results.json`）；
- **P0 三查**（独立于逐页判定）：① 首页 JS 绝对路径请求须 200 且 MIME 含 `javascript`，且误解析深路径须不返 `200 text/html`；② 应用内点「Xray 控制」须停留在详情页且无 JSON 解析 toast；③ 深链直达详情须渲染出详情（`#app` 非空且含「返回 Agent 列表」）。三查全 PASS 才算 P0-1 修复闭环。

## 修复后怎么验

1. 先在未修复代码上跑一次确认能复现基线（P0 三查 FAIL、6 页不合格）——跑不出基线说明环境不对，先修环境；
2. 改完再跑，期望变化：P0 三查转 PASS、agent-detail 转「合格/有条件合格」、表格五页在改卡片后转绿；
3. `results.json` 可与基线逐项 diff（触控/字号两项若同步整改，`touchUnder44`/`below14` 应同步下降）。

## 人工抽查清单（自动化覆盖不到的部分）

- [ ] 逐页看截图：长值裁切、遮挡、弹窗内按钮压边（放行详情长错误码曾裁切）、Token 弹窗口令下图标残留；
- [ ] pending/webhooks 的行内展开/Popover 详情态（基线未判定，点开看是否超视口）；
- [ ] 真机（或设备模拟）触摸滚动：表格横滑容器是否有可滑提示、抽屉/弹窗手势关闭；
- [ ] 浅色主题抽查 nodes/settings（脚本默认深色；复测可临时把 `audit.mjs` 初始化脚本的 `noder_theme` 改 `light` 重跑 `--only=nodes,settings`）。

## 故障排查

- 「后端未就绪」：看临时目录 `server.log`（清理后已删——排查时先注释 `run.sh` 的 `rm -rf "$TMP"` 或改 `TMP` 为固定目录）；多半是 8081 被占，用 `AUDIT_PORT=18081 scripts/mobile-audit/run.sh`（注意 `web/vite.config.ts` 代理仍是 8081，`--with-dev` 时需后端也在 8081）。
- 解锁屏卡住：`audit.mjs` 会用 `AUDIT_TOKEN`（默认 `audit-local-token-2026`，须与 `run.sh` 里的 `ADMIN_SECRET_TOKEN` 一致）走解锁流程；看到解锁屏截图即说明流程断了。
- Chromium 起不来：设 `CHROMIUM_PATH=/path/to/chromium`，或装 playwright 自带浏览器后删掉脚本里的默认探测。
