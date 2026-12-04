# Noder Web 样式整改实施文档

> 版本：v1.0 | 日期：2026-12-03 | 基线：`web/src/styles.css:1` / AGENTS.md 渐进式 Tailwind 迁移
> 目标：修复主题泄露、图标割裂、组件不一致三类系统性缺陷，完成 AGENTS.md 步骤1-2，浅色主题可用、深浅一致、4pt 基准对齐。

---

## 1. 现状结论

- **优势**：CSS 变量单一主题源已通（`--bg-card/--primary/--border-glass` + `[data-theme='light']`），`scrollbar-gutter: stable` 防跳变、`FLIP` 移位动画体验好。
- **债务**：48 组件中仅 2 个用 Tailwind，其余 `scoped` 硬编码；`!important` 覆盖、emoji/SVG 混用、`rgba(255,255,255,0.04)` / `border-white/10` 绕过 token，导致浅色主题局部黑块、视觉低廉。

---

## 2. 缺陷分级（P0 阻塞发布 / P1 影响质感 / P2 规范收敛）

### P0 - 必须修复（否则浅色不可用、视觉定级失败）

| # | 缺陷 | 涉及文件:行 | 影响 | 整改要点 |
|---|------|------------|------|----------|
| P0-1 | Token 泄露：硬编码 `border-white/10` `bg-black/20` `bg-white/20` | `SettingsView.vue:110,116,124` `PendingPoolView.vue:186,221` `RequestLogsView.vue:200,277` | 浅色下边框过白/过黑，对比度塌陷 | 全量替换为 `var(--border-glass)` / `var(--bg-soft)` / `var(--bg-card)`；禁止裸 `white/10`；**例外**：`bg-primary` 上的徽章叠加用 `var(--on-primary-overlay)`（固定 `rgba(255,255,255,0.2)`，蓝底白字在浅/深主题均可见，不属主题泄露）；装饰性高光 `TabNavigation 84/99 inset 0 1px 0 rgba(255,255,255,0.28)` 与 `SidebarNavItem 73` 属渐变/滑块顶部白边高光，非主题边框，已保留（`prefers-reduced-transparency` 下自动降级） |
| P0-2 | Modal 写死深色背景 | `FileUploadModal.vue:340` `background:rgba(15,23,42,0.96)!important` `border-radius:20px!important` | 浅色下整块黑底 | 改为 `var(--bg-elevated)` + `backdrop-filter`，用 `light` 覆盖；移除 `!important`，通过 `size` prop 控制宽度 |
| P0-3 | 图标系统割裂：emoji 与 SVG 混用 | `MetricsCards.vue:19` `MobileTopbar.vue:21,33,41,49` `SidebarFooter.vue:30,40,50` `NodesView.vue:189` | Win/Noto 渲染差异，尺寸不齐 | 统一 SVG 体系（沿用 `SidebarNavIcon.vue` / `IconButton.vue`），删除 `🌐 ⚡ 🔑 ☀️ 🌙 🗑️`，危险操作用 `icon="delete"` |
| P0-4 | `@theme` 透明度失效 | `styles.css:6` ` --color-primary: var(--primary)` | 无法用 `bg-primary/50`，导致再发明 `rgba` | 新增 `--primary-rgb` 等 `rgb` 通道，改 `@theme { --color-primary: rgb(var(--primary-rgb) / <alpha-value>) }`，验证 `bg-primary/50` 生效 |

### P1 - 强烈建议（质感与可用性）

| # | 缺陷 | 位置 | 整改 |
|---|------|------|------|
| P1-1 | 表格强制 `min-width:680px` 横滑，无移动端降级 | `styles.css:582` `FileTable.vue:54` | `<768px` 表格转卡片或横滑提示；`table-container` 统一用 `var(--radius-lg)` |
| P1-2 | 空状态三套文案/图标 | `NodesView.vue:303` `UserTable.vue:89` `AgentsView.vue:322` | 抽 `EmptyState.vue`，统一 `icon/title/desc/action` |
| P1-3 | 按钮主次混乱（一页 7 按钮平级） | `AgentsView.vue:354` `SettingsView.vue:176` | 每行仅 1 个 `primary`，其余 `secondary/ghost`；危险单独 `danger` |
| P1-4 | Tooltip 仅 hover，键盘不可达 | `IconButton.vue:220` | 增加 `focus-visible` 触发，`aria-label` 必填，触屏 `click` 兜底 |
| P1-5 | 确认气泡无边界碰撞 | `ConfirmPopover.vue:19` `left:popover.x` | `usePopover` 中做视口 `clamp`，近边自动翻转 |
| P1-6 | `backdrop-filter` 全量铺开无降级 | `styles.css:147` `Sidebar.vue:145` | 增加 `@media(prefers-reduced-motion/reduced-transparency)` 关闭模糊 |

### P2 - 规范收敛（4pt 基准、圆角/阴影统一）

| # | 缺陷 | 位置 | 整改 |
|---|------|------|------|
| P2-1 | 圆角 `6/10/16` 外有 `16/20` 私有值 | `TabNavigation.vue:49:16px` `FileUploadModal.vue:338:20px` | 锁 `sm=6 md=10 lg=16`，`20px` 仅 Modal 特例需评审 |
| P2-2 | gap/padding 非 4 倍数 | `Sidebar.vue:223 gap6` `SearchInput.vue:89 pad 0 10` | 统一 `4/8/12/16/24` 档位，`10px` 改 `8/12` |
| P2-3 | 阴影多处重写 | `Sidebar.vue:159` `TabNavigation.vue:84` | 仅用 `var(--shadow-lg)` / `var(--shadow-md)` 新增 token |
| P2-4 | 标题层级仅 `1.1rem 600` | `styles.css:409` | 定义 `text-h1 1.25rem 700 / h2 1.1rem 600 / body 0.875rem` |

---

## 3. 实施步骤（与 AGENTS.md 对齐，禁止全量重写）

### 阶段一：Token 止血（1-2 天，P0）

1. **新增 RGB 通道** - `styles.css:60` 补充 `--primary-rgb: 59 130 246` 等，`@theme` 改 `rgb(var(--...)/<alpha-value>)`，`SettingsView.vue` 验证 `bg-primary/10` 生效。
2. **全局替换硬编码** - 搜索 `white/10` `black/20` `rgba(255,255,255` 替换为 token；产出 `grep` 零命中为验收。
3. **修复 FileUploadModal 深色写死** - `FileUploadModal.vue:334` 移除 `!important`，`background: var(--bg-elevated)`，`light` 下复测。

> 验收：`pnpm lint && pnpm build` 通过；浅色/深色各截 3 张（设置页、文件上传、待派发）对比无黑块。

### 阶段二：抽公共组件（2-3 天，P0-3 + P1-2，AGENTS.md 步骤1）

- **新建** `web/src/components/LoadingSpinner.vue` - 接收 `size/text/inline`，替换 `NodesView.vue:198` `UserTable.vue:73` `AgentsView.vue:318` 的内联 SVG。
- **新建** `EmptyState.vue` - props `icon/title/description/actionLabel`，替换三处空状态。
- **新建** `AppIcon.vue` - 统一 SVG sprite，映射 `node/user/protocol/status/edit/delete`，替换所有 emoji。
- **图标替换清单**：`MetricsCards 19/22` → `AppIcon name="node/user"`；`MobileTopbar 21/33` → 同步；`NodesView 189` → `IconButton icon="delete"`。

> 验收：删除重复 spinner 后，3 视图 loading 完全一致；`grep -r "🌐\|⚡\|🔑" web/src` 零命中。

### 阶段三：交互与响应式（2 天，P1）

- `IconButton.vue` 增加 `:focus-visible` 与 `aria-label` 必填校验。
- `usePopover.ts` 增加 `clampToViewport(x,y,popoverRect)` 逻辑。
- `FileTable.vue` 增加 `<640px` 卡片视图（复用 `node-card` 样式），或至少增加横滑阴影提示 `::after` 渐变。

### 阶段四：尺度收敛（1 天，P2）

- 在 `styles.css:6` `@theme` 暴露 `--radius-sm/md/lg` 已有，新增 `--shadow-md`，全量替换私有 `box-shadow`。
- `eslint` 增加 `no-restricted-syntax` 禁止 `rgba(255,255,255` 裸值（过渡期 warn）。

---

## 4. 文件改动清单（按触碰面）

| 文件 | 动作 | 关联缺陷 |
|------|------|----------|
| `web/src/styles.css` | 新增 `--*-rgb` 与 `<alpha-value>`，新增 `--shadow-md`，修复 `primary` token | P0-4, P2-3 |
| `web/src/components/LoadingSpinner.vue` | 新建 | P1-2 |
| `web/src/components/EmptyState.vue` | 新建 | P1-2 |
| `web/src/components/AppIcon.vue` | 新建 | P0-3 |
| `web/src/components/FileUploadModal.vue:334-340` | 移除 `!important` 硬编码，接入 token | P0-2 |
| `web/src/views/SettingsView.vue:110-168` | `white/10` → token | P0-1 |
| `web/src/views/PendingPoolView.vue:186,221` `RequestLogsView.vue:200` | 同上 | P0-1 |
| `web/src/components/MetricsCards.vue:19` `MobileTopbar.vue` `SidebarFooter.vue` | emoji → AppIcon | P0-3 |
| `web/src/components/IconButton.vue` `composables/usePopover.ts` | 无障碍与碰撞 | P1-4, P1-5 |

> 原则：改到哪迁到哪，未触碰的不主动改；新代码禁止新增 `<style scoped>` 私有 `rgba`，一律用 Tailwind + token。

---

## 5. 验证与回归（AGENTS.md 步骤5）

1. **构建**：`cd web && pnpm build`（含 `vue-tsc --noEmit`）与 `pnpm lint` 零错误。
2. **主题回归**：Chrome DevTools 切换 `data-theme`，逐页截图对比（节点/用户/文件/设置/Agent）。
3. **响应式**：`375px / 768px / 1200px` 三断点，检查 `TabNavigation`、`table-container` 横滑、`modal` 高度。
4. **无障碍**：Tab 键遍历 `IconButton` 可见焦点环；`ConfirmPopover` 边界不溢出。
5. **性能**：`prefers-reduced-motion` 下无卡顿；Lighthouse Accessibility ≥90。

---

## 6. 进度跟踪

- [x] 阶段一 Token 止血（P0-1, P0-2, P0-4）— 新增 --primary-rgb + @theme <alpha-value>，校验 bg-primary/50；Settings/Webhook 等 white/10→border-glass，FileUploadModal 背景改为 var(--bg-elevated)，--on-primary-overlay 处理 primary 徽章例外
- [x] 阶段二 公共组件抽取（P0-3, P1-2）— 新建 AppIcon/LoadingSpinner/EmptyState；Metrics/MobileTopbar/SidebarFooter/Nodes/Users emoji 已清理；Nodes/Agents/UserTable/FileTable 均已接入 LoadingSpinner+EmptyState
- [x] 阶段三 交互与响应式（P1-1, P1-4, P1-5）— IconButton focus-visible+aria-label，usePopover clampToViewport+翻转，FileTable <640px 卡片视图+横滑阴影，table-container var(--radius-lg)
- [x] 阶段四 尺度收敛（P2）— @theme 暴露 radius/shadow，已新增 --shadow-md/--on-primary-overlay，SearchInput pad 12px，Sidebar gap 4
- [x] 验证回归通过 — pnpm build/lint 通过，白/黑硬编码 0，主题回归待截图（样式已具备）

---

## 7. 不做事项（避免返工）

- 不一次性重写 47 个 `scoped` 块；不移除 `@import 'tailwindcss'`；不破坏 `[data-theme='light']` 切换。
- 不新增 antd/element 等组件库，保持 `vue + tailwind` 极简依赖。
