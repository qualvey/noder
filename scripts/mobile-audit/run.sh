#!/usr/bin/env bash
# 一键移动端审计：构建并启动本地临时后端 → 造数 → 跑 audit.mjs → 停服。
# 用法：scripts/mobile-audit/run.sh [--with-dev] [--rebuild] [透传给 audit.mjs 的参数，如 --only=nodes,users]
# 默认测磁盘上现行 static/（与源码同源构建的产物）；源码刚改未构建时加 --rebuild 先 pnpm build。
# 退出码：audit.mjs 的退出码（有「不合格」或 P0 失败时为 1，基线现状如此）。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

WITH_DEV=0
REBUILD=0
AUDIT_ARGS=()
for a in "$@"; do
  if [ "$a" = "--with-dev" ]; then WITH_DEV=1;
  elif [ "$a" = "--rebuild" ]; then REBUILD=1;
  else AUDIT_ARGS+=("$a"); fi
done

export AUDIT_PORT="${AUDIT_PORT:-8081}"
export AUDIT_TOKEN="${AUDIT_TOKEN:-audit-local-token-2026}"
export PORT="$AUDIT_PORT" APP_ENV=development
export ADMIN_SECRET_TOKEN="$AUDIT_TOKEN" MALL_SERVICE_SECRET=audit-mall-local
export AUDIT_BASE="http://127.0.0.1:$AUDIT_PORT"
export AUDIT_OUT="${AUDIT_OUT:-docs/mobile-ui-audit-rerun}"

TMP="$(mktemp -d "${TMPDIR:-/tmp}/noder-audit.XXXXXX")"
export DB_PATH="$TMP/data.db" AUDIT_DB_PATH="$TMP/data.db" FILES_DIR="$TMP/files"
mkdir -p "$TMP/files"
PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do [ -n "$pid" ] && kill "$pid" 2>/dev/null || true; done
  # vite dev 只绑 ::1，pnpm 包装进程杀不干净时按端口兜底
  for port in 5273; do
    for pid in $(ss -ltnp 2>/dev/null | grep -E ":$port\\b" | grep -o 'pid=[0-9]*' | cut -d= -f2 | sort -u); do kill "$pid" 2>/dev/null || true; done
  done
  rm -rf "$TMP"
}
trap cleanup EXIT

if [ "$REBUILD" = 1 ]; then
  echo "== rebuild frontend (pnpm build -> static/) =="
  (cd web && pnpm build)
fi
echo "== build backend =="
go build -o "$TMP/noder" ./cmd/server
echo "== start backend on :$AUDIT_PORT (tmp db: $TMP/data.db) =="
"$TMP/noder" >"$TMP/server.log" 2>&1 &
PIDS+=($!)
for i in $(seq 1 30); do
  if curl -s -o /dev/null -w '%{http_code}' "$AUDIT_BASE/api/auth/check" -H "X-Admin-Token: $AUDIT_TOKEN" | grep -q 200; then break; fi
  sleep 1
done
curl -s "$AUDIT_BASE/api/auth/check" -H "X-Admin-Token: $AUDIT_TOKEN" | grep -q '"valid":true' || { echo "后端未就绪，日志：$TMP/server.log"; cat "$TMP/server.log"; exit 2; }

if [ "$WITH_DEV" = 1 ]; then
  echo "== start vite dev on :5273 (仅供 agent-detail 旁路渲染) =="
  (cd web && nohup pnpm dev >"$TMP/vite.log" 2>&1 & echo $! >"$TMP/vite.pid")
  PIDS+=("$(cat "$TMP/vite.pid")")
  for i in $(seq 1 30); do
    curl -s -o /dev/null http://localhost:5273/ && break || sleep 1
  done
  export AUDIT_DEV_BASE="http://localhost:5273"
fi

echo "== seed =="
python3 scripts/mobile-audit/seed.py

echo "== audit deps =="
if [ ! -d scripts/mobile-audit/node_modules/playwright-core ]; then
  (cd scripts/mobile-audit && npm install --no-audit --no-fund)
fi

echo "== audit (out: $AUDIT_OUT) =="
set +e
node scripts/mobile-audit/audit.mjs "${AUDIT_ARGS[@]:-}"
STATUS=$?
set -e
echo "== done. 摘要见 $AUDIT_OUT/summary.md（未修复基线下退出码 1 为预期） =="
exit $STATUS
