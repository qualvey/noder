#!/usr/bin/env bash
# 用本机 sing-box 二进制校验完整配置（注入节点后的产物，不是模板残片）。
# 背景：AI 容易输出旧版本已删除的字段；以二进制 check 为准，不以任何文档快照为准。
# 用法：scripts/check-singbox-config.sh <config.json> [config2.json ...]
#       scripts/check-singbox-config.sh --selftest
# 环境：SING_BOX_BIN 指定二进制路径（默认 PATH 中的 sing-box）
set -uo pipefail

BIN="${SING_BOX_BIN:-sing-box}"
command -v "$BIN" >/dev/null 2>&1 || { echo "ERROR: 找不到 sing-box 二进制（SING_BOX_BIN=$BIN）" >&2; exit 2; }

echo "== $("$BIN" version | head -n 1) (bin: $BIN)"

run_selftest() {
  # 不用 local：EXIT trap 在函数返回后才展开变量时引用不到 local
  tmp="$(mktemp -d)"; trap 'rm -rf "${tmp:-}"' EXIT
  # 最小完整配置：结构对齐 internal/service/singbox 的 DefaultSingboxTemplateJSON
  # + 一个 vless/reality outbound（带 route.default_domain_resolver）。
  # 这是漂移哨兵：将来本机 sing-box 删除其中任一字段时 selftest 应失败，
  # 提醒按官方 Migration 页同步更新本脚本，而不是改成绕过校验。
  cat > "$tmp/selftest.json" <<'JSON'
{
  "log": {"level": "info", "timestamp": true},
  "dns": {
    "servers": [
      {"type": "udp", "tag": "local", "server": "223.5.5.5"},
      {"type": "https", "tag": "remote", "server": "8.8.8.8", "detour": "Proxy"}
    ]
  },
  "route": {"default_domain_resolver": "local"},
  "outbounds": [
    {"type": "direct", "tag": "direct"},
    {"tag": "Proxy", "type": "selector", "outbounds": ["urltest"]},
    {"tag": "urltest", "type": "urltest", "outbounds": ["vless-01"]},
    {
      "type": "vless",
      "tag": "vless-01",
      "server": "1.2.3.4",
      "server_port": 443,
      "uuid": "11111111-1111-1111-1111-111111111111",
      "flow": "xtls-rprx-vision",
      "tls": {
        "enabled": true,
        "server_name": "example.com",
        "utls": {"enabled": true, "fingerprint": "chrome"},
        "reality": {"enabled": true, "public_key": "99BZ0JCnaSB55YEQYOCV66GhKTiK2ZGMPR3b6D_Q3wo", "short_id": "1a91"}
      }
    }
  ]
}
JSON
  "$BIN" check -c "$tmp/selftest.json"
  local rc=$?
  [ $rc -eq 0 ] && echo "selftest: PASS" || echo "selftest: FAIL (exit=$rc)"
  return $rc
}

if [ "${1:-}" = "--selftest" ]; then
  run_selftest; exit $?
fi

if [ $# -eq 0 ]; then
  echo "Usage: $0 <config.json> [...] | --selftest" >&2
  echo "注意：templates/sing-box.json 是未注入节点的模板残片，单独 check 会因 selector/urltest 缺标签报 missing tags，请传完整生成配置。" >&2
  exit 2
fi

fail=0
for cfg in "$@"; do
  echo "== check $cfg"
  "$BIN" check -c "$cfg" || fail=1
done
exit $fail
