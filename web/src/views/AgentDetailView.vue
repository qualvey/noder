<script setup lang="ts">
import { computed, inject, onBeforeUnmount, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api'
import type { Agent, AgentCommand } from '../types'
import AppSelect from '../components/AppSelect.vue'
import LoadingSpinner from '../components/LoadingSpinner.vue'
import { ToastKey } from '../injectionKeys'

const route = useRoute()
const router = useRouter()
const toast = inject(ToastKey)
const agentId = String(route.params.id || '')

const agent = ref<Agent | null>(null)
const loading = ref(true)
const saving = ref(false)
const commands = ref<AgentCommand[]>([])
const queueing = ref('')
const parseWarning = ref('')

interface InboundRow {
  tag: string
  protocol: string
  listen: string
  port: number
  network: string
  security: string
  serverNames: string
  privateKey: string
  publicKey: string
  shortIds: string
  tlsServerName: string
  wsPath: string
  wsHost: string
  extra: Record<string, unknown>
}
interface OutboundRow {
  tag: string
  protocol: string
  address: string
  port: number
  credential: string
  method: string
  extra: Record<string, unknown>
}
interface RoutingRow {
  inboundTag: string
  user: string
  outboundTag: string
  extra: Record<string, unknown>
}

const inbounds = ref<InboundRow[]>([])
const outbounds = ref<OutboundRow[]>([])
const routingRules = ref<RoutingRow[]>([])
const domainStrategy = ref('IPIfNonMatch')
const dnsText = ref('')
const policyText = ref('')
const logText = ref('')

const inboundProtocolOptions = [
  { value: 'vless', label: 'VLESS' },
  { value: 'vmess', label: 'VMess' },
  { value: 'trojan', label: 'Trojan' },
  { value: 'shadowsocks', label: 'Shadowsocks' },
]
const outboundProtocolOptions = [
  { value: 'freedom', label: 'Freedom（直连）' },
  { value: 'blackhole', label: 'Blackhole（阻断）' },
  { value: 'vless', label: 'VLESS' },
  { value: 'vmess', label: 'VMess' },
  { value: 'trojan', label: 'Trojan' },
  { value: 'shadowsocks', label: 'Shadowsocks' },
  { value: 'socks', label: 'SOCKS' },
  { value: 'http', label: 'HTTP' },
]
const networkOptions = [
  { value: 'tcp', label: 'TCP' },
  { value: 'ws', label: 'WebSocket' },
  { value: 'grpc', label: 'gRPC' },
  { value: 'xhttp', label: 'XHTTP' },
  { value: 'httpupgrade', label: 'HTTPUpgrade' },
]
const securityOptions = [
  { value: 'reality', label: 'REALITY' },
  { value: 'tls', label: 'TLS' },
  { value: 'none', label: 'None' },
]
const ssMethodOptions = [
  { value: '2022-blake3-aes-128-gcm', label: '2022-blake3-aes-128-gcm' },
  { value: '2022-blake3-aes-256-gcm', label: '2022-blake3-aes-256-gcm' },
  { value: 'aes-128-gcm', label: 'aes-128-gcm' },
  { value: 'aes-256-gcm', label: 'aes-256-gcm' },
  { value: 'chacha20-ietf-poly1305', label: 'chacha20-ietf-poly1305' },
]
const domainStrategyOptions = [
  { value: 'IPIfNonMatch', label: 'IPIfNonMatch' },
  { value: 'AsIs', label: 'AsIs' },
  { value: 'IPOnDemand', label: 'IPOnDemand' },
]

function splitList(v: unknown): string[] {
  if (Array.isArray(v)) return v.map(String)
  if (typeof v === 'string' && v) return v.split(',').map((s) => s.trim()).filter(Boolean)
  return []
}
function joinList(v: string): string[] {
  return v.split(',').map((s) => s.trim()).filter(Boolean)
}

function asRecord(v: unknown): Record<string, unknown> {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {}
}

function inboundToRow(raw: Record<string, unknown>): InboundRow {
  const stream = asRecord(raw.streamSettings)
  const reality = asRecord(stream.realitySettings)
  const tls = asRecord(stream.tlsSettings)
  const ws = asRecord(stream.wsSettings)
  const known = ['tag', 'protocol', 'listen', 'port', 'settings', 'streamSettings', 'sniffing', 'network', 'security', 'server_names', 'public_key', 'short_ids']
  const extra: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(raw)) if (!known.includes(k)) extra[k] = v
  if (raw.sniffing) extra.sniffing = raw.sniffing
  return {
    tag: String(raw.tag || ''),
    protocol: String(raw.protocol || 'vless'),
    listen: String(raw.listen || '0.0.0.0'),
    port: Number(raw.port || 443),
    network: String(stream.network || raw.network || 'tcp'),
    security: String(stream.security || raw.security || 'none'),
    serverNames: (splitList(reality.serverNames).length ? splitList(reality.serverNames) : splitList(raw.server_names)).join(','),
    privateKey: String(reality.privateKey || ''),
    publicKey: String(reality.publicKey || raw.public_key || ''),
    shortIds: (splitList(reality.shortIds).length ? splitList(reality.shortIds) : splitList(raw.short_ids)).join(','),
    tlsServerName: String(tls.serverName || ''),
    wsPath: String(ws.path || ''),
    wsHost: String(ws.host || ''),
    extra,
  }
}

function rowToInbound(row: InboundRow): Record<string, unknown> {
  const stream: Record<string, unknown> = { network: row.network, security: row.security }
  if (row.security === 'reality') {
    const names = joinList(row.serverNames)
    stream.realitySettings = {
      show: false,
      dest: names[0] ? `${names[0]}:443` : '',
      xver: 0,
      serverNames: names,
      privateKey: row.privateKey,
      shortIds: joinList(row.shortIds),
    }
  } else if (row.security === 'tls') {
    stream.tlsSettings = { serverName: row.tlsServerName }
  }
  if (row.network === 'ws') {
    stream.wsSettings = { path: row.wsPath || '/', ...(row.wsHost ? { host: row.wsHost } : {}) }
  }
  const settings = (row.extra.settings as Record<string, unknown>) || {}
  return {
    ...row.extra,
    tag: row.tag.trim(),
    protocol: row.protocol,
    listen: row.listen.trim() || '0.0.0.0',
    port: Number(row.port || 443),
    settings: { decryption: 'none', ...settings },
    streamSettings: stream,
    // 镜像字段：供 Noder 投影 Endpoint 时读取（agent 侧忽略多余字段）
    network: row.network,
    security: row.security,
    server_names: joinList(row.serverNames),
    public_key: row.publicKey,
    short_ids: joinList(row.shortIds),
  }
}

function outboundToRow(raw: Record<string, unknown>): OutboundRow {
  const known = ['tag', 'protocol', 'settings', 'streamSettings']
  const extra: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(raw)) if (!known.includes(k)) extra[k] = v
  const settings = asRecord(raw.settings)
  let address = ''
  let port = 0
  let credential = ''
  let method = 'aes-128-gcm'
  const pickServer = (arr: unknown[]) => {
    const s = asRecord(arr?.[0])
    address = String(s.address || '')
    port = Number(s.port || 0)
    return s
  }
  if (Array.isArray(settings.servers) && settings.servers.length) {
    const s = pickServer(settings.servers)
    credential = String(s.password || '')
    if (s.method) method = String(s.method)
  } else if (Array.isArray(settings.vnext) && settings.vnext.length) {
    const s = pickServer(settings.vnext)
    const u = Array.isArray(s.users) ? asRecord(s.users[0]) : {}
    credential = String(u.id || '')
  }
  return {
    tag: String(raw.tag || ''),
    protocol: String(raw.protocol || 'freedom'),
    address,
    port,
    credential,
    method,
    extra: { ...extra, streamSettings: raw.streamSettings },
  }
}

function rowToOutbound(row: OutboundRow): Record<string, unknown> {
  let settings: Record<string, unknown> = {}
  const addr = row.address.trim()
  switch (row.protocol) {
    case 'freedom':
    case 'blackhole':
      settings = {}
      break
    case 'vless':
      settings = { vnext: [{ address: addr, port: Number(row.port || 443), users: [{ id: row.credential.trim(), encryption: 'none', flow: '' }] }] }
      break
    case 'vmess':
      settings = { vnext: [{ address: addr, port: Number(row.port || 443), users: [{ id: row.credential.trim(), security: 'auto' }] }] }
      break
    case 'trojan':
      settings = { servers: [{ address: addr, port: Number(row.port || 443), password: row.credential }] }
      break
    case 'shadowsocks':
      settings = { servers: [{ address: addr, port: Number(row.port || 443), method: row.method, password: row.credential }] }
      break
    case 'socks':
      settings = { servers: [{ address: addr, port: Number(row.port || 1080) }] }
      break
    case 'http':
      settings = { servers: [{ address: addr, port: Number(row.port || 8080) }] }
      break
  }
  const out: Record<string, unknown> = {
    tag: row.tag.trim(),
    protocol: row.protocol,
    settings,
  }
  if (row.extra.streamSettings) out.streamSettings = row.extra.streamSettings
  for (const [k, v] of Object.entries(row.extra)) {
    if (k !== 'streamSettings') out[k] = v
  }
  return out
}

function loadTopology(rawText?: string) {
  parseWarning.value = ''
  let topo: Record<string, unknown> = {}
  if (rawText && rawText.trim() && rawText.trim() !== '{}') {
    try {
      topo = asRecord(JSON.parse(rawText))
    } catch {
      parseWarning.value = '已存拓扑配置不是合法 JSON，编辑器按空配置展示；保存将覆盖存储值。'
      topo = {}
    }
  }
  inbounds.value = (Array.isArray(topo.inbounds) ? topo.inbounds : []).map((r) => inboundToRow(asRecord(r)))
  outbounds.value = (Array.isArray(topo.outbounds) ? topo.outbounds : []).map((r) => outboundToRow(asRecord(r)))
  const routing = asRecord(topo.routing)
  domainStrategy.value = String(routing.domainStrategy || routing.domain_strategy || 'IPIfNonMatch')
  routingRules.value = (Array.isArray(routing.rules) ? routing.rules : []).map((rule) => {
    const { inboundTag, user, outboundTag, ...rest } = asRecord(rule)
    return {
      inboundTag: splitList(inboundTag).join(','),
      user: splitList(user).join(','),
      outboundTag: String(outboundTag || ''),
      extra: rest,
    }
  })
  dnsText.value = topo.dns ? JSON.stringify(topo.dns, null, 2) : ''
  policyText.value = topo.policy ? JSON.stringify(topo.policy, null, 2) : ''
  logText.value = topo.log ? JSON.stringify(topo.log, null, 2) : ''
}

function parseOptionalJson(text: string, label: string): Record<string, unknown> | null {
  const t = text.trim()
  if (!t) return null
  const v = JSON.parse(t)
  if (!v || typeof v !== 'object' || Array.isArray(v)) throw new Error(`${label} 必须是 JSON 对象`)
  return v as Record<string, unknown>
}

function buildTopology(): Record<string, unknown> {
  const rules = routingRules.value
    .filter((r) => r.outboundTag.trim())
    .map((r) => {
      const rule: Record<string, unknown> = { ...r.extra, type: (r.extra.type as string) || 'field' }
      const it = joinList(r.inboundTag)
      if (it.length) rule.inboundTag = it
      const u = joinList(r.user)
      if (u.length) rule.user = u
      rule.outboundTag = r.outboundTag.trim()
      return rule
    })
  const topo: Record<string, unknown> = {
    inbounds: inbounds.value.map(rowToInbound),
    outbounds: outbounds.value.map(rowToOutbound),
    routing: { domainStrategy: domainStrategy.value, rules },
  }
  const dns = parseOptionalJson(dnsText.value, 'DNS')
  if (dns) topo.dns = dns
  const policy = parseOptionalJson(policyText.value, 'Policy')
  if (policy) topo.policy = policy
  const log = parseOptionalJson(logText.value, 'Log')
  if (log) topo.log = log
  return topo
}

const systemStats = computed<Record<string, unknown> | null>(() => {
  const raw = agent.value?.system_stats
  if (!raw) return null
  try {
    const v = JSON.parse(raw)
    return v && typeof v === 'object' ? v : null
  } catch { return null }
})

function formatTime(v?: string | null) {
  if (!v) return '-'
  try { return new Date(v).toLocaleString() } catch { return v }
}

async function loadAgent(silent = false) {
  try {
    const a = await api.agents.get(agentId)
    const first = !agent.value
    agent.value = a
    if (first) loadTopology(a.topology_config)
  } catch (e) {
    toast?.((e as Error).message, 'error')
    if (!silent) router.push('/agents')
  } finally {
    loading.value = false
  }
}

async function loadCommands() {
  try {
    commands.value = await api.agents.listCommands(agentId)
  } catch { /* 状态区已报错时不重复打扰 */ }
}

async function saveTopology() {
  let topo: Record<string, unknown>
  try {
    topo = buildTopology()
  } catch (e) {
    toast?.((e as Error).message, 'error')
    return
  }
  saving.value = true
  try {
    const res = await api.agents.updateTopology(agentId, topo)
    toast?.(`拓扑已下发（修订 ${res.config_revision}），等待 Agent 生效`, 'info')
    await loadAgent(true)
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    saving.value = false
  }
}

async function queueAction(action: string, label: string) {
  queueing.value = action
  try {
    await api.agents.queueXrayAction(agentId, action)
    toast?.(`${label}指令已排队，Agent 下次心跳执行`, 'info')
    await loadCommands()
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    queueing.value = ''
  }
}

async function genKeypair(row: InboundRow) {
  try {
    const kp = await api.agents.realityKeypair()
    row.privateKey = kp.private_key
    row.publicKey = kp.public_key
    row.shortIds = (kp.short_ids || []).join(',')
    toast?.('已生成 REALITY 密钥对', 'info')
  } catch (e) {
    toast?.((e as Error).message, 'error')
  }
}

async function bindInbound(row: InboundRow) {
  try {
    const res = await api.agents.bindInbound(agentId, row.tag.trim(), { public_key: row.publicKey.trim() || undefined })
    toast?.(`已绑定端点 #${res.endpoint_id}`, 'info')
    await loadAgent(true)
  } catch (e) {
    toast?.((e as Error).message, 'error')
  }
}

function addInbound() {
  inbounds.value.push({
    tag: '', protocol: 'vless', listen: '0.0.0.0', port: 443, network: 'tcp', security: 'reality',
    serverNames: '', privateKey: '', publicKey: '', shortIds: '', tlsServerName: '', wsPath: '', wsHost: '', extra: {},
  })
}
function addOutbound() {
  outbounds.value.push({ tag: '', protocol: 'vless', address: '', port: 443, credential: '', method: 'aes-128-gcm', extra: {} })
}
function addRule() {
  routingRules.value.push({ inboundTag: '', user: '', outboundTag: '', extra: {} })
}

const hasPendingCommand = computed(() => commands.value.some((c) => c.status === 'pending'))
let timer: ReturnType<typeof setInterval> | undefined

onMounted(async () => {
  await Promise.all([loadAgent(), loadCommands()])
  timer = setInterval(async () => {
    if (saving.value) return
    await Promise.all([loadAgent(true), loadCommands()])
  }, 8000)
})
onBeforeUnmount(() => { if (timer) clearInterval(timer) })
</script>

<template>
  <section class="tab-content block">
    <div class="section-header">
      <div class="flex min-w-0 max-w-full flex-1 flex-col gap-1 sm:flex-row sm:items-center sm:gap-3">
        <div class="flex min-w-0 items-center gap-3">
          <button class="btn btn-secondary btn-sm shrink-0 whitespace-nowrap" @click="router.push('/agents')">返回 Agent 列表</button>
          <div class="section-title min-w-0 truncate">{{ agent?.name || agentId }}</div>
        </div>
        <code class="min-w-0 truncate text-[0.72rem] text-muted">{{ agentId }}</code>
      </div>
      <button class="btn btn-secondary btn-sm" @click="router.push(`/nodes`)">端点管理</button>
    </div>

    <LoadingSpinner v-if="loading && !agent" text="加载中..." />
    <template v-else-if="agent">
      <!-- 状态 -->
      <div class="table-container mb-5">
        <div class="p-4 grid gap-3 sm:grid-cols-2 lg:grid-cols-4 text-sm">
          <div>
            <div class="text-muted text-xs mb-1">连接 / Xray 状态</div>
            <span v-if="agent.state === 'online'" class="text-[var(--accent-emerald)] font-semibold">在线</span>
            <span v-else-if="agent.state === 'xray_offline'" class="text-[var(--accent-amber)] font-semibold">Xray 离线</span>
            <span v-else class="text-muted font-semibold">{{ agent.state || agent.status }}</span>
            <div class="text-muted text-xs mt-1">Xray 版本：{{ agent.xray_version || '-' }} · 公网 IP：{{ agent.public_ip || '-' }}</div>
            <div class="text-muted text-xs">最后心跳：{{ formatTime(agent.last_heartbeat_at) }}</div>
          </div>
          <div>
            <div class="text-muted text-xs mb-1">配置生效状态</div>
            <span v-if="agent.config_status === 'synced'" class="text-[var(--accent-emerald)] font-semibold">已生效</span>
            <span v-else-if="agent.config_status === 'error'" class="text-red-400 font-semibold">生效失败</span>
            <span v-else class="text-[var(--accent-amber)] font-semibold">待 Agent 拉取生效</span>
            <div class="text-muted text-xs mt-1">期望修订：<code>{{ agent.config_revision || '0' }}</code></div>
            <div class="text-muted text-xs">已生效修订：<code>{{ agent.applied_config_revision || '0' }}</code></div>
            <div v-if="agent.last_config_error" class="text-red-400 text-xs mt-1 break-all">{{ agent.last_config_error }}</div>
          </div>
          <div>
            <div class="text-muted text-xs mb-1">系统统计</div>
            <template v-if="systemStats">
              <div v-for="(v, k) in systemStats" :key="k" class="text-xs text-muted">
                {{ k }}：<span class="text-main">{{ v }}</span>
              </div>
            </template>
            <div v-else class="text-muted text-xs">暂无上报</div>
          </div>
          <div>
            <div class="text-muted text-xs mb-1">Xray 运维指令</div>
            <div class="flex flex-wrap gap-1.5">
              <button class="btn btn-primary btn-sm" :disabled="queueing === 'restart_xray'" @click="queueAction('restart_xray', '重启')">重启</button>
              <button class="btn btn-secondary btn-sm" :disabled="queueing === 'start_xray'" @click="queueAction('start_xray', '启动')">启动</button>
              <button class="btn btn-secondary btn-sm" :disabled="queueing === 'stop_xray'" @click="queueAction('stop_xray', '停止')">停止</button>
              <button class="btn btn-secondary btn-sm" :disabled="queueing === 'upgrade_xray'" @click="queueAction('upgrade_xray', '升级')">升级内核</button>
              <button class="btn btn-secondary btn-sm" :disabled="queueing === 'fetch_logs'" @click="queueAction('fetch_logs', '拉取日志')">拉取日志</button>
            </div>
            <div class="text-muted text-xs mt-2">指令经 Agent 下次心跳（约 15s）执行，结果见下方列表<span v-if="hasPendingCommand"> · 有待执行指令</span>。</div>
          </div>
        </div>
      </div>

      <!-- 指令结果 -->
      <div class="table-container mb-5">
        <div class="p-4">
          <div class="font-semibold text-sm mb-2">运维指令记录</div>
          <div v-if="!commands.length" class="text-muted text-sm">暂无指令记录</div>
          <div v-else class="flex flex-col gap-1.5 max-h-[240px] overflow-auto">
            <div v-for="c in commands" :key="c.id" class="flex items-start gap-2 text-xs border-b border-glass pb-1.5">
              <span class="text-muted whitespace-nowrap">{{ formatTime(c.created_at) }}</span>
              <code class="whitespace-nowrap">{{ c.action }}</code>
              <span v-if="c.status === 'succeeded'" class="text-[var(--accent-emerald)] whitespace-nowrap">成功</span>
              <span v-else-if="c.status === 'failed'" class="text-red-400 whitespace-nowrap">失败</span>
              <span v-else class="text-[var(--accent-amber)] whitespace-nowrap">待执行</span>
              <span class="text-muted break-all" :title="(c.output || c.error || '')">{{ c.error || c.output || '-' }}</span>
            </div>
          </div>
        </div>
      </div>

      <div v-if="parseWarning" class="mb-4 p-3 rounded-lg border border-amber-500/40 bg-amber-500/10 text-amber-400 text-sm">{{ parseWarning }}</div>

      <!-- 入站 -->
      <div class="table-container mb-5">
        <div class="p-4">
          <div class="flex items-center justify-between mb-3">
            <div class="font-semibold text-sm">入站（Inbound）</div>
            <button class="btn btn-secondary btn-sm" @click="addInbound">+ 添加入站</button>
          </div>
          <div v-if="!inbounds.length" class="text-muted text-sm mb-2">尚未配置入站</div>
          <div v-for="(row, idx) in inbounds" :key="idx" class="border border-glass rounded-lg p-3 mb-3">
            <div class="grid gap-2 sm:grid-cols-2 lg:grid-cols-4">
              <label class="flex flex-col gap-1 text-xs text-muted">标签 Tag
                <input v-model="row.tag" class="form-control" placeholder="vless-reality-443" autocomplete="off" />
              </label>
              <label class="flex flex-col gap-1 text-xs text-muted">协议
                <AppSelect v-model="row.protocol" :options="inboundProtocolOptions" />
              </label>
              <label class="flex flex-col gap-1 text-xs text-muted">监听地址
                <input v-model="row.listen" class="form-control" placeholder="0.0.0.0" autocomplete="off" />
              </label>
              <label class="flex flex-col gap-1 text-xs text-muted">端口
                <input v-model.number="row.port" type="number" min="1" max="65535" class="form-control" />
              </label>
              <label class="flex flex-col gap-1 text-xs text-muted">网络传输
                <AppSelect v-model="row.network" :options="networkOptions" />
              </label>
              <label class="flex flex-col gap-1 text-xs text-muted">安全层
                <AppSelect v-model="row.security" :options="securityOptions" />
              </label>
              <template v-if="row.security === 'reality'">
                <label class="flex flex-col gap-1 text-xs text-muted">REALITY SNI（逗号分隔）
                  <input v-model="row.serverNames" class="form-control" placeholder="www.microsoft.com" autocomplete="off" />
                </label>
                <label class="flex flex-col gap-1 text-xs text-muted">Short ID（逗号分隔）
                  <input v-model="row.shortIds" class="form-control" autocomplete="off" />
                </label>
                <label class="flex flex-col gap-1 text-xs text-muted">私钥 PrivateKey
                  <input v-model="row.privateKey" class="form-control font-mono text-xs" autocomplete="off" />
                </label>
                <label class="flex flex-col gap-1 text-xs text-muted">公钥 PublicKey
                  <input v-model="row.publicKey" class="form-control font-mono text-xs" autocomplete="off" />
                </label>
              </template>
              <label v-if="row.security === 'tls'" class="flex flex-col gap-1 text-xs text-muted">TLS ServerName
                <input v-model="row.tlsServerName" class="form-control" autocomplete="off" />
              </label>
              <template v-if="row.network === 'ws'">
                <label class="flex flex-col gap-1 text-xs text-muted">WS Path
                  <input v-model="row.wsPath" class="form-control" placeholder="/" autocomplete="off" />
                </label>
                <label class="flex flex-col gap-1 text-xs text-muted">WS Host
                  <input v-model="row.wsHost" class="form-control" autocomplete="off" />
                </label>
              </template>
            </div>
            <div class="flex flex-wrap gap-1.5 mt-3">
              <button v-if="row.security === 'reality'" class="btn btn-secondary btn-sm" @click="genKeypair(row)">生成 REALITY 密钥</button>
              <button class="btn btn-secondary btn-sm" :disabled="!row.tag.trim()" @click="bindInbound(row)">绑定为端点</button>
              <button class="btn btn-danger btn-sm ml-auto" @click="inbounds.splice(idx, 1)">删除入站</button>
            </div>
          </div>
        </div>
      </div>

      <!-- 出站 -->
      <div class="table-container mb-5">
        <div class="p-4">
          <div class="flex items-center justify-between mb-3">
            <div class="font-semibold text-sm">出站（Outbound）</div>
            <button class="btn btn-secondary btn-sm" @click="addOutbound">+ 添加出站</button>
          </div>
          <div v-if="!outbounds.length" class="text-muted text-sm mb-2">未配置出站，Agent 将使用内置直连出站</div>
          <div v-for="(row, idx) in outbounds" :key="idx" class="border border-glass rounded-lg p-3 mb-3">
            <div class="grid gap-2 sm:grid-cols-2 lg:grid-cols-5">
              <label class="flex flex-col gap-1 text-xs text-muted">标签 Tag
                <input v-model="row.tag" class="form-control" placeholder="exit-us-la-01" autocomplete="off" />
              </label>
              <label class="flex flex-col gap-1 text-xs text-muted">协议
                <AppSelect v-model="row.protocol" :options="outboundProtocolOptions" />
              </label>
              <template v-if="!['freedom', 'blackhole'].includes(row.protocol)">
                <label class="flex flex-col gap-1 text-xs text-muted">地址
                  <input v-model="row.address" class="form-control" autocomplete="off" />
                </label>
                <label class="flex flex-col gap-1 text-xs text-muted">端口
                  <input v-model.number="row.port" type="number" min="1" max="65535" class="form-control" />
                </label>
                <label v-if="['vless', 'vmess'].includes(row.protocol)" class="flex flex-col gap-1 text-xs text-muted">UUID
                  <input v-model="row.credential" class="form-control font-mono text-xs" autocomplete="off" />
                </label>
                <label v-if="row.protocol === 'trojan'" class="flex flex-col gap-1 text-xs text-muted">密码
                  <input v-model="row.credential" class="form-control" autocomplete="off" />
                </label>
                <template v-if="row.protocol === 'shadowsocks'">
                  <label class="flex flex-col gap-1 text-xs text-muted">加密方法
                    <AppSelect v-model="row.method" :options="ssMethodOptions" />
                  </label>
                  <label class="flex flex-col gap-1 text-xs text-muted">密码
                    <input v-model="row.credential" class="form-control" autocomplete="off" />
                  </label>
                </template>
              </template>
            </div>
            <div class="flex mt-3">
              <button class="btn btn-danger btn-sm ml-auto" @click="outbounds.splice(idx, 1)">删除出站</button>
            </div>
          </div>
        </div>
      </div>

      <!-- 路由 -->
      <div class="table-container mb-5">
        <div class="p-4">
          <div class="flex items-center justify-between mb-3">
            <div class="font-semibold text-sm">路由规则</div>
            <button class="btn btn-secondary btn-sm" @click="addRule">+ 添加规则</button>
          </div>
          <label class="flex flex-col gap-1 text-xs text-muted mb-3 max-w-[260px]">域名策略
            <AppSelect v-model="domainStrategy" :options="domainStrategyOptions" />
          </label>
          <div v-if="!routingRules.length" class="text-muted text-sm mb-2">暂无路由规则（全部流量走默认出站）</div>
          <div v-for="(row, idx) in routingRules" :key="idx" class="grid gap-2 sm:grid-cols-[1fr_1fr_1fr_auto] items-end mb-2">
            <label class="flex flex-col gap-1 text-xs text-muted">入站标签（逗号分隔，空=全部）
              <input v-model="row.inboundTag" class="form-control" autocomplete="off" />
            </label>
            <label class="flex flex-col gap-1 text-xs text-muted">用户匹配（如 regexp:@出口$）
              <input v-model="row.user" class="form-control font-mono text-xs" autocomplete="off" />
            </label>
            <label class="flex flex-col gap-1 text-xs text-muted">去向出站标签
              <input v-model="row.outboundTag" class="form-control" autocomplete="off" />
            </label>
            <button class="btn btn-danger btn-sm" @click="routingRules.splice(idx, 1)">删除</button>
          </div>
          <div class="grid gap-3 mt-4 lg:grid-cols-3">
            <label class="flex flex-col gap-1 text-xs text-muted">DNS（JSON，可空）
              <textarea v-model="dnsText" class="form-control font-mono text-xs" rows="4" placeholder='{"servers":[]}' />
            </label>
            <label class="flex flex-col gap-1 text-xs text-muted">Policy（JSON，可空）
              <textarea v-model="policyText" class="form-control font-mono text-xs" rows="4" />
            </label>
            <label class="flex flex-col gap-1 text-xs text-muted">Log（JSON，可空）
              <textarea v-model="logText" class="form-control font-mono text-xs" rows="4" />
            </label>
          </div>
        </div>
      </div>

      <div class="flex items-center gap-3 mb-8">
        <button class="btn btn-primary" :disabled="saving" @click="saveTopology">{{ saving ? '下发中...' : '保存并下发到 Agent' }}</button>
        <span class="text-muted text-xs">保存后 Agent 在下次拉取时应用；生效状态见上方状态卡，失败原因会显示在那里。</span>
      </div>
    </template>
  </section>
</template>
