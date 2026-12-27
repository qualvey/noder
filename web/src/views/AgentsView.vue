<script setup lang="ts">
import { inject, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { Agent, AgentBinding, AgentDeploymentView, Node } from '../types'
import LoadingSpinner from '../components/LoadingSpinner.vue'
import EmptyState from '../components/EmptyState.vue'
import { useRouter } from 'vue-router'
import { useFuzzySearch } from '../composables'
import { copyText } from '../utils'
import { ToastKey, PopoverKey } from '../injectionKeys'

const { t } = useI18n()
const toast = inject(ToastKey)
const popover = inject(PopoverKey)
const router = useRouter()

const agents = ref<Agent[]>([])
const nodes = ref<Node[]>([])
const loading = ref(true)
const creating = ref(false)
const editingAgent = ref<Agent | null>(null)
const showModal = ref(false)
const form = ref({ id: '', name: '' })
const tokenModal = ref<{ token: string; id: string } | null>(null)

// bindings
const bindingAgent = ref<Agent | null>(null)
const bindings = ref<AgentBinding[]>([])
const bindingLoading = ref(false)
const showBindingModal = ref(false)
const selectedNodes = ref<Set<number>>(new Set())
const bindingClaims = ref<{ endpoint_id: number; verification_status: string; claim_token?: string; claim_token_expires_at?: string }[]>([])
const bindingSaving = ref(false)

// deployments
const deploymentAgent = ref<Agent | null>(null)
const deployments = ref<AgentDeploymentView[]>([])
const deploymentLoading = ref(false)
const showDeploymentModal = ref(false)
const installAgent = ref<Agent | null>(null)
const showInstallModal = ref(false)
const installing = ref(false)
const installTTL = ref(900)
const installSelectedNodes = ref<Set<number>>(new Set())
const installResult = ref<{ bootstrap_id: string; expires_at: string; command: string; command_url: string; script_url: string } | null>(null)

const { searchQuery, filteredItems: filteredAgents, clear: clearSearch } = useFuzzySearch(agents, (a) => [
  a.id, a.name, a.status, a.state ?? '', a.xray_status ?? '',
  a.is_online ? 'online' : 'offline', String(a.binding_count),
])

function displayState(a: Agent): string {
  if (a.status === 'disabled') return 'disabled'
  if (a.state) return a.state
  return a.is_online ? 'online' : 'offline'
}

function stateTitle(a: Agent): string {
  const hb = formatTime(a.last_heartbeat_at)
  const xu = formatTime(a.xray_updated_at ?? null)
  return `heartbeat: ${hb} / xray: ${xu}`
}

function formatTime(v?: string | null) {
  if (!v) return '-'
  try { return new Date(v).toLocaleString() } catch { return v }
}

async function fetchAgents(silent = false) {
  if (!silent && !agents.value.length) loading.value = true
  try {
    const data = await api.agents.list()
    agents.value = (data as unknown as { items: Agent[] }).items ?? (data as unknown as Agent[]) ?? []
    if (!Array.isArray(agents.value)) agents.value = []
  } catch (e) { toast?.((e as Error).message, 'error') } finally { loading.value = false }
}
async function fetchNodes() {
  try {
    nodes.value = await api.nodes.list()
  } catch {
    // 节点列表用于绑定弹窗展示，失败时允许为空，不阻断 Agent 列表
  }
}

function openCreate() {
  editingAgent.value = null
  form.value = { id: '', name: '' }
  showModal.value = true
}
function openEdit(a: Agent) {
  editingAgent.value = a
  form.value = { id: a.id, name: a.name }
  showModal.value = true
}

interface AgentCreateResponse {
  id?: string
  control_token?: string
  data?: {
    id?: string
    control_token?: string
  }
}

async function submitModal() {
  const name = form.value.name.trim()
  if (!name) { toast?.(t('agents.nameRequired'), 'error'); return }
  creating.value = true
  try {
    if (editingAgent.value) {
      await api.agents.update(editingAgent.value.id, { name })
      toast?.(t('agents.updated'), 'info')
    } else {
      const payload: { id?: string; name: string } = { name }
      if (form.value.id.trim()) payload.id = form.value.id.trim()
      const res = (await api.agents.create(payload)) as AgentCreateResponse
      const token = res.control_token ?? res.data?.control_token
      if (token) tokenModal.value = { token, id: res.id ?? res.data?.id ?? payload.id ?? '' }
      toast?.(t('agents.created'), 'info')
    }
    showModal.value = false
    await fetchAgents(true)
  } catch (e) { toast?.((e as Error).message, 'error') } finally { creating.value = false }
}

async function toggleStatus(a: Agent) {
  const next = a.status === 'disabled' ? 'offline' : 'disabled'
  try {
    await api.agents.update(a.id, { status: next })
    toast?.(next === 'disabled' ? t('agents.disabled') : t('agents.enabled'), 'info')
    await fetchAgents(true)
  } catch (e) { toast?.((e as Error).message, 'error') }
}

async function rotateToken(a: Agent, el: Element) {
  popover?.show(el, t('agents.rotateConfirm'), async () => {
    try {
      const res = (await api.agents.rotateToken(a.id)) as AgentCreateResponse
      const token = res.control_token ?? res.data?.control_token
      tokenModal.value = { token: token ?? '', id: a.id }
      toast?.(t('agents.tokenRotated'), 'info')
      await fetchAgents(true)
    } catch (e) { toast?.((e as Error).message, 'error') }
  })
}

async function removeAgent(a: Agent, el: Element) {
  const hasBinding = a.binding_count > 0
  const title = hasBinding
    ? t('agents.deleteWithBindings', { count: a.binding_count })
    : t('agents.deleteConfirm')
  popover?.show(el, title, async () => {
    try {
      await api.agents.remove(a.id, hasBinding)
      toast?.(t('agents.deleted'), 'info')
      await fetchAgents(true)
    } catch (e) { toast?.((e as Error).message, 'error') }
  })
}

function bindingForEndpoint(endpointId: number): AgentBinding | undefined {
  return bindings.value.find(b => b.endpoint_id === endpointId)
}
function verificationBadgeForBinding(b?: AgentBinding): string {
  if (!b || !b.verification_status) return 'verified'
  return b.verification_status
}
function verificationBadgeClassForBinding(s: string): string {
  if (s === 'pending' || s === 'verifying' || s === 'legacy') return 'border-amber-500/40 text-amber-400 bg-amber-500/10'
  if (s === 'rejected' || s === 'expired') return 'border-red-500/40 text-red-400 bg-red-500/10'
  return 'border-emerald-500/30 text-emerald-400 bg-emerald-500/10'
}

async function openBindings(a: Agent) {
  bindingAgent.value = a
  showBindingModal.value = true
  bindingLoading.value = true
  bindingClaims.value = []
  try {
    bindings.value = await api.agents.listBindings(a.id)
    selectedNodes.value = new Set(bindings.value.map(b => b.endpoint_id))
  } catch (e) { toast?.((e as Error).message, 'error'); bindings.value = [] } finally { bindingLoading.value = false }
}

function toggleNodeSelect(id: number) {
  const s = new Set(selectedNodes.value)
  if (s.has(id)) s.delete(id)
  else s.add(id)
  selectedNodes.value = s
}

async function saveBindings() {
  if (!bindingAgent.value) return
  bindingSaving.value = true
  const current = new Set(bindings.value.map(b => b.endpoint_id))
  const desired = selectedNodes.value
  const toAdd: number[] = []
  const toRemove: number[] = []
  for (const id of desired) if (!current.has(id)) toAdd.push(id)
  for (const id of current) if (!desired.has(id)) toRemove.push(id)
  try {
    if (toAdd.length) {
      const res = await api.agents.addBindingsWithClaims(bindingAgent.value.id, { endpoint_ids: toAdd })
      const claims = (res as unknown as { claims?: typeof bindingClaims.value }).claims ?? []
      bindingClaims.value = claims.filter(c => c.claim_token)
      if (bindingClaims.value.length) {
        toast?.(`已生成 ${bindingClaims.value.length} 个 claim_token，请复制并等待 Agent 验证`, 'info')
      }
    }
    for (const eid of toRemove) await api.agents.removeBinding(bindingAgent.value.id, eid)
    if (!bindingClaims.value.length) {
      toast?.(t('agents.bindingsUpdated'), 'info')
      showBindingModal.value = false
    } else {
      // refresh bindings list to show pending status
      bindings.value = await api.agents.listBindings(bindingAgent.value.id)
    }
    await fetchAgents(true)
  } catch (e) { toast?.((e as Error).message, 'error') } finally { bindingSaving.value = false }
}

async function reverifyBinding(endpointId: number) {
  if (!bindingAgent.value) return
  try {
    const res = await api.agents.verifyBinding(bindingAgent.value.id, endpointId)
    const token = (res as unknown as { claim_token?: string }).claim_token ?? (res as unknown as { data?: { claim_token?: string } }).data?.claim_token
    if (token) {
      bindingClaims.value = [{ endpoint_id: endpointId, verification_status: 'verifying', claim_token: token }]
      toast?.('已重新签发 claim_token，等待 Agent 验证', 'info')
    }
    bindings.value = await api.agents.listBindings(bindingAgent.value.id)
  } catch (e) { toast?.((e as Error).message, 'error') }
}

async function openDeployments(a: Agent) {
  deploymentAgent.value = a
  showDeploymentModal.value = true
  deploymentLoading.value = true
  try {
    deployments.value = await api.agents.deployments(a.id)
  } catch (e) {
    toast?.((e as Error).message, 'error')
    deployments.value = []
  } finally {
    deploymentLoading.value = false
  }
}

async function openInstall(a: Agent) {
  installAgent.value = a
  installResult.value = null
  installSelectedNodes.value = new Set()
  showInstallModal.value = true
  try {
    const current = await api.agents.listBindings(a.id)
    installSelectedNodes.value = new Set(current.map(b => b.endpoint_id))
  } catch (e) {
    toast?.((e as Error).message, 'error')
  }
}

function toggleInstallNode(id: number) {
  const selected = new Set(installSelectedNodes.value)
  if (selected.has(id)) selected.delete(id)
  else selected.add(id)
  installSelectedNodes.value = selected
}

async function generateInstallToken() {
  if (!installAgent.value) return
  installing.value = true
  try {
    const endpoints = nodes.value
      .filter(n => installSelectedNodes.value.has(n.id))
      .map(n => ({ endpoint_id: n.id, inbound_tag: n.inbound_tag || n.tag }))
    const result = await api.agents.createInstallToken(installAgent.value.id, {
      ttl_seconds: installTTL.value,
      endpoints,
      mode: 'systemd',
      release_channel: 'stable',
    })
    if (!result.bootstrap_id || !result.command || !result.command_url || !result.expires_at) {
      throw new Error('安装接口返回数据不完整')
    }
    installResult.value = {
      bootstrap_id: result.bootstrap_id,
      expires_at: result.expires_at,
      command: result.command,
      command_url: result.command_url,
      script_url: result.script_url || '',
    }
    toast?.(t('agents.installGenerated'), 'info')
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    installing.value = false
  }
}

async function copyToken(token: string) {
  const ok = await copyText(token)
  toast?.(ok ? t('agents.copied') : t('agents.copyFailed'), ok ? 'info' : 'error')
}

onMounted(async () => { await Promise.all([fetchAgents(), fetchNodes()]) })
</script>

<template>
  <section class="tab-content block">
    <div class="section-header">
      <div class="section-title">{{ t('agents.title') }}</div>
      <div class="flex gap-2.5 items-center flex-wrap">
        <div class="flex gap-2 items-center flex-wrap">
          <input v-model="searchQuery" :placeholder="t('agents.searchPlaceholder')" class="form-control w-[220px]" />
          <button v-if="searchQuery" class="btn btn-secondary btn-sm" @click="clearSearch">{{ t('agents.clear') }}</button>
        </div>
        <button class="btn btn-primary" @click="openCreate">{{ t('agents.add') }}</button>
      </div>
    </div>

    <LoadingSpinner v-if="loading && !agents.length" :text="t('agents.loading')" />
    <EmptyState v-else-if="!agents.length" icon="search" :title="t('agents.empty')" />
    <EmptyState v-else-if="!filteredAgents.length" icon="search" :title="t('agents.noMatch')" :action-label="t('agents.clearSearch')" @action="clearSearch" />

    <template v-else>
    <div class="table-container max-md:hidden">
      <table class="data-table">
        <thead>
          <tr>
            <th class="min-w-40">{{ t('agents.colId') }}</th>
            <th class="whitespace-nowrap">{{ t('agents.colName') }}</th>
            <th class="min-w-[100px] whitespace-nowrap text-center">{{ t('agents.colStatus') }}</th>
            <th class="min-w-[160px] whitespace-nowrap">{{ t('agents.colHeartbeat') }}</th>
            <th class="min-w-[80px] whitespace-nowrap text-center">{{ t('agents.colBindings') }}</th>
            <th class="min-w-[340px] whitespace-nowrap text-center">{{ t('agents.colActions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="a in filteredAgents" :key="a.id">
            <td><code class="text-[0.78rem] block max-w-[160px] truncate" :title="a.id">{{ a.id }}</code></td>
            <td class="font-semibold whitespace-nowrap">{{ a.name }}</td>
            <td class="text-center whitespace-nowrap" :title="stateTitle(a)">
              <span v-if="displayState(a) === 'online'" class="text-[var(--accent-emerald)]">{{ t('agents.online') }}</span>
              <span v-else-if="displayState(a) === 'xray_offline'" class="text-[var(--accent-amber)] font-semibold">{{ t('agents.xrayOffline') }}</span>
              <span v-else-if="displayState(a) === 'disabled'" class="text-muted">{{ t('agents.disabled') }}</span>
              <span v-else class="text-muted">{{ t('agents.offline') }}</span>
              <div v-if="a.config_status" class="text-[0.68rem] mt-0.5" :class="a.config_status === 'synced' ? 'text-muted' : a.config_status === 'error' ? 'text-red-400' : 'text-[var(--accent-amber)]'">{{ a.config_status === 'synced' ? '配置已生效' : a.config_status === 'error' ? '配置生效失败' : '配置待生效' }}</div>
            </td>
            <td class="text-muted text-[0.78rem] whitespace-nowrap">{{ formatTime(a.last_heartbeat_at) }}</td>
            <td class="text-center whitespace-nowrap"><span class="bg-primary/15 text-primary border border-primary/30 px-2 py-0.5 rounded-[10px] text-xs">{{ a.binding_count }}</span></td>
            <td class="text-center">
              <div class="flex gap-1.5 justify-center flex-wrap [&>button]:whitespace-nowrap">
<button class="btn btn-primary btn-sm" @click="router.push(`/agents/${a.id}`)">Xray 控制</button>
                <button class="btn btn-secondary btn-sm" @click="openBindings(a)">{{ t('agents.bind') }}</button>
                <button class="btn btn-secondary btn-sm" @click="openDeployments(a)">{{ t('agents.deployments') }}</button>
                <button class="btn btn-primary btn-sm" @click="openInstall(a)">{{ t('agents.install') }}</button>
                <button class="btn btn-secondary btn-sm" @click="openEdit(a)">{{ t('agents.edit') }}</button>
                <button class="btn btn-secondary btn-sm" @click="rotateToken(a, $event.currentTarget as Element)">{{ t('agents.rotateToken') }}</button>
                <button class="btn btn-secondary btn-sm" @click="toggleStatus(a)">{{ a.status==='disabled'?t('agents.enable'):t('agents.disable') }}</button>
                <button class="btn btn-danger btn-sm" @click="removeAgent(a, $event.currentTarget as Element)">{{ t('agents.delete') }}</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 移动端卡片 (<768px)：与桌面表同一批操作，横向不滚动 -->
    <div class="flex flex-col gap-3 md:hidden">
      <div v-for="a in filteredAgents" :key="'card-' + a.id" class="rounded-2xl border border-glass bg-card p-4 flex flex-col gap-2.5">
        <div class="flex items-start justify-between gap-2">
          <div class="font-semibold text-sm min-w-0 break-words">{{ a.name }}</div>
          <span v-if="displayState(a) === 'online'" class="text-[var(--accent-emerald)] text-sm shrink-0">{{ t('agents.online') }}</span>
          <span v-else-if="displayState(a) === 'xray_offline'" class="text-[var(--accent-amber)] font-semibold text-sm shrink-0">{{ t('agents.xrayOffline') }}</span>
          <span v-else-if="displayState(a) === 'disabled'" class="text-muted text-sm shrink-0">{{ t('agents.disabled') }}</span>
          <span v-else class="text-muted text-sm shrink-0">{{ t('agents.offline') }}</span>
        </div>
        <div v-if="a.config_status" class="text-xs" :class="a.config_status === 'synced' ? 'text-muted' : a.config_status === 'error' ? 'text-red-400' : 'text-[var(--accent-amber)]'">{{ a.config_status === 'synced' ? '配置已生效' : a.config_status === 'error' ? '配置生效失败' : '配置待生效' }}</div>
        <div class="flex flex-col gap-1 text-sm">
          <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('agents.colId') }}</span><code class="text-xs truncate min-w-0" :title="a.id">{{ a.id }}</code></div>
          <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('agents.colHeartbeat') }}</span><span class="text-muted text-xs break-all text-right">{{ formatTime(a.last_heartbeat_at) }}</span></div>
          <div class="flex justify-between gap-2 items-center"><span class="text-muted text-xs shrink-0">{{ t('agents.colBindings') }}</span><span class="bg-primary/15 text-primary border border-primary/30 px-2 py-0.5 rounded-[10px] text-xs">{{ a.binding_count }}</span></div>
        </div>
        <div class="flex gap-1.5 flex-wrap border-t border-glass pt-3 [&>button]:whitespace-nowrap">
          <button class="btn btn-primary btn-sm" @click="router.push(`/agents/${a.id}`)">Xray 控制</button>
          <button class="btn btn-secondary btn-sm" @click="openBindings(a)">{{ t('agents.bind') }}</button>
          <button class="btn btn-secondary btn-sm" @click="openDeployments(a)">{{ t('agents.deployments') }}</button>
          <button class="btn btn-primary btn-sm" @click="openInstall(a)">{{ t('agents.install') }}</button>
          <button class="btn btn-secondary btn-sm" @click="openEdit(a)">{{ t('agents.edit') }}</button>
          <button class="btn btn-secondary btn-sm" @click="rotateToken(a, $event.currentTarget as Element)">{{ t('agents.rotateToken') }}</button>
          <button class="btn btn-secondary btn-sm" @click="toggleStatus(a)">{{ a.status==='disabled'?t('agents.enable'):t('agents.disable') }}</button>
          <button class="btn btn-danger btn-sm" @click="removeAgent(a, $event.currentTarget as Element)">{{ t('agents.delete') }}</button>
        </div>
      </div>
    </div>
    </template>
  </section>

  <!-- 创建/编辑 -->
  <div class="modal-overlay" :class="{active: showModal}" @mousedown.self="showModal=false">
    <div class="modal max-w-[440px]">
      <div class="modal-header">
        <div class="modal-title">{{ editingAgent ? t('agents.editTitle') : t('agents.createTitle') }}</div>
        <button class="modal-close" :aria-label="t('agents.close')" @click="showModal=false">&times;</button>
      </div>
      <form @submit.prevent="submitModal" class="flex flex-col gap-4">
        <div v-if="!editingAgent" class="flex flex-col gap-1.5">
          <label class="block text-[0.82rem] font-medium text-muted leading-none">{{ t('agents.idOptionalLabel') }}</label>
          <input v-model="form.id" class="form-control" :placeholder="t('agents.idPlaceholder')" autocomplete="off" maxlength="64" />
          <p class="text-[0.72rem] leading-relaxed text-dim">{{ t('agents.idHint') }}</p>
        </div>
        <div v-else class="flex flex-col gap-1.5">
          <label class="block text-[0.82rem] font-medium text-muted leading-none">{{ t('agents.idLabel') }}</label>
          <input :value="form.id" class="form-control opacity-70" disabled />
        </div>
        <div class="flex flex-col gap-1.5">
          <label class="block text-[0.82rem] font-medium text-muted leading-none">{{ t('agents.nameLabel') }}</label>
          <input v-model="form.name" class="form-control" :placeholder="t('agents.namePlaceholder')" required maxlength="64" autocomplete="off" />
        </div>
        <div class="flex justify-end gap-3 pt-4 mt-1 border-t border-glass">
          <button type="button" class="btn btn-secondary min-w-[84px]" @click="showModal=false">{{ t('agents.cancel') }}</button>
          <button type="submit" class="btn btn-primary min-w-[84px]" :disabled="creating">{{ creating ? t('agents.submitting') : t('agents.save') }}</button>
        </div>
      </form>
    </div>
  </div>

  <!-- 一键安装 -->
  <div class="modal-overlay" :class="{active: showInstallModal}" @mousedown.self="showInstallModal=false">
    <div class="modal max-w-[720px]">
      <div class="modal-header">
        <div class="modal-title">{{ t('agents.installTitle', { id: installAgent?.id, name: installAgent?.name }) }}</div>
        <button class="modal-close" :aria-label="t('agents.close')" @click="showInstallModal=false">&times;</button>
      </div>
      <div class="p-4 px-5">
        <template v-if="!installResult">
          <p class="text-sm text-muted mb-4">{{ t('agents.installHint') }}</p>
          <div class="form-group">
            <label>{{ t('agents.installTTL') }}</label>
            <input v-model.number="installTTL" type="number" min="60" max="3600" step="60" class="form-control" />
          </div>
          <div class="form-group">
            <label>{{ t('agents.installEndpoints') }}</label>
            <div v-if="!nodes.length" class="text-muted text-sm">{{ t('agents.bindEmpty') }}</div>
            <div v-else class="flex flex-col gap-2 max-h-[260px] overflow-auto border border-glass rounded-lg p-2.5">
              <label v-for="n in nodes" :key="n.id" class="flex items-center gap-2.5 p-2 rounded-md cursor-pointer" :class="installSelectedNodes.has(n.id) ? 'bg-primary/12' : ''">
                <input type="checkbox" :checked="installSelectedNodes.has(n.id)" @change="toggleInstallNode(n.id)" />
                <span class="flex-1">
                  <span class="font-semibold text-sm">{{ n.tag || n.node_name }}</span>
                  <span class="text-muted text-xs ml-2">#{{ n.id }} · {{ n.protocol }}</span>
                </span>
              </label>
            </div>
          </div>
          <div class="flex justify-end gap-2 mt-4">
            <button class="btn btn-secondary" @click="showInstallModal=false">{{ t('agents.cancel') }}</button>
            <button class="btn btn-primary" :disabled="installing" @click="generateInstallToken">{{ installing ? t('agents.installGenerating') : t('agents.installGenerate') }}</button>
          </div>
        </template>
        <template v-else>
          <div class="text-sm mb-2">{{ t('agents.installCommandLabel') }}</div>
          <code class="block p-3 bg-[var(--bg-input)] rounded-lg break-all text-xs font-mono select-all">{{ installResult.command }}</code>
          <div class="text-xs text-muted mt-2">{{ t('agents.installExpires', { expires: formatTime(installResult.expires_at) }) }}</div>
          <div class="text-sm mt-4 mb-2">{{ t('agents.installFallbackLabel') }}</div>
          <code class="block p-3 bg-[var(--bg-input)] rounded-lg break-all text-xs font-mono select-all">{{ installResult.command_url }}</code>
          <div class="flex justify-end gap-2 mt-4">
            <button class="btn btn-secondary" @click="showInstallModal=false">{{ t('agents.close') }}</button>
            <button class="btn btn-primary" @click="copyToken(installResult.command)">{{ t('agents.copyInstallCommand') }}</button>
          </div>
        </template>
      </div>
    </div>
  </div>

  <!-- Token 一次性展示 -->
  <div class="modal-overlay" :class="{active: !!tokenModal}" @mousedown.self="tokenModal=null">
    <div class="modal max-w-[520px]">
      <div class="modal-header">
        <div class="modal-title">{{ t('agents.tokenOnceTitle') }}</div>
        <button class="modal-close" @click="tokenModal=null">&times;</button>
      </div>
      <div class="p-4 px-5">
        <div class="text-[0.85rem] mb-2">{{ t('agents.tokenFor', { id: tokenModal?.id }) }}</div>
        <code class="block p-2.5 bg-[var(--bg-input)] rounded-lg break-all text-[0.85rem] font-mono">{{ tokenModal?.token }}</code>
        <div class="text-xs text-muted mt-2">{{ t('agents.tokenHint') }}</div>
        <div class="flex justify-end gap-2 mt-4">
          <button class="btn btn-secondary" @click="tokenModal=null">{{ t('agents.close') }}</button>
          <button class="btn btn-primary" @click="tokenModal && copyToken(tokenModal.token)">{{ t('agents.copyToken') }}</button>
        </div>
      </div>
    </div>
  </div>

  <!-- 绑定管理 -->
  <div class="modal-overlay" :class="{active: showBindingModal}" @mousedown.self="showBindingModal=false">
    <div class="modal max-w-[640px] max-h-[80vh] overflow-auto">
      <div class="modal-header">
        <div class="modal-title">{{ t('agents.bindTitle', { id: bindingAgent?.id, name: bindingAgent?.name }) }}</div>
        <button class="modal-close" @click="showBindingModal=false">&times;</button>
      </div>
      <div class="p-4 px-5">
        <div v-if="bindingLoading" class="text-center p-5 text-muted">{{ t('agents.bindLoading') }}</div>
        <div v-else>
          <div v-if="bindingClaims.length" class="mb-3 p-3 rounded-lg bg-amber-500/10 border border-amber-500/20">
            <div class="text-sm font-semibold text-amber-400 mb-2">待验证绑定 · claim_token 仅显示一次</div>
            <div v-for="c in bindingClaims" :key="c.endpoint_id" class="flex items-center gap-2 mb-1.5 text-xs">
              <span class="text-muted">#{{ c.endpoint_id }}</span>
              <code class="flex-1 p-1.5 bg-[var(--bg-input)] rounded font-mono break-all">{{ c.claim_token }}</code>
              <button class="btn btn-secondary btn-sm" @click="copyToken(c.claim_token || '')">复制</button>
            </div>
            <div class="text-xs text-muted mt-1">等待 Agent 使用 claim_token 完成验证，过期 {{ 30 }} 分钟</div>
          </div>
          <div v-if="!nodes.length" class="text-muted text-[0.78rem]">{{ t('agents.bindEmpty') }}</div>
          <div v-else class="flex flex-col gap-2 max-h-[380px] overflow-auto border border-glass rounded-lg p-2.5">
            <label
              v-for="n in nodes"
              :key="n.id"
              class="flex items-center gap-2.5 p-2 rounded-md cursor-pointer"
              :class="selectedNodes.has(n.id) ? 'bg-primary/12' : ''"
            >
              <input type="checkbox" :checked="selectedNodes.has(n.id)" @change="toggleNodeSelect(n.id)" />
              <div class="flex-1">
                <div class="font-semibold text-[0.85rem]">{{ n.tag || n.node_name }} <span class="text-[0.7rem] px-1.5 py-px rounded bg-accent-cyan/15 text-accent-cyan">{{ n.protocol }}</span>
                  <span v-if="bindingForEndpoint(n.id)" class="ml-2 text-[0.68rem] px-1.5 py-px rounded-full border" :class="verificationBadgeClassForBinding(verificationBadgeForBinding(bindingForEndpoint(n.id)))">{{ verificationBadgeForBinding(bindingForEndpoint(n.id)) }}</span>
                </div>
                <div class="text-muted text-[0.78rem]">{{ n.server_address }}:{{ n.server_port }} <span v-if="n.is_agentless" class="text-amber-500">{{ t('agents.agentless') }}</span></div>
                <div v-if="bindingForEndpoint(n.id)?.last_verify_error" class="text-red-400 text-[0.72rem] truncate max-w-[360px]" :title="bindingForEndpoint(n.id)?.last_verify_error || ''">验证失败: {{ bindingForEndpoint(n.id)?.last_verify_error }}</div>
              </div>
              <span v-if="selectedNodes.has(n.id)" class="text-primary text-[0.8rem] flex items-center gap-1">
                {{ t('agents.bound') }}
                <button v-if="bindingForEndpoint(n.id) && (bindingForEndpoint(n.id)?.verification_status === 'pending' || bindingForEndpoint(n.id)?.verification_status === 'rejected' || bindingForEndpoint(n.id)?.verification_status === 'legacy')" class="btn btn-secondary btn-sm ml-1" @click.prevent="reverifyBinding(n.id)">重新验证</button>
              </span>
            </label>
          </div>
          <div class="flex justify-end gap-2 mt-4">
            <button class="btn btn-secondary" @click="showBindingModal=false">{{ t('agents.cancel') }}</button>
            <button class="btn btn-primary" :disabled="bindingSaving" @click="saveBindings">{{ bindingSaving ? '保存中...' : t('agents.saveBindings') }}</button>
          </div>
        </div>
      </div>
    </div>
  </div>

  <!-- 凭证部署观测 -->
  <div class="modal-overlay" :class="{active: showDeploymentModal}" @mousedown.self="showDeploymentModal=false">
    <div class="modal max-w-[980px] max-h-[80vh] overflow-auto">
      <div class="modal-header">
        <div class="modal-title">{{ t('agents.deploymentsTitle', { id: deploymentAgent?.id, name: deploymentAgent?.name }) }}</div>
        <button class="modal-close" @click="showDeploymentModal=false">&times;</button>
      </div>
      <div class="p-4 px-5">
        <div v-if="deploymentLoading" class="text-center p-5 text-muted">{{ t('agents.deploymentsLoading') }}</div>
        <div v-else-if="!deployments.length" class="text-center p-5 text-muted">{{ t('agents.deploymentsEmpty') }}</div>
        <template v-else>
        <div class="table-container max-md:hidden">
          <table class="data-table">
            <thead>
              <tr>
                <th>{{ t('agents.colCredential') }}</th>
                <th>{{ t('agents.colEndpoint') }}</th>
                <th>{{ t('agents.colDesired') }}</th>
                <th>{{ t('agents.colApplied') }}</th>
                <th>{{ t('agents.colStatus') }}</th>
                <th>{{ t('agents.colSync') }}</th>
                <th>{{ t('agents.colError') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="d in deployments" :key="`${d.credential_id}:${d.endpoint_id}:${d.agent_node_id}`">
                <td>
                  <div class="font-semibold text-[0.82rem]">{{ d.credential_name || d.username || d.credential_id.slice(0, 8) }}</div>
                  <div class="text-muted text-[0.72rem] font-mono">{{ d.credential_id.slice(0, 8) }} · {{ d.credential_status }}</div>
                </td>
                <td>
                  <div class="text-[0.82rem]">{{ d.endpoint_tag || ('#' + d.endpoint_id) }}</div>
                  <div class="text-muted text-[0.72rem]">#{{ d.endpoint_id }}</div>
                </td>
                <td><code class="text-[0.75rem]">{{ d.desired_state }}</code></td>
                <td><code class="text-[0.75rem]">{{ d.applied_state }}</code></td>
                <td>
                  <span v-if="d.online" class="text-[var(--accent-emerald)]">{{ t('agents.deploymentOnline') }}</span>
                  <span v-else class="text-muted">{{ t('agents.deploymentOffline') }}</span>
                  <div v-if="d.credential_status === 'revoked' && d.applied_state === 'active'" class="text-amber-500 text-[0.72rem]">revoked but active</div>
                </td>
                <td class="text-muted text-[0.75rem]">{{ formatTime(d.last_sync_at) }}</td>
                <td class="text-[0.72rem] text-muted max-w-[220px] truncate" :title="d.last_error || ''">{{ d.last_error || '-' }}</td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="flex flex-col gap-3 md:hidden">
          <div v-for="d in deployments" :key="'dcard-' + d.credential_id + ':' + d.endpoint_id + ':' + d.agent_node_id" class="rounded-xl border border-glass bg-card p-3 flex flex-col gap-1.5 text-sm">
            <div class="flex items-start justify-between gap-2">
              <div class="font-semibold min-w-0 break-words">{{ d.credential_name || d.username || d.credential_id.slice(0, 8) }}</div>
              <span v-if="d.online" class="text-[var(--accent-emerald)] shrink-0">{{ t('agents.deploymentOnline') }}</span>
              <span v-else class="text-muted shrink-0">{{ t('agents.deploymentOffline') }}</span>
            </div>
            <div class="text-muted text-xs font-mono break-all">{{ d.credential_id.slice(0, 8) }} · {{ d.credential_status }}</div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('agents.colEndpoint') }}</span><span class="break-all text-right">{{ d.endpoint_tag || ('#' + d.endpoint_id) }} <span class="text-muted text-xs">#{{ d.endpoint_id }}</span></span></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('agents.colDesired') }}</span><code class="text-xs break-all text-right">{{ d.desired_state }}</code></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('agents.colApplied') }}</span><code class="text-xs break-all text-right">{{ d.applied_state }}</code></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('agents.colSync') }}</span><span class="text-muted text-xs break-all text-right">{{ formatTime(d.last_sync_at) }}</span></div>
            <div v-if="d.credential_status === 'revoked' && d.applied_state === 'active'" class="text-amber-500 text-xs">revoked but active</div>
            <div v-if="d.last_error" class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('agents.colError') }}</span><span class="text-xs text-muted break-all text-right min-w-0">{{ d.last_error }}</span></div>
          </div>
        </div>
        </template>
      </div>
    </div>
  </div>
</template>
