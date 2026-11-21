<script setup lang="ts">
import { inject, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { AwaitingDispatchSubscription, Node, PendingSubscription } from '../types'
import { ToastKey } from '../injectionKeys'

const { t } = useI18n()
const toast = inject(ToastKey)

type PoolTab = 'procurement' | 'dispatch'
const tab = ref<PoolTab>('procurement')

const loading = ref(false)
const items = ref<PendingSubscription[]>([])
const nodes = ref<Node[]>([])
const total = ref(0)
const page = ref(1)
const limit = ref(20)
const totalPages = ref(0)
const filters = ref({ q: '', country: '' })

// 等待派发 tab 状态
const ditems = ref<AwaitingDispatchSubscription[]>([])
const dtotal = ref(0)
const dpage = ref(1)
const dtotalPages = ref(0)

const target = ref<PendingSubscription | null>(null)
const targetEndpoint = ref('')
const assigning = ref(false)

async function fetchPage(p = page.value) {
  loading.value = true
  try {
    const res = await api.subscriptions.pending({ q: filters.value.q || undefined, country: filters.value.country || undefined, page: p, limit: limit.value })
    items.value = res.items
    total.value = res.total
    page.value = res.page
    totalPages.value = res.total_pages
  } catch (e) { toast?.((e as Error).message, 'error') } finally { loading.value = false }
}

async function loadNodes() {
  try { nodes.value = (await api.nodes.list()).filter(n => n.is_active) } catch { /* assign 时仍可手输编码 */ }
}

function onSearch() { void (tab.value === 'dispatch' ? fetchDispatchPage(1) : fetchPage(1)) }
function onReset() { filters.value = { q: '', country: '' }; void (tab.value === 'dispatch' ? fetchDispatchPage(1) : fetchPage(1)) }

function switchTab(next: PoolTab) {
  if (tab.value === next) return
  tab.value = next
  target.value = null
  if (next === 'dispatch') void fetchDispatchPage(1)
  else void fetchPage(1)
}

async function fetchDispatchPage(p = dpage.value) {
  loading.value = true
  try {
    const res = await api.subscriptions.awaitingDispatch({ q: filters.value.q || undefined, country: filters.value.country || undefined, page: p, limit: limit.value })
    ditems.value = res.items
    dtotal.value = res.total
    dpage.value = res.page
    dtotalPages.value = res.total_pages
  } catch (e) { toast?.((e as Error).message, 'error') } finally { loading.value = false }
}

const delivering = ref(false)
async function retryDeliver(s: AwaitingDispatchSubscription) {
  delivering.value = true
  try {
    await api.subscriptions.deliver(s.subscriptionId)
    toast?.(t('pending.deliverSuccess', { id: s.subscriptionId }), 'info')
    void fetchDispatchPage(dpage.value)
  } catch (e) { toast?.((e as Error).message, 'error') } finally { delivering.value = false }
}


let qTimer: number | undefined
watch(() => filters.value.q, () => {
  window.clearTimeout(qTimer)
  qTimer = window.setTimeout(() => void (tab.value === 'dispatch' ? fetchDispatchPage(1) : fetchPage(1)), 380)
})

function openAssign(s: PendingSubscription) {
  target.value = s
  targetEndpoint.value = activeEndpoints.value[0]?.endpoint_code || ''
}

const activeEndpoints = ref<Node[]>([])
watch(nodes, list => { activeEndpoints.value = list.filter(n => (n.endpoint_code || '').trim() !== '') }, { immediate: true })

async function confirmAssign() {
  const s = target.value
  if (!s) return
  const endpointId = targetEndpoint.value.trim()
  if (!endpointId) { toast?.(t('pending.endpointRequired'), 'error'); return }
  assigning.value = true
  try {
    const res = await api.subscriptions.assign(s.subscriptionId, endpointId)
    const d = (res as unknown as { data?: { subscriptionId?: string; warning?: string } }).data ?? (res as unknown as { subscriptionId?: string })
    const warn = (d as { warning?: string }).warning
    toast?.(warn ? t('pending.assignPending', { id: (d as { subscriptionId?: string }).subscriptionId ?? s.subscriptionId }) : t('pending.assignSuccess', { id: (d as { subscriptionId?: string }).subscriptionId ?? s.subscriptionId }), warn ? 'error' : 'info')
    target.value = null
    void fetchPage(1)
  } catch (e) { toast?.((e as Error).message, 'error') } finally { assigning.value = false }
}

function formatBytes(v: number) {
  if (!v) return t('pending.unlimited')
  const gb = v / 1024 / 1024 / 1024
  return gb >= 1 ? `${gb.toFixed(1)} GB` : `${(v / 1024 / 1024).toFixed(1)} MB`
}
function formatWaiting(sec: number) {
  if (sec < 60) return `${sec}s`
  if (sec < 3600) return `${Math.floor(sec / 60)}m`
  if (sec < 86400) return `${Math.floor(sec / 3600)}h`
  return `${Math.floor(sec / 86400)}d ${Math.floor((sec % 86400) / 3600)}h`
}
function formatTime(v?: string | null) {
  if (!v) return '-'
  try { return new Date(v).toLocaleString() } catch { return v }
}

// 等待派发自动刷新：订单进来即入池，agent 离线红字常驻；30s 轮询，
// 切后台时暂停。当前 tab 刷新列表，dispatch 计数徽标常刷。
let autoTimer: number | undefined
onMounted(() => {
  void fetchPage(1); void fetchDispatchPage(1); void loadNodes()
  autoTimer = window.setInterval(() => {
    if (document.hidden) return
    void fetchDispatchPage(dpage.value)
    if (tab.value === 'procurement') void fetchPage(page.value)
  }, 30000)
})
onBeforeUnmount(() => { window.clearInterval(autoTimer) })
</script>

<template>
  <section class="tab-content orders-tab">
    <div class="section-header">
      <div class="section-title">{{ t('pending.title') }} <span class="api-path">Noder · {{ tab === 'dispatch' ? '/api/admin/subscriptions/awaiting-dispatch' : '/api/admin/subscriptions/pending' }}</span></div>
      <div class="section-actions">
        <span class="total-text">{{ t('pending.total', { total: tab === 'dispatch' ? dtotal : total, totalPages: tab === 'dispatch' ? dtotalPages : totalPages }) }}</span>
        <button class="btn btn-secondary btn-sm" @click="onSearch">{{ t('pending.refresh') }}</button>
      </div>
    </div>

    <div class="flex gap-2 mb-3" role="tablist" :aria-label="t('pending.title')">
      <button
        role="tab" :aria-selected="tab === 'procurement'"
        class="px-3 py-1.5 rounded-md text-sm border transition-colors"
        :class="tab === 'procurement' ? 'bg-primary text-white border-primary' : 'bg-transparent border-glass text-muted hover:text-primary'"
        @click="switchTab('procurement')">{{ t('pending.tabProcurement') }}</button>
      <button
        role="tab" :aria-selected="tab === 'dispatch'"
        class="px-3 py-1.5 rounded-md text-sm border transition-colors"
        :class="tab === 'dispatch' ? 'bg-primary text-white border-primary' : 'bg-transparent border-glass text-muted hover:text-primary'"
        @click="switchTab('dispatch')">{{ t('pending.tabDispatch') }}<span v-if="dtotal > 0" class="ml-1 rounded-full px-1.5 text-xs" :class="tab === 'dispatch' ? 'bg-white/20' : 'bg-soft'">{{ dtotal }}</span></button>
    </div>

    <fieldset class="filter-panel">
      <legend class="sr-only">{{ t('pending.filterLegend') }}</legend>
      <div class="filter-grid">
        <label class="filter-field"><span>{{ t('pending.search') }}</span><input v-model="filters.q" class="form-control" :placeholder="t('pending.searchPlaceholder')" @keyup.enter="onSearch" /></label>
        <label class="filter-field"><span>{{ t('pending.country') }}</span><input v-model="filters.country" class="form-control" placeholder="US" @keyup.enter="onSearch" /></label>
      </div>
      <div class="filter-actions">
        <button class="btn btn-primary btn-sm" @click="onSearch">{{ t('pending.searchBtn') }}</button>
        <button class="btn btn-secondary btn-sm" @click="onReset">{{ t('pending.reset') }}</button>
      </div>
    </fieldset>

    <fieldset v-if="target" class="filter-panel deliver-panel">
      <legend>{{ t('pending.assignTitle') }} — {{ target.externalOrderNo }}</legend>
      <div class="filter-grid">
        <label class="filter-field"><span>{{ t('pending.user') }}</span><input class="form-control" :value="target.externalUserId" readonly /></label>
        <label class="filter-field"><span>{{ t('pending.plan') }}</span><input class="form-control" :value="`${target.planType} / ${target.country || target.countryCode || '-'}`" readonly /></label>
        <label class="filter-field"><span>{{ t('pending.procurement') }}</span><input class="form-control" :value="[target.landingGroup, target.nodeRef].filter(Boolean).join(' / ') || target.productTitle || '-'" readonly /></label>
        <label class="filter-field"><span>{{ t('pending.quota') }}</span><input class="form-control" :value="formatBytes(target.trafficLimitBytes)" readonly /></label>
        <label class="filter-field"><span>{{ t('pending.endpoint') }}</span>
          <select v-model="targetEndpoint" class="form-control">
            <option value="">{{ t('pending.endpointPlaceholder') }}</option>
            <option v-for="n in activeEndpoints" :key="n.id" :value="n.endpoint_code">{{ n.node_name || n.tag }} ({{ n.endpoint_code }})</option>
          </select>
        </label>
      </div>
      <div class="filter-actions">
        <button class="btn btn-primary btn-sm" :disabled="assigning" @click="confirmAssign">{{ assigning ? t('pending.assigning') : t('pending.confirmAssign') }}</button>
        <button class="btn btn-secondary btn-sm" :disabled="assigning" @click="target = null">{{ t('pending.cancel') }}</button>
      </div>
    </fieldset>

    <div class="table-container">
      <table class="data-table" role="table" :aria-label="t('pending.title')">
        <thead>
          <tr v-if="tab === 'procurement'">
            <th scope="col">{{ t('pending.colOrder') }}</th>
            <th scope="col">{{ t('pending.colProduct') }}</th>
            <th scope="col">{{ t('pending.colUser') }}</th>
            <th scope="col">{{ t('pending.colPlan') }}</th>
            <th scope="col">{{ t('pending.colCountry') }}</th>
            <th scope="col">{{ t('pending.colProcure') }}</th>
            <th scope="col">{{ t('pending.colQuota') }}</th>
            <th scope="col">{{ t('pending.colWaiting') }}</th>
            <th scope="col">{{ t('pending.colAction') }}</th>
          </tr>
          <tr v-else>
            <th scope="col">{{ t('pending.colOrder') }}</th>
            <th scope="col">{{ t('pending.colProduct') }}</th>
            <th scope="col">{{ t('pending.colUser') }}</th>
            <th scope="col">{{ t('pending.colEndpoint') }}</th>
            <th scope="col">{{ t('pending.colAgent') }}</th>
            <th scope="col">{{ t('pending.colApplied') }}</th>
            <th scope="col">{{ t('pending.colWaiting') }}</th>
            <th scope="col">{{ t('pending.colAction') }}</th>
          </tr>
        </thead>
        <tbody v-if="tab === 'procurement'">
          <tr v-if="loading"><td colspan="9" class="empty-cell">{{ t('pending.loading') }}</td></tr>
          <tr v-else-if="!items.length"><td colspan="9" class="empty-cell">{{ t('pending.empty') }}</td></tr>
          <tr v-for="s in items" :key="s.subscriptionId">
            <td class="mono">{{ s.externalOrderNo }}</td>
            <td>{{ s.productTitle || '-' }}</td>
            <td class="mono">{{ s.externalUserId }}</td>
            <td>{{ s.planType }}</td>
            <td>{{ s.country || s.countryCode || '-' }}</td>
            <td class="mono">{{ [s.landingGroup, s.nodeRef].filter(Boolean).join(' / ') || '-' }}</td>
            <td>{{ formatBytes(s.trafficLimitBytes) }}</td>
            <td>{{ formatWaiting(s.waitingSeconds) }} <span class="dim">({{ formatTime(s.createdAt) }})</span></td>
            <td>
              <button class="btn btn-primary btn-sm" @click="openAssign(s)">{{ t('pending.assignBtn') }}</button>
            </td>
          </tr>
        </tbody>
        <tbody v-else>
          <tr v-if="loading"><td colspan="8" class="empty-cell">{{ t('pending.loading') }}</td></tr>
          <tr v-else-if="!ditems.length"><td colspan="8" class="empty-cell">{{ t('pending.emptyDispatch') }}</td></tr>
          <tr v-for="s in ditems" :key="s.subscriptionId">
            <td class="mono">{{ s.externalOrderNo }}</td>
            <td>{{ s.productTitle || '-' }}</td>
            <td class="mono">{{ s.externalUserId }}</td>
            <td class="mono" :title="s.endpointName || ''">{{ s.endpointId || '-' }}</td>
            <td>
              <span v-if="!s.agents || !s.agents.length" class="text-dim">-</span>
              <span v-for="a in s.agents" :key="a.agentId" class="inline-flex items-center gap-1 mr-2" :title="a.lastHeartbeatAt ? t('pending.lastHeartbeat', { at: formatTime(a.lastHeartbeatAt) }) : t('pending.neverHeartbeat')">
                <i class="inline-block w-2 h-2 rounded-full" :class="a.agentOnline ? 'bg-emerald-500' : 'bg-red-500'"></i>
                <span :class="a.agentOnline ? '' : 'text-red-500 font-semibold'">{{ a.agentName }}</span>
              </span>
            </td>
            <td class="mono">{{ s.appliedState || '-' }}</td>
            <td :class="s.stalled ? 'text-red-500 font-semibold' : ''">{{ formatWaiting(s.waitingSeconds) }} <span class="dim">({{ formatTime(s.createdAt) }})</span></td>
            <td>
              <button class="btn btn-primary btn-sm" :disabled="delivering" @click="retryDeliver(s)">{{ t('pending.deliverBtn') }}</button>
            </td>
          </tr>
        </tbody>
      </table>
      <div class="pager" v-if="tab === 'procurement'">
        <button class="btn btn-secondary btn-sm" :disabled="page <= 1" @click="fetchPage(page - 1)">{{ t('pending.prev') }}</button>
        <span>{{ page }} / {{ totalPages || 1 }}</span>
        <button class="btn btn-secondary btn-sm" :disabled="page >= totalPages" @click="fetchPage(page + 1)">{{ t('pending.next') }}</button>
      </div>
      <div class="pager" v-else>
        <button class="btn btn-secondary btn-sm" :disabled="dpage <= 1" @click="fetchDispatchPage(dpage - 1)">{{ t('pending.prev') }}</button>
        <span>{{ dpage }} / {{ dtotalPages || 1 }}</span>
        <button class="btn btn-secondary btn-sm" :disabled="dpage >= dtotalPages" @click="fetchDispatchPage(dpage + 1)">{{ t('pending.next') }}</button>
      </div>
    </div>
  </section>
</template>

<style scoped>
.deliver-panel { border-color: var(--primary); }
.empty-cell { text-align: center; padding: 24px; color: var(--text-dim); }
.mono { font-family: ui-monospace, monospace; }
.dim { color: var(--text-dim); }
.pager { display: flex; align-items: center; justify-content: flex-end; gap: 10px; padding: 12px 0; font-size: .82rem; color: var(--text-muted); }
</style>
