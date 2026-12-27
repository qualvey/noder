#!/usr/bin/env python3
"""移动端审计造数：对新建临时库灌入基线数据（API + 直插日志表）。

环境变量：AUDIT_BASE（默认 http://127.0.0.1:8081）、AUDIT_TOKEN、AUDIT_DB_PATH。
前提：后端已用全新临时 DB 启动（见 run.sh）。只用于本地临时库，禁止指向生产。
"""
import json, os, sqlite3, urllib.request, urllib.error, uuid

BASE = os.environ.get("AUDIT_BASE", "http://127.0.0.1:8081")
TOK = os.environ.get("AUDIT_TOKEN", "audit-local-token-2026")
DB_PATH = os.environ.get("AUDIT_DB_PATH", "")
H = {"X-Admin-Token": TOK, "Content-Type": "application/json"}


def call(method, path, body=None, headers=None, raw=None):
    data = raw if raw is not None else (json.dumps(body).encode() if body is not None else None)
    req = urllib.request.Request(BASE + path, data=data, method=method, headers=headers or H)
    try:
        with urllib.request.urlopen(req) as r:
            return r.status, json.loads(r.read().decode() or "{}")
    except urllib.error.HTTPError as e:
        return e.code, {"detail": e.read().decode()[:300]}


def unwrap(r):
    if isinstance(r, dict):
        return r.get("data", r)
    return r


LONG_NAME = "这是一个非常非常长的节点名称用于测试移动端截断与换行-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
nodes = [
    {"tag": "hk-01", "node_name": "香港 HK-01", "protocol": "vless", "server_address": "203.0.113.11", "server_port": 443, "security": "tls", "sni": "hk01.example-audit.invalid", "transport_type": "ws", "path": "/audit-ws", "fingerprint": "chrome", "remark": "审计造数·ws", "country": "HK"},
    {"tag": "jp-02", "node_name": "日本 Tokyo-02", "protocol": "vless", "server_address": "203.0.113.12", "server_port": 8443, "security": "reality", "sni": "www.example-audit.invalid", "public_key": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "short_id": "ab12", "fingerprint": "chrome", "flow": "xtls-rprx-vision", "remark": "审计造数·reality", "country": "JP"},
    {"tag": "us-03", "node_name": "美国 US-03", "protocol": "anytls", "server_address": "203.0.113.13", "server_port": 443, "security": "tls", "sni": "us03.example-audit.invalid", "remark": "审计造数·anytls", "country": "US"},
    {"tag": "sg-04", "node_name": "新加坡 SG-04", "protocol": "vless", "server_address": "203.0.113.14", "server_port": 443, "security": "tls", "sni": "sg04.example-audit.invalid", "transport_type": "direct", "remark": "审计造数·direct", "country": "SG"},
    {"tag": "long-name-node", "node_name": LONG_NAME, "protocol": "vless", "server_address": "long-hostname.example-audit.invalid", "server_port": 443, "security": "tls", "sni": "long.example-audit.invalid", "transport_type": "ws", "path": "/very/long/path/for/audit-overflow-check-0123456789", "fingerprint": "firefox", "remark": "长文本边界行：节点名/路径/SNI 全长", "country": "NL"},
    # 注：71 字符长 tag 边界行在基线审计中单列 P3（卡内尾裁），不入默认种子——否则页面级横溢会常亮、淹没回归信号。
    {"tag": "tuic-06", "node_name": "台湾 TW-06", "protocol": "tuic", "server_address": "203.0.113.16", "server_port": 443, "uuid": "11111111-1111-4111-8111-111111111111", "password": "audit-pass", "congestion_control": "bbr", "remark": "审计造数·tuic", "country": "TW"},
    {"tag": "off-07", "node_name": "停用节点 OFF-07", "protocol": "vless", "server_address": "203.0.113.17", "server_port": 443, "security": "tls", "sni": "off07.example-audit.invalid", "is_active": False, "remark": "审计造数·已停用", "country": "DE"},
    {"tag": "kr-08", "node_name": "韩国 KR-08", "protocol": "socks5", "server_address": "203.0.113.18", "server_port": 1080, "country": "KR", "remark": "审计造数·socks5"},
]
for n in nodes:
    s, r = call("POST", "/api/nodes", n)
    print("node", n["tag"][:28], s)

users = [
    ("审计用户甲", "普通用户备注"), ("审计用户乙", ""), ("customer-long-name-测试用户丙ABCDEFGHIJKLMNOP", "长名称用户"),
    ("用户丁-disabled", "x"), ("Eve", "EN name"), ("用户己", "备注很长的用户用于测试列表截断与换行行为表现是否正常ABCDEFG"),
    ("用户庚", ""), ("用户辛", "新用户"),
]
for i, (name, remark) in enumerate(users, 1):
    s, r = call("POST", "/api/users", {"name": name, "remark": remark, "token": f"audit-user-token-{i}"})
    print("user", name[:18], s)

agent_ids = []
for name in ["审计线路机-01", "audit-agent-02"]:
    s, r = call("POST", "/api/agents", {"name": name})
    d = unwrap(r)
    print("agent", name[:18], s)
    if isinstance(d, dict) and d.get("id"):
        agent_ids.append(d["id"])


def upload_file(fname, content, remark):
    boundary = "----audit" + uuid.uuid4().hex
    def field(n, v):
        return f"--{boundary}\r\nContent-Disposition: form-data; name=\"{n}\"\r\n\r\n{v}\r\n".encode()
    body = (b"--" + boundary.encode() + b"\r\nContent-Disposition: form-data; name=\"file\"; filename=\""
            + fname.encode() + b"\"\r\nContent-Type: text/plain\r\n\r\n" + content.encode() + b"\r\n")
    body += field("name", fname) + field("remark", remark) + field("file_type", "file")
    body += f"--{boundary}--\r\n".encode()
    return call("POST", "/api/files", headers={"X-Admin-Token": TOK, "Content-Type": f"multipart/form-data; boundary={boundary}"}, raw=body)


for i in range(1, 7):
    s, r = upload_file(f"audit-file-{i}.txt", f"audit fixture file {i}\n" * 5, "" if i % 2 else "审计文件备注")
    print("file", i, s)

for nm, tgt, fmt in [("审计分支甲", "sing-box", "json"), ("audit-branch-beta", "mihomo", "yaml"), ("分支丙长名称测试", "xray", "json")]:
    s, r = call("POST", "/api/template-branches", {"name": nm, "target": tgt, "content_format": fmt, "content": "{}", "remark": "审计造数模板分支"})
    print("branch", nm, s)

# Agent 拓扑（protocol 字段必填）+ 运维指令（action 枚举 restart_xray）
if agent_ids:
    topo = {
        "inbounds": [{"tag": "in-audit-1", "protocol": "vless", "listen": "0.0.0.0", "port": 443,
                      "settings": {"clients": [], "decryption": "none"},
                      "streamSettings": {"network": "tcp", "security": "reality",
                                         "realitySettings": {"dest": "www.example-audit.invalid:443", "serverNames": ["www.example-audit.invalid"],
                                                             "privateKey": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", "shortIds": ["ab12"]}}}],
        "outbounds": [{"tag": "direct", "protocol": "freedom"}, {"tag": "block", "protocol": "blackhole"}],
        "routing": {"domainStrategy": "IPIfNonMatch", "rules": []},
    }
    print("topology:", call("PUT", f"/api/agents/{agent_ids[0]}/topology", topo)[0])
    print("action:", call("POST", f"/api/agents/{agent_ids[0]}/xray/action", {"action": "restart_xray"})[0])

# --- 直插日志类表（无 API 写入口，审计基线数据）---
if DB_PATH:
    from datetime import datetime, timedelta, timezone
    con = sqlite3.connect(DB_PATH)
    now = datetime.now(timezone.utc).replace(tzinfo=None)
    def ts(h): return (now - timedelta(hours=h)).strftime("%Y-%m-%d %H:%M:%S")
    def uid(): return str(uuid.uuid4())
    countries = ["HK", "JP", "US", "SG", "NL", "KR", "DE", "TW", "GB"]
    for i in range(9):
        cid = uid()
        con.execute("INSERT INTO credentials (id,user_id,scheme,display_name,uuid_value,status,is_default,secret_config,created_at,updated_at) VALUES (?,?,?,?,?,'active',0,'{}',?,?)",
                    (cid, 2 + (i % 8), "vless", f"审计凭证{i+1}", uid(), ts(9 - i), ts(1)))
        status = "pending_procurement" if i < 5 else "pending"
        con.execute("""INSERT INTO access_grants (id,user_id,endpoint_id,credential_id,external_ref,display_name,status,override_config,plan_type,country,product_title,traffic_quota_bytes,created_at,updated_at)
                       VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                    (uid(), 2 + (i % 8), 1 + (i % 11), cid, f"ORDER-AUDIT-{i+1:03d}",
                     "长产品标题测试商品ABCDEFGHIJKLMNOPQRSTUVWXYZ独享线路一年付" if i == 4 else f"审计订阅{i+1}",
                     status, "{}", "exclusive" if i % 2 else "shared", countries[i],
                     "长产品标题测试商品ABCDEFGHIJKLMNOPQRSTUVWXYZ独享线路一年付" if i == 4 else f"审计线路 {countries[i]} {i+1} 年付",
                     107374182400, ts(50 - i * 5), ts(2)))
    for i in range(8):
        con.execute("""INSERT INTO service_release_logs (subscription_id,credential_id,endpoint_id,external_ref,caller_ip,request_id,http_status,business_code,error_code,message,delivered,deployment_count,agent_online,latency_ms,created_at)
                       VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)""",
                    (f"sub-audit-{i+1:03d}-long-subscription-identifier", uid(), 1 + i, f"ORDER-AUDIT-{i+1:03d}", "198.51.100.23", f"req-audit-{i+1}",
                     [200, 201, 200, 502, 200, 400, 200, 503][i], [0, 0, 0, 50201, 0, 40001, 0, 50301][i],
                     None if i % 3 == 0 else "UPSTREAM_TIMEOUT_LONG_ERROR_CODE_FOR_TRUNCATION_CHECK",
                     "审计发布日志：下发成功" if i % 3 == 0 else "审计失败日志：上游超时，端点未绑定 Agent",
                     1 if i % 3 == 0 else 0, i % 3, 1 if i % 2 == 0 else 0, 120 + i * 37, ts(20 - i * 2)))
    routes = [("POST", "/api/service/subscriptions/provision"), ("GET", "/api/admin/subscriptions/pending"), ("POST", "/api/agent/v1/heartbeat"), ("GET", "/sub"), ("POST", "/api/admin/subscriptions/deliver-to-order"), ("GET", "/api/nodes"), ("PUT", "/api/agents/audit/topology"), ("POST", "/xray?token=audit")]
    for i, (m, r) in enumerate(routes):
        con.execute("""INSERT INTO request_logs (source,direction,method,route,resource,caller_ip,request_id,http_status,latency_ms,request_body,response_body,created_at)
                       VALUES (?,?,?,?,?,?,?,?,?,?,?,?)""",
                    (["mall", "agent", "noder-out"][i % 3], ["inbound", "inbound", "outbound"][i % 3], m, r, f"res-{i+1}", "198.51.100.23", f"req-u-{i+1}",
                     [200, 200, 202, 200, 400, 200, 200, 404][i], 45 + i * 21, '{"audit":true}', '{"code":0,"message":"ok"}', ts(15 - i * 2)))
        con.execute("""INSERT INTO service_request_logs (method,resource,route,caller_ip,request_id,http_status,latency_ms,request_body,response_body,created_at)
                       VALUES (?,?,?,?,?,?,?,?,?,?)""",
                    (m, f"res-{i+1}", r, "198.51.100.23", f"req-s-{i+1}", [200, 200, 202, 200, 400, 200, 200, 404][i], 45 + i * 21, '{"audit":true}', '{"code":0}', ts(15 - i * 2)))
    for i, st in enumerate(["sent", "pending", "retry", "failed", "sent", "pending", "failed", "sent"]):
        con.execute("""INSERT INTO webhook_events (event_id,event_type,subscription_id,external_order_no,payload,status,attempts,last_error,created_at,updated_at)
                       VALUES (?,?,?,?,?,?,?,?,?,?)""",
                    (uid(), ["provision.succeeded", "provision.failed", "subscription.delivered"][i % 3], f"sub-audit-{i+1:03d}", f"ORDER-AUDIT-{i+1:03d}",
                     json.dumps({"audit": True, "subscriptionId": f"sub-audit-{i+1:03d}", "note": "长载荷用于webhook详情弹窗换行测试ABCDEFGHIJKLMNOPQRSTUVWXYZ"}),
                     st, i % 4, "上游连接超时（审计造数）" if st in ("failed", "retry") else None, ts(30 - i * 3), ts(10 - i)))
    for i, (v, a, p) in enumerate([("1.12.0-audit", "amd64", "windows"), ("1.12.0-audit", "arm64", "linux")]):
        con.execute("INSERT INTO singbox_release (version,arch,platform,channel,stored_name,sha256,size,is_active,remark,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)",
                    (v, a, p, "stable", f"audit-singbox-{v}-{a}.zip", "a" * 64, 31457280 + i * 1024, 1, "审计造数制品", ts(72), ts(72)))
    for i, (v, a, p) in enumerate([("25.1.1-audit", "amd64", "windows"), ("25.1.1-audit", "arm64", "linux")]):
        con.execute("INSERT INTO xray_release (version,arch,platform,channel,stored_name,sha256,size,is_active,remark,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)",
                    (v, a, p, "stable", f"audit-xray-{v}-{a}.zip", "b" * 64, 20971520 + i * 1024, 1, "审计造数制品", ts(72), ts(72)))
    con.commit(); con.close()
    print("db inserts done")

print("FIRST_AGENT_ID=" + (agent_ids[0] if agent_ids else ""))
print("seed done")
