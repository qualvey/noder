# xray-agent 一键安装 · 线上运维手册

> 面向运维。一次发版做一次第 1 节；日常加机器只做第 3 节。
> 原理：noder 只发 `bootstrap token + 期望配置`，`xray-core` 由 `xray-agent`
> supervisor 首次启动时自动拉起，**线路机无需预装 xray**。

---

## 1. 发版（xray-agent 仓库有新版本时做一次）

1. 在 `xray-agent`（`github.com/qualvey/xgent`，`public` 分支）打 tag 并 push：
   ```bash
   git checkout public && git push origin public
   git tag v0.1.0 && git push origin v0.1.0
   ```
   CI（`release.yml`）自动构建并产生 **draft** Release。
2. 打开 GitHub → Releases，找到该 draft，**点 Publish**（draft 状态下
   `latest/download` 取不到包，必须发布）。
3. 发布后确认产物存在（命名必须完全一致，noder 按此约定拼接）：
   - `xray-agent_linux_amd64.tar.gz` / `xray-agent_linux_amd64.tar.gz.sha256`
   - `xray-agent_linux_arm64.tar.gz` / `xray-agent_linux_arm64.tar.gz.sha256`
4. 取两个 `.sha256` 文件里的哈希值，记下来给第 2 节用。

## 2. noder 线上配置（发版后 / 首次上线时做）

在生产 `.env`（`compose.prod.yaml` 同目录）里填：

```bash
# 公网地址（必填）：安装命令里的 --noder 参数就用它。
# 不填则按请求 Host 推导，反代/NAT 下线路机连不上。
NODER_PUBLIC_BASE_URL=https://noder.example.com

# 制品版本标识（展示 + 安装回报告知用）。
AGENT_RELEASE_VERSION=v0.1.0
# 二选一：
#  A. 按约定拼接（推荐）：BASE_URL/xray-agent_linux_{amd64,arm64}.tar.gz
AGENT_RELEASE_BASE_URL=https://github.com/qualvey/xgent/releases/download/v0.1.0
#  B. 每个架构单独指定（覆盖 A，适合换 CDN/内网镜站）：
# AGENT_RELEASE_URL_AMD64=https://mirror.example.com/xray-agent_linux_amd64.tar.gz
# AGENT_RELEASE_URL_ARM64=https://mirror.example.com/xray-agent_linux_arm64.tar.gz

# 对应 tar.gz 的 SHA-256（必填，安装脚本强制校验，缺失则拒绝安装）。
AGENT_RELEASE_SHA256_AMD64=<amd64 的 sha256>
AGENT_RELEASE_SHA256_ARM64=<arm64 的 sha256>

# 下发给 agent 的同步周期秒数，按需改。
AGENT_SYNC_INTERVAL_SEC=15
```

`compose.prod.yaml` 已把以上变量透进 `noder` 容器（`environment` 段），
改完 `.env` 后生效：

```bash
docker compose -f compose.prod.yaml up -d noder
docker exec noder-web env | grep -E 'NODER_PUBLIC|AGENT_'
```

自查清单：`NODER_PUBLIC_BASE_URL` 必须从公网 `curl` 可达；
两个 SHA 必须与 Release 页 `.sha256` 一致（升级版本时同步换）。

## 3. 加一台线路机（日常操作）

1. noder 后台 → Agent 管理 → 新增 Agent（记下 `agent_id`）→ 绑定 endpoint。
2. 点该 Agent 的 **安装**，选 endpoint，生成命令（示例）：
   ```bash
   curl -fsSL 'https://noder.example.com/api/agent/install.sh' \
     | sudo bash -s -- --token 'agt_boot_xxx'
   ```
   `token` 15 分钟有效、一次性，用完/过期重新生成。
3. 在线路机上以 **root** 执行。脚本会：换长期 token → 写
   `/etc/xray-agent/config.yaml`（0600）→ 验 SHA → 装二进制 →
   注册 `systemd` 并启动。`xray-core` 不用管，agent 首次启动自动装好。

线路机前置要求：`root`、`systemd`、`curl/python3/tar/sha256sum`；
出站能到 `NODER_PUBLIC_BASE_URL`（443）和 `github.com`（agent 拉 xray 用，
内网镜站方案可免）。

## 4. 验证

```bash
systemctl is-active xray-agent xray
journalctl -u xray-agent -n 50 --no-pager
```

noder 侧确认三处：

| 位置 | 期望 |
| :--- | :--- |
| Agent 列表心跳 | 上线（90s 内有心跳） |
| `agent_bootstrap_tokens.install_params.result.status` | `success`（`failed` 则看 `message`，见下表） |
| endpoint 绑定状态 | `active`，无 drift |

## 5. 排错

| 现象 | 查哪里 |
| :--- | :--- |
| `Noder has no xray-agent release URL / SHA256` | 第 2 节 env 没填或容器没重建 |
| `bootstrap exchange failed` | token 过期/已消费，重新生成；或线路机到 noder 网络不通 |
| `SHA256 verification failed` | 版本与 SHA 不匹配，核对 Release 产物是否刚更新 |
| `service failed to start` | `journalctl -u xray-agent` 看日志，多为端口占用或 xray 拉取失败 |
| `config already exists` | 重装加 `--force`（旧二进制自动备份到 `/usr/local/bin/xray-agent.backup.*`） |
| agent 一直 offline | 检查线路机出站 443、`NODER_PUBLIC_BASE_URL` 是否公网可达、系统时间偏差 |

## 6. 升级 / 回滚

- 升级 agent：发版（第 1 节）→ 更新 `.env` 的 `VERSION` + 两个 `SHA` →
  重建容器 → 线路机重跑安装命令加 `--force`。
- 回滚：`cp /usr/local/bin/xray-agent.backup.* /usr/local/bin/xray-agent && systemctl restart xray-agent`。
- 只换 xray-core 版本：改 `xray-agent` 发版里的 pin 值走同样流程，noder 侧不用动。
