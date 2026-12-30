# AGENTS — sing-box 配置生成铁律（本仓库）

> 为什么要有这文件：AI 训练数据里的 sing-box 多停在 1.8–1.11 的旧格式，
> 而本机/线上已是 1.12+ 新格式（DNS `type+server`、规则动作、`endpoints`、
> `services` 等）。靠记忆写配置必然漂移。本文件把「查什么、按哪个版本查、
> 怎么验」定成强制流程；完整角色规则见 `.agent/sing-box.md`（与同目录
> `.agent/xray.md` 对 Xray 的规则同构）。

## 强制流程（写/改任何 sing-box 配置或生成代码前，缺一不可）

1. **先锁版本**：`sing-box version`（本机校验用哪个二进制），并确认目标客户端
   版本（用户指定 > 线上实际 > 本机版本）。字段的 `Since sing-box X` 必须
   ≤ 目标版本才可用；`llms-full.txt` 是最新开发版口径，里面更新版本的字段
   禁止用到旧目标版本上。
2. **先读本仓库真源，不要从记忆拼**：
   - `templates/sing-box.json`（现行模板，已是 1.12+ DNS 新格式，在用样板）
   - `internal/service/singbox/singbox.go`（vless/tuic/anytls 实际生成逻辑、
     `DefaultSingboxTemplateJSON`）
   - `internal/contract/contract.go`（协议契约：必填/依赖/枚举）
   - `doc/node_contract.md` 只作设计意图参考，文中 Python 路径已过时，
     与代码冲突时**以 Go 代码为准**。
3. **再查官方文档对应章节确认每个字段**：
   - 全量文本：https://sing-box.sagernet.org/llms-full.txt （先拉文本搜章节，
     不要对官网页面凭记忆作答）
   - 迁移：https://sing-box.sagernet.org/en/docs/migration/
   - 废弃：https://sing-box.sagernet.org/en/docs/deprecated/
   - 文档没提到的字段/组合，一律写「文档未提及，不能确认」，禁止猜、禁止
     用社区模板/V2Ray 习惯补全，禁止把已废弃字段重新写回来。
4. **生成后必须用二进制校验**（模板残片不能直接验，见下）：
   ```bash
   scripts/check-singbox-config.sh <完整生成配置.json>
   scripts/check-singbox-config.sh --selftest   # 验脚本+本机二进制本身
   ```
   `check` 报 deprecated/migration 相关错误时，按官方 Migration 页逐项改，
   不跟报错争辩、不降级关闭校验。
5. **笔记是次级来源**：obnotes 里 sing-box 相关篇是部署经验，不是 schema 真源；
   可能已过时（例：`部署singbox.md` 还在装 alpha 包）。字段对错只认
   「官方文档 + 本机二进制 check + 本仓库代码/模板」三方，笔记冲突时以三方为准，
   并提醒用户更新对应笔记。

## 已知高频过时写法（索引，依据仍以 Migration/Deprecated 页为准）

- 1.12 删：`geoip`/`geosite`（→ `rule_set`）、TUN `inet4_address` 等（→ `address`）
- 1.13 删：入站 `sniff`/`domain_strategy`（→ 路由规则动作）、`dns` 出站
  （→ `hijack-dns` 动作）、WireGuard 出站（→ `endpoints`）、direct 覆盖字段
  （→ `route-options`）
- 1.14 删：DNS 服务器旧 `address` 格式（→ `type`+`server`，如
  `{"type":"https","server":"8.8.8.8"}`）、DNS 规则里的 `outbound` 项、
  出站 `domain_strategy`（后两者 → `domain_resolver`）；多个 DNS 服务器且
  节点 server 是域名时，1.14 起必须有 `domain_resolver` 或
  `route.default_domain_resolver`，否则启动检查直接失败。

## 校验边界（别误读）

- `templates/sing-box.json` 单独跑 `sing-box check` 会报
  `initialize outbound[2]: missing tags`——因为 selector/urltest 的节点列表
  要运行时注入（`GenerateSingboxConfigFromTemplate`）。这不是模板格式错误，
  要验必须验**注入节点后的完整配置**，或跑 `--selftest`。
- `sing-box check` 只验「本机这个二进制接受」，不验目标客户端版本、
  也不验业务语义（tag 引用对齐、契约字段齐全仍要靠 `contract.go` 与单测）。
- 生成代码的回归仍走 `go test ./internal/service/singbox/...`。
