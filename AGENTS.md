# 项目开发规则

## 前端长期方案：Tailwind 迁移与组件化

> 状态：已确定方向，渐进式执行（不推倒重来）。
> 适用范围：`web/`（Vue 3 + Vite + Tailwind CSS 4 + vue-i18n + vue-router）。

### 一、现状（决策依据）

- Tailwind 4 已安装并在 `web/src/styles.css:1` 通过 `@import 'tailwindcss'` 引入，但 48 个 Vue 组件里真正使用工具类的只有 `NodeTransferTool.vue` 与 `AgentsView.vue` 的零星几处（`flex` / `gap-2` / `text-sm`）。
- 其余 47 个组件各自写 `<style scoped>`，全局 `styles.css` 约 988 行。同类结构（如 loading 标记）在多个视图里复制粘贴，曾因其中一份漏写样式导致用户页 loading 图标靠左未居中。
- 主题系统已成熟：CSS 变量（`--primary` / `--bg-soft` / `--text-muted` 等）+ `[data-theme='light']` 切换。这是最难的部分且已完成，Tailwind 的任务是**接入**它，而不是替代它。
- 未使用 antd / element-ui 等组件库，`package.json` 依赖仅 vue、vue-i18n、vue-router、tailwind、qrcode.vue、jsqr。

### 二、核心原则

1. **不搞全量重写**：禁止冻结功能开发做集中式"样式重写冲刺"。48 个组件一次性迁移风险高、收益低。
2. **接 token，不另起炉灶**：Tailwind 颜色/间距必须复用现有 CSS 变量，保持单一主题来源，避免两套设计系统漂移。
3. **改到哪迁到哪**：因需求或 bug 触碰老组件时，顺手把该组件迁移到 Tailwind；未触碰的不主动改。
4. **新代码只用 Tailwind**：新组件、新页面、新功能一律不再新增 `<style scoped>`（见第五节例外）。
5. **先抽公共组件**：重复结构先组件化，优先级高于切换 CSS 方案本身——它直接消除"复制粘贴漏改"类 bug。
6. **选择器统一用 AppSelect**：所有下拉选择（selector）一律使用通用组件 `web/src/components/AppSelect.vue`，禁止新增原生 `<select>` 或另写下拉；存量原生 `<select>` 触碰时直接替换为 AppSelect（与原则 3「改到哪迁到哪」一致）。空值「全部/未选」用 `value: ''` 的选项、数值选项直接用 number 值、选中联动用 `@update:model-value` 显式处理，均属该组件的通用用法，不要绕过它另造选择器。

### 三、执行步骤

#### 步骤 1（优先）：抽取公共组件

把跨视图重复的结构收拢成组件，放在 `web/src/components/`：

- `LoadingSpinner.vue`：SVG 圆环 + `@keyframes spin`，props 支持尺寸、文案、inline 模式。
- 表格 loading 行 / 空状态（EmptyState）：目前 `UserTable.vue`、`NodesView.vue`、`AgentsView.vue`、`ReleaseLogsView.vue`、`FileUploadModal.vue` 各有一套。
- `AppSelect.vue`：已是通用下拉组件，所有 selector（下拉选择器）一律用它，存量原生 `<select>` 后续直接替换为 AppSelect，不再为单个页面另写选择器。组件缺少某种形态时先扩展 `AppSelect` 本身。

验收：删除这些视图里重复的 spinner SVG，统一引用公共组件；用户页 loading 居中、节点页等页面表现一致。

#### 步骤 2：接入设计 token

在 `web/src/styles.css` 用 Tailwind 4 的 `@theme` 暴露现有变量：

```css
@theme {
  --color-primary: var(--primary);
  --color-muted: var(--text-muted);
  --color-soft: var(--bg-soft);
  --color-glass: var(--border-glass);
  /* 按需逐步补充 */
}
```

**注意透明度修饰符的坑**：若要支持 `bg-primary/50` 这类写法，token 不能写成裸 hex 或裸 `var()`，应使用带 alpha 占位的形式，例如 `--color-primary: rgb(var(--primary-rgb) / <alpha-value>)`，或改用 oklch 并保留 `<alpha-value>` 占位。否则透明度修饰符不生效。

验收：新代码中可用 `text-muted`、`bg-soft`、`border-glass` 等语义类名，且随明暗主题自动切换。

#### 步骤 3：新代码强制 Tailwind

- 新组件/新页面直接用工具类完成布局（flex/grid、间距、颜色、字号）。
- 老组件被修改时，把改动涉及的那部分样式一并转为工具类；不必强求整个组件一次性转完（允许过渡期混用）。

#### 步骤 4：保留必要的自定义 CSS

以下场景不强行套工具类，留在 CSS 中即可，必要时用 `@apply`：

- 复杂关键帧动画与 transition-group（如节点删除的 FLIP 移位动画，见 `web/guidline/refresh.md`）；
- 滚动条主题、伪元素、`::before` / `::after`；
- 主题切换相关的全局规则、`@supports` 降级；
- 复杂的 `:global([data-theme='light'])` 覆盖。

#### 步骤 5：验证与回归

- 迁移后执行 `cd web && pnpm build`（含 `vue-tsc --noEmit` 类型检查）与 `pnpm lint`。
- 人工回归明暗主题、响应式断点（见 `web/guidline/nav.md`）、loading/空状态布局。

### 四、禁止事项

- 不要为了"统一"而一次性重写全部 47 个 scoped 样式块。
- 不要在 Tailwind token 里写死颜色值，必须复用现有 CSS 变量。
- 不要把 loading / 空状态逻辑再复制一份到新视图——优先用公共组件。
- 不要新增原生 `<select>`，也不要绕开 `AppSelect` 自写下拉菜单；确有 AppSelect 不支持的形态时先扩展该组件，不得在业务组件里另造选择器（自由输入的联想框如 datalist 不在此列，它不是 selector）。
- 不要移除 `@import 'tailwindcss'` 或破坏 `[data-theme='light']` 主题切换。

### 五、进度跟踪

每完成一项在此勾选：

- [ ] 步骤 1：抽取 `LoadingSpinner.vue` 及表格 loading / 空状态组件，各视图统一引用
- [ ] 步骤 2：`@theme` token 接入，验证明暗主题与透明度修饰符
- [ ] 步骤 3：新代码全面使用 Tailwind，老组件随改随迁
- [ ] 步骤 4：确认保留的自定义 CSS 清单（动画、滚动条、伪元素等）
- [ ] 步骤 5：build / lint 通过，主题与响应式回归通过
- [x] `AppSelect` 通用选择器：全仓 selector 统一使用 `AppSelect.vue`，无残留原生 `<select>`
