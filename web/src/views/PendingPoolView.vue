<script setup lang="ts">
import { inject, onBeforeUnmount, onMounted, ref, watch, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { AwaitingDispatchSubscription, Node, PendingSubscription } from '../types'
import { ToastKey } from '../injectionKeys'
import AppSelect, { type AppSelectOption } from '../components/AppSelect.vue'

const { t } = useI18n()
const toast = inject(ToastKey)

type PoolTab = 'procurement' | 'dispatch'
const tab = ref<PoolTab>('procurement')

const loading = ref(false)
const items = ref<PendingSubscription[]>([])

// 状态 badge 计算属性 - 返回 { label, color } 用于表格状态列
const statusBadge = computed(() => {
  return function (sub: PendingSubscription | AwaitingDispatchSubscription): { label: string; color: 'primary' | 'success' | 'warning' | 'danger' } {
    // 如果是 procurement 类型（无端点），显示 pending/采购中
    if (!('endpointId' in sub)) {
      const waiting = (sub as PendingSubscription).waitingSeconds || 0
      if (waiting > 30 * 60) {
        return { label: t('pending.statusStalling'), color: 'warning' }
      }
      return { label: t('pending.statusPending'), color: 'primary' }
    }
    // 如果是 dispatch 类型（有端点）
    const s = sub as AwaitingDispatchSubscription
    if (s.appliedState === 'active' && !s.stalled) {
      return { label: t('pending.statusDelivered'), color: 'success' }
    }
    if (s.stalled) {
      return { label: t('pending.statusStalling'), color: 'danger' }
    }
    if (s.agentOnline && s.appliedState !== 'failed') {
      return { label: t('pending.statusWaiting'), color: 'primary' }
    }
    return { label: t('pending.statusFailed'), color: 'danger' }
  }
})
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

const target = ref<PendingSubscription | AwaitingDispatchSubscription | null>(null)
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

function openAssign(s: PendingSubscription | AwaitingDispatchSubscription) {
  target.value = s
  targetEndpoint.value = activeEndpoints.value[0]?.endpoint_code || ''
}

const activeEndpoints = ref<Node[]>([])
watch(nodes, list => { activeEndpoints.value = list.filter(n => (n.endpoint_code || '').trim() !== '') }, { immediate: true })

const endpointOptions = computed<AppSelectOption<string>[]>(() => [
  { value: '', label: t('pending.endpointPlaceholder') },
  ...activeEndpoints.value.map((n) => ({
    value: n.endpoint_code || '',
    label: `${n.node_name || n.tag} (${n.endpoint_code})`,
  })),
])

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
    if (tab.value === 'dispatch') {
      void fetchDispatchPage(1)
    } else {
      void fetchPage(1)
    }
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
      <div class="section-title">{{ t('pending.title') }} <span class="font-normal text-muted text-[0.82rem] ml-2">Noder
          · {{ tab === 'dispatch' ? '/api/admin/subscriptions/awaiting-dispatch' : '/api/admin/subscriptions/pending'
          }}</span></div>
      <div class="flex gap-3 items-center flex-wrap">
        <span class="text-[0.78rem] text-muted">{{ t('pending.total', {
          total: tab === 'dispatch' ? dtotal : total,
          totalPages: tab === 'dispatch' ? dtotalPages : totalPages
        }) }}</span>
        <button class="btn btn-secondary btn-sm" @click="onSearch">{{ t('pending.refresh') }}</button>
      </div>
    </div>

    <div class="inline-flex items-center gap-1 p-1 mb-4 rounded-[9px] border border-glass bg-soft backdrop-blur-md select-none" role="tablist" :aria-label="t('pending.title')">
      <button
        type="button"
        role="tab"
        :aria-selected="tab === 'procurement'"
        @click="switchTab('procurement')"
        class="inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-[6px] text-xs font-semibold whitespace-nowrap transition-all duration-150 cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
        :class="tab === 'procurement'
          ? 'bg-primary text-white shadow-xs'
          : 'text-muted hover:text-[var(--text-main)] hover:bg-[var(--bg-hover-weak)]'"
      >
        <span>{{ t('pending.tabProcurement') }}</span>
      </button>

      <button
        type="button"
        role="tab"
        :aria-selected="tab === 'dispatch'"
        @click="switchTab('dispatch')"
        class="inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-[6px] text-xs font-semibold whitespace-nowrap transition-all duration-150 cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
        :class="tab === 'dispatch'
          ? 'bg-primary text-white shadow-xs'
          : 'text-muted hover:text-[var(--text-main)] hover:bg-[var(--bg-hover-weak)]'"
      >
        <span>{{ t('pending.tabDispatch') }}</span>
        <span
          v-if="dtotal > 0"
          class="inline-flex items-center justify-center min-w-4.5 h-4.5 px-1.5 rounded-full text-[10px] font-bold leading-none tabular-nums"
          :class="tab === 'dispatch' ? 'bg-[var(--on-primary-overlay)] text-white' : 'bg-[var(--bg-card)] text-muted'"
        >
          {{ dtotal }}
        </span>
      </button>
    </div>

    <fieldset class="my-3 rounded-xl border border-glass bg-[var(--bg-card)] p-3.5 backdrop-blur-[8px]">
      <legend class="sr-only">{{ t('pending.filterLegend') }}</legend>
      <div class="grid grid-cols-[repeat(auto-fit,minmax(180px,1fr))] gap-x-3 gap-y-2.5">
        <label class="flex flex-col gap-1.5"><span class="text-[0.72rem] text-muted font-semibold">{{
          t('pending.search') }}</span><input v-model="filters.q" class="form-control"
            :placeholder="t('pending.searchPlaceholder')" @keyup.enter="onSearch" /></label>
        <label class="flex flex-col gap-1.5"><span class="text-[0.72rem] text-muted font-semibold">{{
          t('pending.country') }}</span><input v-model="filters.country" class="form-control" placeholder="US"
            @keyup.enter="onSearch" /></label>
      </div>
      <div class="flex gap-2 items-center mt-3 flex-wrap">
        <button class="btn btn-primary btn-sm" @click="onSearch">{{ t('pending.searchBtn') }}</button>
        <button class="btn btn-secondary btn-sm" @click="onReset">{{ t('pending.reset') }}</button>
      </div>
    </fieldset>

    <fieldset v-if="target" class="my-3 rounded-xl border border-primary bg-[var(--bg-card)] p-3.5 backdrop-blur-[8px]">
      <legend class="px-1 text-sm font-semibold">{{ t('pending.assignTitle') }} — {{ target.externalOrderNo }}</legend>
      <div class="grid grid-cols-[repeat(auto-fit,minmax(180px,1fr))] gap-x-3 gap-y-2.5">
        <label class="flex flex-col gap-1.5"><span class="text-[0.72rem] text-muted font-semibold">{{ t('pending.user')
            }}</span><input class="form-control" :value="target.externalUserId" readonly /></label>
        <label class="flex flex-col gap-1.5"><span class="text-[0.72rem] text-muted font-semibold">{{ t('pending.plan')
            }}</span><input class="form-control"
            :value="`${target.planType} / ${target.country || target.countryCode || '-'}`" readonly /></label>
        <label class="flex flex-col gap-1.5"><span class="text-[0.72rem] text-muted font-semibold">{{
          t('pending.procurement') }}</span><input class="form-control"
            :value="[target.landingGroup, target.nodeRef].filter(Boolean).join(' / ') || target.productTitle || '-'"
            readonly /></label>
        <label class="flex flex-col gap-1.5"><span class="text-[0.72rem] text-muted font-semibold">{{ t('pending.quota')
            }}</span><input class="form-control" :value="formatBytes(target.trafficLimitBytes)" readonly /></label>
        <label class="flex flex-col gap-1.5"><span class="text-[0.72rem] text-muted font-semibold">{{
          t('pending.endpoint') }}</span>
          <AppSelect
            v-model="targetEndpoint"
            :options="endpointOptions"
            :aria-label="t('pending.endpoint')"
            menu-min-width="260px"
            class="w-full"
          />
        </label>
      </div>
      <div class="flex gap-2 items-center mt-3 flex-wrap">
        <button class="btn btn-primary btn-sm" :disabled="assigning" @click="confirmAssign">{{ assigning ?
          t('pending.assigning') : t('pending.confirmAssign') }}</button>
        <button class="btn btn-secondary btn-sm" :disabled="assigning" @click="target = null">{{ t('pending.cancel')
          }}</button>
      </div>
    </fieldset>

    <div class="table-container">
      <table class="data-table max-md:hidden" role="table" :aria-label="t('pending.title')">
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
            <th scope="col">{{ t('pending.colStatus') }}</th>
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
            <th scope="col">{{ t('pending.colStatus') }}</th>
            <th scope="col">{{ t('pending.colAction') }}</th>
          </tr>
        </thead>
        <tbody v-if="tab === 'procurement'">
          <tr v-if="loading">
            <td colspan="10" class="text-center p-6 text-dim">{{ t('pending.loading') }}</td>
          </tr>
          <tr v-else-if="!items.length">
            <td colspan="10" class="text-center p-6 text-dim">{{ t('pending.empty') }}</td>
          </tr>
          <tr v-for="s in items" :key="s.subscriptionId">
            <td class="font-mono">{{ s.externalOrderNo }}</td>
            <td>{{ s.productTitle || '-' }}</td>
            <td class="font-mono">{{ s.externalUserId }}</td>
            <td>{{ s.planType }}</td>
            <td>{{ s.country || s.countryCode || '-' }}</td>
            <td class="font-mono">{{ [s.landingGroup, s.nodeRef].filter(Boolean).join(' / ') || '-' }}</td>
            <td>{{ formatBytes(s.trafficLimitBytes) }}</td>
            <td>{{ formatWaiting(s.waitingSeconds) }} <span class="text-dim">({{ formatTime(s.createdAt) }})</span></td>
            <td>
              <span :class="statusBadge(s).color" />
            </td>
            <td>
              <button class="btn btn-primary btn-sm" @click="openAssign(s)">{{ t('pending.assignBtn') }}</button>
            </td>
          </tr>
        </tbody>
        <tbody v-else>
          <tr v-if="loading">
            <td colspan="9" class="text-center p-6 text-dim">{{ t('pending.loading') }}</td>
          </tr>
          <tr v-else-if="!ditems.length">
            <td colspan="9" class="text-center p-6 text-dim">{{ t('pending.emptyDispatch') }}</td>
          </tr>
          <tr v-for="s in ditems" :key="s.subscriptionId">
            <td class="font-mono">{{ s.externalOrderNo }}</td>
            <td>{{ s.productTitle || '-' }}</td>
            <td class="font-mono">{{ s.externalUserId }}</td>
            <td class="font-mono" :title="s.endpointName || ''">{{ s.endpointId || '-' }}</td>
            <td>
              <span v-if="!s.agents || !s.agents.length" class="text-dim">-</span>
              <span v-for="a in s.agents" :key="a.agentId" class="inline-flex items-center gap-1 mr-2"
                :title="a.lastHeartbeatAt ? t('pending.lastHeartbeat', { at: formatTime(a.lastHeartbeatAt) }) : t('pending.neverHeartbeat')">
                <i class="inline-block w-2 h-2 rounded-full"
                  :class="a.agentOnline ? 'bg-emerald-500' : 'bg-red-500'"></i>
                <span :class="a.agentOnline ? '' : 'text-red-500 font-semibold'">{{ a.agentName }}</span>
              </span>
            </td>
            <td class="font-mono">
              <div>{{ s.appliedState || '-' }}</div>
              <div v-if="s.lastError" class="text-xs text-red-500 mt-1 break-all max-w-[320px]" :title="s.lastError">{{
                s.lastError }}</div>
            </td>
            <td :class="s.stalled ? 'text-red-500 font-semibold' : ''">{{ formatWaiting(s.waitingSeconds) }} <span
                class="text-dim">({{ formatTime(s.createdAt) }})</span></td>
            <td>
              <span :class="statusBadge(s).color" />
            </td>
            <td>
              <button class="btn btn-primary btn-sm mr-2" @click="openAssign(s)">{{ t('pending.assignBtn') }}</button>
              <button class="btn btn-secondary btn-sm" :disabled="delivering" @click="retryDeliver(s)">{{
                t('pending.deliverBtn') }}</button>
            </td>
          </tr>
        </tbody>
      </table>
      <!-- 移动端卡片 (<768px)：字段与桌面表逐列对应，订单号允许断行 -->
      <div class="md:hidden p-3 flex flex-col gap-3">
        <template v-if="tab === 'procurement'">
          <div v-if="loading" class="text-center p-6 text-dim text-sm">{{ t('pending.loading') }}</div>
          <div v-else-if="!items.length" class="text-center p-6 text-dim text-sm">{{ t('pending.empty') }}</div>
          <div v-for="s in items" :key="'card-' + s.subscriptionId" class="rounded-xl border border-glass bg-card p-3.5 flex flex-col gap-2">
            <div class="flex items-start justify-between gap-2">
              <code class="font-mono text-sm break-all min-w-0">{{ s.externalOrderNo }}</code>
              <span class="shrink-0 px-2 py-0.5 rounded-full border text-xs" :class="statusBadge(s).color === 'success' ? 'bg-emerald-500/15 text-emerald-400 border-emerald-500/30' : statusBadge(s).color === 'warning' ? 'bg-amber-500/15 text-amber-400 border-amber-500/30' : statusBadge(s).color === 'danger' ? 'bg-rose-500/15 text-rose-400 border-rose-500/30' : 'bg-primary/15 text-primary border-primary/30'">{{ statusBadge(s).label }}</span>
            </div>
            <div class="flex flex-col gap-1 text-sm">
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colProduct') }}</span><span class="break-all text-right min-w-0">{{ s.productTitle || '-' }}</span></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colUser') }}</span><code class="font-mono text-xs break-all text-right min-w-0">{{ s.externalUserId }}</code></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colPlan') }}</span><span class="break-all text-right min-w-0">{{ s.planType }}</span></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colCountry') }}</span><span class="break-all text-right min-w-0">{{ s.country || s.countryCode || '-' }}</span></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colProcure') }}</span><code class="font-mono text-xs break-all text-right min-w-0">{{ [s.landingGroup, s.nodeRef].filter(Boolean).join(' / ') || '-' }}</code></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colQuota') }}</span><span class="break-all text-right min-w-0">{{ formatBytes(s.trafficLimitBytes) }}</span></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colWaiting') }}</span><span class="break-all text-right min-w-0">{{ formatWaiting(s.waitingSeconds) }} <span class="text-dim">({{ formatTime(s.createdAt) }})</span></span></div>
            </div>
            <div class="border-t border-glass pt-2.5">
              <button class="btn btn-primary btn-sm" @click="openAssign(s)">{{ t('pending.assignBtn') }}</button>
            </div>
          </div>
        </template>
        <template v-else>
          <div v-if="loading" class="text-center p-6 text-dim text-sm">{{ t('pending.loading') }}</div>
          <div v-else-if="!ditems.length" class="text-center p-6 text-dim text-sm">{{ t('pending.emptyDispatch') }}</div>
          <div v-for="s in ditems" :key="'dcard-' + s.subscriptionId" class="rounded-xl border border-glass bg-card p-3.5 flex flex-col gap-2">
            <div class="flex items-start justify-between gap-2">
              <code class="font-mono text-sm break-all min-w-0">{{ s.externalOrderNo }}</code>
              <span class="shrink-0 px-2 py-0.5 rounded-full border text-xs" :class="statusBadge(s).color === 'success' ? 'bg-emerald-500/15 text-emerald-400 border-emerald-500/30' : statusBadge(s).color === 'warning' ? 'bg-amber-500/15 text-amber-400 border-amber-500/30' : statusBadge(s).color === 'danger' ? 'bg-rose-500/15 text-rose-400 border-rose-500/30' : 'bg-primary/15 text-primary border-primary/30'">{{ statusBadge(s).label }}</span>
            </div>
            <div class="flex flex-col gap-1 text-sm">
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colProduct') }}</span><span class="break-all text-right min-w-0">{{ s.productTitle || '-' }}</span></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colUser') }}</span><code class="font-mono text-xs break-all text-right min-w-0">{{ s.externalUserId }}</code></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colEndpoint') }}</span><code class="font-mono text-xs break-all text-right min-w-0" :title="s.endpointName || ''">{{ s.endpointId || '-' }}</code></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colAgent') }}</span>
                <span class="min-w-0 text-right">
                  <span v-if="!s.agents || !s.agents.length" class="text-dim">-</span>
                  <span v-for="a in s.agents" :key="a.agentId" class="inline-flex items-center gap-1 mr-2" :title="a.lastHeartbeatAt ? t('pending.lastHeartbeat', { at: formatTime(a.lastHeartbeatAt) }) : t('pending.neverHeartbeat')">
                    <i class="inline-block w-2 h-2 rounded-full" :class="a.agentOnline ? 'bg-emerald-500' : 'bg-red-500'"></i>
                    <span :class="a.agentOnline ? '' : 'text-red-500 font-semibold'">{{ a.agentName }}</span>
                  </span>
                </span>
              </div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colApplied') }}</span><code class="font-mono text-xs break-all text-right min-w-0">{{ s.appliedState || '-' }}</code></div>
              <div v-if="s.lastError" class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colError') }}</span><span class="text-xs text-rose-500 break-all text-right min-w-0">{{ s.lastError }}</span></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('pending.colWaiting') }}</span><span class="break-all text-right min-w-0" :class="s.stalled ? 'text-red-500 font-semibold' : ''">{{ formatWaiting(s.waitingSeconds) }} <span class="text-dim">({{ formatTime(s.createdAt) }})</span></span></div>
            </div>
            <div class="border-t border-glass pt-2.5 flex gap-2 flex-wrap">
              <button class="btn btn-primary btn-sm" @click="openAssign(s)">{{ t('pending.assignBtn') }}</button>
              <button class="btn btn-secondary btn-sm" :disabled="delivering" @click="retryDeliver(s)">{{ t('pending.deliverBtn') }}</button>
            </div>
          </div>
        </template>
      </div>
      <div class="flex items-center justify-end gap-2.5 py-3 text-[0.82rem] text-muted" v-if="tab === 'procurement'">
        <button class="btn btn-secondary btn-sm" :disabled="page <= 1" @click="fetchPage(page - 1)">{{ t('pending.prev')
          }}</button>
        <span>{{ page }} / {{ totalPages || 1 }}</span>
        <button class="btn btn-secondary btn-sm" :disabled="page >= totalPages" @click="fetchPage(page + 1)">{{
          t('pending.next') }}</button>
      </div>
      <div class="flex items-center justify-end gap-2.5 py-3 text-[0.82rem] text-muted" v-else>
        <button class="btn btn-secondary btn-sm" :disabled="dpage <= 1" @click="fetchDispatchPage(dpage - 1)">{{
          t('pending.prev') }}</button>
        <span>{{ dpage }} / {{ dtotalPages || 1 }}</span>
        <button class="btn btn-secondary btn-sm" :disabled="dpage >= dtotalPages"
          @click="fetchDispatchPage(dpage + 1)">{{ t('pending.next') }}</button>
      </div>
    </div>
  </section>
</template>
