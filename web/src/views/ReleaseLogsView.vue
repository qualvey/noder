<script setup lang="ts">
import { computed, inject, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { ServiceReleaseLog, ServiceReleaseLogStats, ServiceRequestLog, ServiceRequestLogStats, WebhookEvent } from '../types'
import { copyText } from '../utils'
import { ToastKey } from '../injectionKeys'
import AppSelect, { type AppSelectOption } from '../components/AppSelect.vue'

const { t } = useI18n()
const toast = inject(ToastKey)

type LogTab = 'release' | 'requests'
const logTab = ref<LogTab>('release')

function switchLogTab(next: LogTab) {
  if (logTab.value === next) return
  logTab.value = next
  if (next === 'requests') { void fetchRequestPage(1); void fetchRequestStats() }
  else { fetchPage(1); fetchStats() }
}

const loading = ref(false)
const items = ref<ServiceReleaseLog[]>([])
const total = ref(0)
const page = ref(1)
const limit = ref(20)
const totalPages = ref(0)

const stats = ref<ServiceReleaseLogStats | null>(null)

// Filters — strict, typed, synced to query
const filters = ref({
  subscription_id: '',
  endpoint_id: '',
  q: '',
  http_status: '' as string,
  error_code: '',
  delivered: '' as '' | 'true' | 'false',
  agent_online: '' as '' | 'true' | 'false',
  since: '',
  until: '',
})

const httpStatusOptions = computed<AppSelectOption<string>[]>(() => [
  { value: '', label: t('releaseLogs.filterHttpStatusAll') },
  { value: '200', label: t('releaseLogs.filterHttpStatus200') },
  { value: '409', label: t('releaseLogs.filterHttpStatus409') },
  { value: '404', label: t('releaseLogs.filterHttpStatus404') },
  { value: '500', label: t('releaseLogs.filterHttpStatus500') },
])
const deliveredOptions = computed<AppSelectOption<'' | 'true' | 'false'>[]>(() => [
  { value: '', label: t('releaseLogs.filterDeliveredAll') },
  { value: 'true', label: t('releaseLogs.filterDeliveredTrue') },
  { value: 'false', label: t('releaseLogs.filterDeliveredFalse') },
])
const agentOnlineOptions = computed<AppSelectOption<'' | 'true' | 'false'>[]>(() => [
  { value: '', label: t('releaseLogs.filterAgentOnlineAll') },
  { value: 'true', label: t('releaseLogs.filterAgentOnlineTrue') },
  { value: 'false', label: t('releaseLogs.filterAgentOnlineFalse') },
])
const limitOptions: AppSelectOption<number>[] = [
  { value: 20, label: '20' },
  { value: 50, label: '50' },
  { value: 100, label: '100' },
]

const detail = ref<ServiceReleaseLog | null>(null)
const showDetail = ref(false)
const detailWebhooks = ref<WebhookEvent[]>([])
const detailWebhookLoading = ref(false)
const retryingWebhookId = ref<number | null>(null)

// 按订单交付（v3.1 场景 B）：运维录机后以订单号结单
const deliverForm = ref({ externalOrderNo: '', externalUserId: '', endpointId: '', durationDays: '30', trafficGB: '100' })
const delivering = ref(false)
async function onDeliverToOrder() {
  const orderNo = deliverForm.value.externalOrderNo.trim()
  const userId = deliverForm.value.externalUserId.trim()
  const endpointId = deliverForm.value.endpointId.trim()
  if (!orderNo || !userId || !endpointId) { toast?.('订单号/用户/端点必填', 'error'); return }
  const durationDays = Number(deliverForm.value.durationDays) || 30
  const trafficLimitBytes = Math.round((Number(deliverForm.value.trafficGB) || 0) * 1024 * 1024 * 1024)
  delivering.value = true
  try {
    const res = await api.subscriptions.deliverToOrder({ externalOrderNo: orderNo, externalUserId: userId, endpointId, durationDays, trafficLimitBytes })
    const d = (res as unknown as { data?: { subscriptionId?: string } }).data ?? (res as unknown as { subscriptionId?: string })
    toast?.(`按订单交付成功：${(d as { subscriptionId?: string }).subscriptionId ?? ''}`, 'info')
    deliverForm.value.externalOrderNo = ''
    fetchPage(1)
  } catch (e) { toast?.((e as Error).message, 'error') } finally { delivering.value = false }
}

// 按订阅放行：provision 后 pending 的订阅，运维确认机器就绪后放行。
// {id} 支持 subscriptionId 或 externalOrderNo；交付动作只走控制台，不对 Mall 开放。
const deliverByIdForm = ref({ subscriptionId: '' })
const deliveringById = ref(false)
async function onDeliverById() {
  const id = deliverByIdForm.value.subscriptionId.trim()
  if (!id) { toast?.('订阅ID / 订单号必填', 'error'); return }
  deliveringById.value = true
  try {
    const res = await api.subscriptions.deliver(id)
    const d = (res as unknown as { data?: { subscriptionId?: string } }).data ?? (res as unknown as { subscriptionId?: string })
    toast?.(`按订阅放行成功：${(d as { subscriptionId?: string }).subscriptionId ?? id}`, 'info')
    deliverByIdForm.value.subscriptionId = ''
    fetchPage(1)
  } catch (e) { toast?.((e as Error).message, 'error') } finally { deliveringById.value = false }
}

function formatTime(v?: string | null) {
  if (!v) return '-'
  try { return new Date(v).toLocaleString() } catch { return v }
}

function badgeFor(row: ServiceReleaseLog) {
  if (row.http_status === 200 && row.business_code === 0) return { label: t('releaseLogs.badgeSuccess'), cls: 'active' }
  if (row.error_code === 'BINDING_MISSING') return { label: t('releaseLogs.badgeBindingMissing'), cls: 'inactive' }
  if (row.business_code === 40402) return { label: t('releaseLogs.badgeNotFound'), cls: 'inactive' }
  if (row.http_status >= 500) return { label: `${row.http_status}`, cls: 'inactive' }
  return { label: row.error_code || `${row.http_status}/${row.business_code}`, cls: 'inactive' }
}

const hasFilters = computed(() => Object.values(filters.value).some(v => String(v).trim() !== ''))

async function fetchPage(p = page.value) {
  loading.value = true
  page.value = p
  try {
    const data = await api.releaseLogs.list({
      page: p,
      limit: limit.value,
      subscription_id: filters.value.subscription_id.trim() || undefined,
      endpoint_id: filters.value.endpoint_id.trim() ? Number(filters.value.endpoint_id.trim()) : undefined,
      q: filters.value.q.trim() || undefined,
      http_status: filters.value.http_status ? Number(filters.value.http_status) : undefined,
      error_code: filters.value.error_code.trim() || undefined,
      delivered: filters.value.delivered === '' ? undefined : filters.value.delivered === 'true',
      agent_online: filters.value.agent_online === '' ? undefined : filters.value.agent_online === 'true',
      since: filters.value.since || undefined,
      until: filters.value.until || undefined,
    })
    items.value = data.items ?? []
    total.value = data.total ?? 0
    totalPages.value = data.total_pages ?? Math.ceil(total.value / limit.value)
  } catch (e) { toast?.((e as Error).message, 'error') } finally { loading.value = false }
}

async function fetchStats() {
  try {
    stats.value = await api.releaseLogs.stats({ since: filters.value.since || undefined, until: filters.value.until || undefined })
  } catch { /* ignore */ }
}

function onSearch() { fetchPage(1); fetchStats() }
function onReset() {
  filters.value = { subscription_id: '', endpoint_id: '', q: '', http_status: '', error_code: '', delivered: '', agent_online: '', since: '', until: '' }
  fetchPage(1); fetchStats()
}
function onLimitChange(v: number) {
  limit.value = v
  fetchPage(1)
}
async function openDetail(row: ServiceReleaseLog) {
  try {
    detail.value = await api.releaseLogs.get(row.id)
    showDetail.value = true
  } catch {
    detail.value = row
    showDetail.value = true
  }
  // 放行日志的 delivered 只代表 Noder 置 active，Mall 签收看 webhook_events。
  const subId = (detail.value?.subscription_id || row.subscription_id || '').trim()
  if (!subId) {
    detailWebhooks.value = []
    return
  }
  detailWebhookLoading.value = true
  try {
    const data = await api.webhookEvents.list({ subscription_id: subId, limit: 20 })
    detailWebhooks.value = data.items ?? []
  } catch {
    detailWebhooks.value = []
  } finally {
    detailWebhookLoading.value = false
  }
}

async function retryDetailWebhook(ev: WebhookEvent) {
  retryingWebhookId.value = ev.id
  try {
    await api.webhookEvents.retry(ev.id)
    toast?.(t('webhooks.retryQueued', { id: ev.event_id }), 'info')
    if (detail.value?.subscription_id) {
      const data = await api.webhookEvents.list({ subscription_id: detail.value.subscription_id, limit: 20 })
      detailWebhooks.value = data.items ?? []
    }
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    retryingWebhookId.value = null
  }
}
async function copyId(v: string) {
  const ok = await copyText(v)
  toast?.(ok ? t('releaseLogs.copySuccess') : t('releaseLogs.copyFailed'), ok ? 'info' : 'error')
}

// Mall 请求审计 tab：/api/service/* 全量 HTTP 记录
const ritems = ref<ServiceRequestLog[]>([])
const rtotal = ref(0)
const rpage = ref(1)
const rlimit = ref(20)
const rtotalPages = ref(0)
const rstats = ref<ServiceRequestLogStats | null>(null)
const rfilters = ref({ route: '', resource: '', http_status: '', request_id: '', since: '', until: '' })
const rexpandedId = ref<number | null>(null)
const rcolCount = 9

function toggleRequestExpand(id: number) {
  rexpandedId.value = rexpandedId.value === id ? null : id
}

function prettyBody(body?: string | null) {
  if (!body) return ''
  try {
    return JSON.stringify(JSON.parse(body), null, 2)
  } catch {
    return body
  }
}

async function fetchRequestPage(p = rpage.value) {
  loading.value = true
  rpage.value = p
  try {
    const data = await api.requestLogs.list({
      page: p,
      limit: rlimit.value,
      route: rfilters.value.route.trim() || undefined,
      resource: rfilters.value.resource.trim() || undefined,
      http_status: rfilters.value.http_status.trim() ? Number(rfilters.value.http_status.trim()) : undefined,
      request_id: rfilters.value.request_id.trim() || undefined,
      since: rfilters.value.since || undefined,
      until: rfilters.value.until || undefined,
    })
    ritems.value = data.items ?? []
    rtotal.value = data.total ?? 0
    rtotalPages.value = data.total_pages ?? Math.ceil(rtotal.value / rlimit.value)
  } catch (e) { toast?.((e as Error).message, 'error') } finally { loading.value = false }
}

async function fetchRequestStats() {
  try {
    rstats.value = await api.requestLogs.stats({ since: rfilters.value.since || undefined, until: rfilters.value.until || undefined })
  } catch { /* ignore */ }
}

function onRequestSearch() { fetchRequestPage(1); fetchRequestStats() }
function onRequestReset() {
  rfilters.value = { route: '', resource: '', http_status: '', request_id: '', since: '', until: '' }
  fetchRequestPage(1); fetchRequestStats()
}

function reqStatusCls(s: number) {
  if (s >= 200 && s < 300) return 'text-emerald-500'
  if (s >= 500) return 'text-red-500 font-semibold'
  if (s >= 400) return 'text-amber-500 font-semibold'
  return ''
}

// debounce q input — mature UX
let qTimer: number | undefined
watch(() => filters.value.q, () => {
  window.clearTimeout(qTimer)
  qTimer = window.setTimeout(() => fetchPage(1), 380)
})

onMounted(() => { fetchPage(1); fetchStats(); fetchRequestPage(1); fetchRequestStats() })
</script>

<template>
  <section class="tab-content logs-tab">
    <div class="section-header">
      <div class="section-title">{{ t('releaseLogs.title') }} <span class="api-path">{{ logTab === 'requests' ? 'Noder · /api/admin/service-request-logs' : t('releaseLogs.apiPath') }}</span></div>
      <div class="section-actions">
        <span class="total-text">{{ t('releaseLogs.total', { total: logTab === 'requests' ? rtotal : total, totalPages: logTab === 'requests' ? rtotalPages : totalPages }) }}</span>
        <button class="btn btn-secondary btn-sm" @click="logTab === 'requests' ? onRequestSearch() : onSearch()">{{ t('releaseLogs.refresh') }}</button>
      </div>
    </div>

    <div class="inline-flex items-center gap-1 p-1 mb-4 rounded-[9px] border border-glass bg-soft backdrop-blur-md select-none" role="tablist" :aria-label="t('releaseLogs.title')">
      <button
        type="button"
        role="tab"
        :aria-selected="logTab === 'release'"
        @click="switchLogTab('release')"
        class="inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-[6px] text-xs font-semibold whitespace-nowrap transition-all duration-150 cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
        :class="logTab === 'release'
          ? 'bg-primary text-white shadow-xs'
          : 'text-muted hover:text-[var(--text-main)] hover:bg-[var(--bg-hover-weak)]'"
      >
        <span>{{ t('releaseLogs.tabRelease') }}</span>
      </button>

      <button
        type="button"
        role="tab"
        :aria-selected="logTab === 'requests'"
        @click="switchLogTab('requests')"
        class="inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-[6px] text-xs font-semibold whitespace-nowrap transition-all duration-150 cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
        :class="logTab === 'requests'
          ? 'bg-primary text-white shadow-xs'
          : 'text-muted hover:text-[var(--text-main)] hover:bg-[var(--bg-hover-weak)]'"
      >
        <span>{{ t('releaseLogs.tabRequests') }}</span>
        <span
          v-if="rtotal > 0"
          class="inline-flex items-center justify-center min-w-4.5 h-4.5 px-1.5 rounded-full text-[10px] font-bold leading-none tabular-nums"
          :class="logTab === 'requests' ? 'bg-[var(--on-primary-overlay)] text-white' : 'bg-[var(--bg-card)] text-muted'"
        >
          {{ rtotal }}
        </span>
      </button>
    </div>

    <!-- Stats header — dashboard best practice -->
    <div v-if="logTab === 'release' && stats" class="metrics-grid metrics-grid-flush">
      <div class="metric-card"><div class="metric-info"><h4>{{ t('releaseLogs.statsTotal') }}</h4><div class="value">{{ stats.total }}</div></div><div class="metric-icon icon-status">📊</div></div>
      <div class="metric-card"><div class="metric-info"><h4>{{ t('releaseLogs.statsSuccess') }}</h4><div class="value value-success">{{ stats.success }}</div></div><div class="metric-icon icon-node">✓</div></div>
      <div class="metric-card"><div class="metric-info"><h4>{{ t('releaseLogs.statsDelivered') }}</h4><div class="value">{{ stats.delivered }}</div></div><div class="metric-icon icon-user">🚀</div></div>
      <div class="metric-card"><div class="metric-info"><h4>{{ t('releaseLogs.statsBindingMissing') }}</h4><div class="value value-warning">{{ stats.binding_missing }}</div></div><div class="metric-icon icon-protocol">⚠</div></div>
    </div>

    <!-- Filters — fieldset + accessible labels, responsive grid -->
    <fieldset v-if="logTab === 'release'" class="filter-panel">
      <legend class="sr-only">{{ t('releaseLogs.filterLegend') }}</legend>
      <div class="filter-grid">
        <label class="filter-field">
          <span>{{ t('releaseLogs.filterSubscriptionId') }}</span>
          <input v-model="filters.subscription_id" class="form-control" :placeholder="t('releaseLogs.filterSubscriptionIdPlaceholder')" @keydown.enter="onSearch" />
        </label>
        <label class="filter-field">
          <span>{{ t('releaseLogs.filterEndpointId') }}</span>
          <input v-model="filters.endpoint_id" class="form-control" type="number" min="0" :placeholder="t('releaseLogs.filterEndpointIdPlaceholder')" @keydown.enter="onSearch" />
        </label>
        <label class="filter-field">
          <span>{{ t('releaseLogs.filterQuery') }}</span>
          <input v-model="filters.q" class="form-control" :placeholder="t('releaseLogs.filterQueryPlaceholder')" />
        </label>
        <label class="filter-field">
          <span>{{ t('releaseLogs.filterErrorCode') }}</span>
          <input v-model="filters.error_code" class="form-control" :placeholder="t('releaseLogs.filterErrorCodePlaceholder')" list="error-code-list" />
          <datalist id="error-code-list">
            <option value="BINDING_MISSING" />
            <option value="SUBSCRIPTION_NOT_FOUND" />
            <option value="ENDPOINT_NOT_FOUND" />
            <option value="SUBSCRIPTION_REVOKED" />
          </datalist>
        </label>
        <label class="filter-field">
          <span>{{ t('releaseLogs.filterHttpStatus') }}</span>
          <AppSelect
            v-model="filters.http_status"
            :options="httpStatusOptions"
            :aria-label="t('releaseLogs.filterHttpStatus')"
            class="w-full"
          />
        </label>
        <label class="filter-field">
          <span>{{ t('releaseLogs.filterDelivered') }}</span>
          <AppSelect
            v-model="filters.delivered"
            :options="deliveredOptions"
            :aria-label="t('releaseLogs.filterDelivered')"
            class="w-full"
          />
        </label>
        <label class="filter-field">
          <span>{{ t('releaseLogs.filterAgentOnline') }}</span>
          <AppSelect
            v-model="filters.agent_online"
            :options="agentOnlineOptions"
            :aria-label="t('releaseLogs.filterAgentOnline')"
            class="w-full"
          />
        </label>
        <label class="filter-field">
          <span>{{ t('releaseLogs.filterSince') }}</span>
          <input v-model="filters.since" class="form-control" type="date" />
        </label>
        <label class="filter-field">
          <span>{{ t('releaseLogs.filterUntil') }}</span>
          <input v-model="filters.until" class="form-control" type="date" />
        </label>
      </div>
      <div class="filter-actions">
        <button class="btn btn-primary btn-sm" @click="onSearch" :disabled="loading">{{ t('releaseLogs.btnSearch') }}</button>
        <button class="btn btn-secondary btn-sm" @click="onReset" :disabled="loading">{{ t('releaseLogs.btnReset') }}</button>
        <span v-if="hasFilters" class="filter-applied">{{ t('releaseLogs.filterApplied') }}</span>
      </div>
    </fieldset>

    <!-- 按订单交付（v3.1 场景 B）：采购录机后运维结单 -->
    <fieldset v-if="logTab === 'release'" class="filter-panel">
      <legend>按订单交付（采购后结单）</legend>
      <div class="filter-grid">
        <label class="filter-field"><span>订单号 externalOrderNo</span><input v-model="deliverForm.externalOrderNo" class="form-control" placeholder="ORD-..." /></label>
        <label class="filter-field"><span>用户 externalUserId</span><input v-model="deliverForm.externalUserId" class="form-control" placeholder="usr_..." /></label>
        <label class="filter-field"><span>端点 endpointId（编码/数字ID）</span><input v-model="deliverForm.endpointId" class="form-control" placeholder="ep-uk-01" /></label>
        <label class="filter-field"><span>时长（天）</span><input v-model="deliverForm.durationDays" class="form-control" type="number" min="1" /></label>
        <label class="filter-field"><span>流量（GB，0=不限）</span><input v-model="deliverForm.trafficGB" class="form-control" type="number" min="0" /></label>
      </div>
      <div class="filter-actions">
        <button class="btn btn-primary btn-sm" @click="onDeliverToOrder" :disabled="delivering">{{ delivering ? '交付中…' : '按订单交付' }}</button>
      </div>
    </fieldset>

    <!-- 按订阅放行：provision 后待交付的订阅，确认机器就绪后手动放行 -->
    <fieldset v-if="logTab === 'release'" class="filter-panel">
      <legend>按订阅放行（已有订阅）</legend>
      <div class="filter-grid">
        <label class="filter-field"><span>订阅ID / 订单号</span><input v-model="deliverByIdForm.subscriptionId" class="form-control" placeholder="sub_noder_... 或 ORD-..." @keyup.enter="onDeliverById" /></label>
      </div>
      <div class="filter-actions">
        <button class="btn btn-primary btn-sm" @click="onDeliverById" :disabled="deliveringById">{{ deliveringById ? '放行中…' : '按订阅放行' }}</button>
      </div>
    </fieldset>

    <!-- Table — semantic, scrollable, stable layout -->
    <div v-if="logTab === 'release'" class="table-container">
      <table class="data-table max-md:hidden" role="table" :aria-label="t('releaseLogs.title')">
        <thead>
          <tr>
            <th scope="col" class="col-id">{{ t('releaseLogs.colId') }}</th>
            <th scope="col" class="col-sub">{{ t('releaseLogs.colSubscriptionId') }}</th>
            <th scope="col" class="col-endpoint">{{ t('releaseLogs.colEndpoint') }}</th>
            <th scope="col" class="col-status">{{ t('releaseLogs.colStatus') }}</th>
            <th scope="col" class="col-narrow col-center">{{ t('releaseLogs.colDelivered') }}</th>
            <th scope="col" class="col-narrow col-center">{{ t('releaseLogs.colAgent') }}</th>
            <th scope="col" class="col-latency">{{ t('releaseLogs.colLatency') }}</th>
            <th scope="col" class="col-time">{{ t('releaseLogs.colTime') }}</th>
            <th scope="col" class="col-action">{{ t('releaseLogs.colAction') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="loading">
            <td colspan="9" class="state-cell">
              <span class="spinner spinner-inline"></span>
              {{ t('common.loading') }}
            </td>
          </tr>
          <tr v-else-if="!items.length">
            <td colspan="9" class="state-cell-lg">
              {{ t('releaseLogs.noLogs') }}{{ hasFilters ? t('releaseLogs.noLogsWithFilters') : '' }}
            </td>
          </tr>
          <tr v-for="row in items" :key="row.id">
            <td><code class="mono-id">{{ row.id }}</code></td>
            <td>
              <code class="mono-sub" :title="row.subscription_id">{{ row.subscription_id.slice(0,8) }}…</code>
              <button class="btn btn-secondary btn-sm copy-sub-btn" @click="copyId(row.subscription_id)" :aria-label="t('releaseLogs.copySubId')">⎘</button>
            </td>
            <td class="mono-endpoint">{{ row.endpoint_id || '-' }}</td>
            <td><span class="status-badge" :class="badgeFor(row).cls"><span class="status-dot"></span>{{ badgeFor(row).label }}</span><div v-if="row.error_code" class="error-code">{{ row.error_code }}</div></td>
            <td class="col-center"><span :class="row.delivered ? 'text-success' : 'text-muted'">{{ row.delivered ? t('releaseLogs.delivered') : t('releaseLogs.notDelivered') }}</span></td>
            <td class="col-center"><span :class="row.agent_online ? 'text-success' : 'text-muted'">{{ row.agent_online ? t('releaseLogs.online') : t('releaseLogs.offline') }}</span></td>
            <td class="muted-sm">{{ row.latency_ms }}ms</td>
            <td class="muted-xs"><time :datetime="row.created_at">{{ formatTime(row.created_at) }}</time></td>
            <td><button class="btn btn-secondary btn-sm" @click="openDetail(row)">{{ t('releaseLogs.btnDetail') }}</button></td>
          </tr>
        </tbody>
      </table>
      <!-- 移动端卡片 (<768px) -->
      <div class="md:hidden p-3 flex flex-col gap-3">
        <div v-if="loading" class="text-center p-6 text-sm text-muted"><span class="spinner spinner-inline"></span>{{ t('common.loading') }}</div>
        <div v-else-if="!items.length" class="text-center p-6 text-sm text-muted">{{ t('releaseLogs.noLogs') }}{{ hasFilters ? t('releaseLogs.noLogsWithFilters') : '' }}</div>
        <div v-for="row in items" :key="'card-' + row.id" class="rounded-xl border border-glass bg-card p-3.5 flex flex-col gap-2">
          <div class="flex items-start justify-between gap-2">
            <span class="status-badge" :class="badgeFor(row).cls"><span class="status-dot"></span>{{ badgeFor(row).label }}</span>
            <code class="mono-id text-muted shrink-0">#{{ row.id }}</code>
          </div>
          <div v-if="row.error_code" class="text-xs text-muted break-all">{{ row.error_code }}</div>
          <div class="flex flex-col gap-1 text-sm">
            <div class="flex justify-between gap-2 items-center"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.colSubscriptionId') }}</span><span class="flex items-center gap-1.5 min-w-0"><code class="mono-sub truncate" :title="row.subscription_id">{{ row.subscription_id.slice(0,8) }}…</code><button class="btn btn-secondary btn-sm copy-sub-btn" @click="copyId(row.subscription_id)" :aria-label="t('releaseLogs.copySubId')">⎘</button></span></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.colEndpoint') }}</span><span class="mono-endpoint break-all text-right min-w-0">{{ row.endpoint_id || '-' }}</span></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.colDelivered') }}</span><span :class="row.delivered ? 'text-success' : 'text-muted'">{{ row.delivered ? t('releaseLogs.delivered') : t('releaseLogs.notDelivered') }}</span></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.colAgent') }}</span><span :class="row.agent_online ? 'text-success' : 'text-muted'">{{ row.agent_online ? t('releaseLogs.online') : t('releaseLogs.offline') }}</span></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.colLatency') }}</span><span class="muted-sm">{{ row.latency_ms }}ms</span></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.colTime') }}</span><time class="muted-xs break-all text-right min-w-0" :datetime="row.created_at">{{ formatTime(row.created_at) }}</time></div>
          </div>
          <div class="border-t border-glass pt-2.5">
            <button class="btn btn-secondary btn-sm" @click="openDetail(row)">{{ t('releaseLogs.btnDetail') }}</button>
          </div>
        </div>
      </div>
    </div>

    <!-- Pagination — mature: page numbers, limit selector, prev/next -->
    <div v-if="logTab === 'release'" class="pagination-bar">
      <div class="pagination-info">{{ t('releaseLogs.pageInfo', { page, totalPages }) }}
        <AppSelect
          :model-value="limit"
          :options="limitOptions"
          size="compact"
          class="w-[72px] align-middle"
          @update:model-value="onLimitChange"
        />
      </div>
      <div class="pagination-actions">
        <button class="btn btn-secondary btn-sm" :disabled="page<=1 || loading" @click="fetchPage(page-1)">{{ t('releaseLogs.btnPrev') }}</button>
        <span class="page-text">{{ page }} / {{ totalPages || 1 }}</span>
        <button class="btn btn-secondary btn-sm" :disabled="page>=totalPages || loading" @click="fetchPage(page+1)">{{ t('releaseLogs.btnNext') }}</button>
      </div>
    </div>
    <!-- Mall 请求审计 tab：/api/service/* 全量 HTTP 记录 -->
    <template v-if="logTab === 'requests'">
      <div v-if="rstats" class="flex flex-wrap gap-2 mb-3 text-sm">
        <span class="px-2 py-1 rounded-md border border-glass">{{ t('releaseLogs.reqStatsTotal', { n: rstats.total }) }}</span>
        <span class="px-2 py-1 rounded-md border border-glass text-emerald-500">2xx {{ rstats.success_2xx }}</span>
        <span class="px-2 py-1 rounded-md border border-glass text-amber-500">4xx {{ rstats.client_4xx }}</span>
        <span class="px-2 py-1 rounded-md border border-glass text-red-500">5xx {{ rstats.server_5xx }}</span>
      </div>

      <fieldset class="filter-panel">
        <legend class="sr-only">{{ t('releaseLogs.reqFilterLegend') }}</legend>
        <div class="filter-grid">
          <label class="filter-field">
            <span>{{ t('releaseLogs.reqRoute') }}</span>
            <input v-model="rfilters.route" class="form-control" :placeholder="t('releaseLogs.reqRoutePlaceholder')" @keydown.enter="onRequestSearch" />
          </label>
          <label class="filter-field">
            <span>{{ t('releaseLogs.reqResource') }}</span>
            <input v-model="rfilters.resource" class="form-control" :placeholder="t('releaseLogs.reqResourcePlaceholder')" @keydown.enter="onRequestSearch" />
          </label>
          <label class="filter-field">
            <span>{{ t('releaseLogs.reqStatus') }}</span>
            <input v-model="rfilters.http_status" class="form-control" :placeholder="t('releaseLogs.reqStatusPlaceholder')" @keydown.enter="onRequestSearch" />
          </label>
          <label class="filter-field">
            <span>{{ t('releaseLogs.reqRequestId') }}</span>
            <input v-model="rfilters.request_id" class="form-control mono" placeholder="req_…" @keydown.enter="onRequestSearch" />
          </label>
          <label class="filter-field">
            <span>{{ t('releaseLogs.filterSince') }}</span>
            <input v-model="rfilters.since" class="form-control" type="date" />
          </label>
          <label class="filter-field">
            <span>{{ t('releaseLogs.filterUntil') }}</span>
            <input v-model="rfilters.until" class="form-control" type="date" />
          </label>
        </div>
        <div class="filter-actions">
          <button class="btn btn-primary btn-sm" @click="onRequestSearch" :disabled="loading">{{ t('releaseLogs.btnSearch') }}</button>
          <button class="btn btn-secondary btn-sm" @click="onRequestReset" :disabled="loading">{{ t('releaseLogs.btnReset') }}</button>
        </div>
      </fieldset>

      <div class="table-container">
        <table class="data-table max-md:hidden" role="table" :aria-label="t('releaseLogs.tabRequests')">
          <thead>
            <tr>
              <th scope="col" class="col-id">{{ t('releaseLogs.reqColId') }}</th>
              <th scope="col">{{ t('releaseLogs.reqColMethod') }}</th>
              <th scope="col">{{ t('releaseLogs.reqColRoute') }}</th>
              <th scope="col">{{ t('releaseLogs.reqColResource') }}</th>
              <th scope="col" class="col-status">{{ t('releaseLogs.reqColStatus') }}</th>
              <th scope="col">{{ t('releaseLogs.reqColCaller') }}</th>
              <th scope="col" class="col-latency">{{ t('releaseLogs.colLatency') }}</th>
              <th scope="col" class="col-time">{{ t('releaseLogs.colTime') }}</th>
              <th scope="col">{{ t('requestLogs.colActions') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-if="loading">
              <td :colspan="rcolCount" class="state-cell">
                <span class="spinner spinner-inline"></span>
                {{ t('common.loading') }}
              </td>
            </tr>
            <tr v-else-if="!ritems.length">
              <td :colspan="rcolCount" class="state-cell-lg">{{ t('releaseLogs.reqEmpty') }}</td>
            </tr>
            <template v-for="row in ritems" :key="row.id">
              <tr>
                <td><code class="mono-id">{{ row.id }}</code></td>
                <td><code class="mono-id">{{ row.method }}</code></td>
                <td class="mono" :title="row.route">{{ row.route }}</td>
                <td class="mono" :title="row.resource || ''">{{ row.resource || '-' }}</td>
                <td><span :class="reqStatusCls(row.http_status)">{{ row.http_status }}</span></td>
                <td class="mono" :title="row.request_id || ''">{{ row.caller_ip }}</td>
                <td class="muted-sm">{{ row.latency_ms }}ms</td>
                <td class="muted-xs"><time :datetime="row.created_at">{{ formatTime(row.created_at) }}</time></td>
                <td>
                  <button class="btn btn-secondary btn-sm !px-1.5 !py-0.5" @click="toggleRequestExpand(row.id)" :aria-expanded="rexpandedId === row.id">
                    {{ rexpandedId === row.id ? t('requestLogs.hideBody') : t('requestLogs.showBody') }}
                  </button>
                </td>
              </tr>
              <tr v-if="rexpandedId === row.id">
                <td :colspan="rcolCount" class="!p-0">
                  <div class="px-4 py-3 bg-[var(--bg-soft)] border-t border-glass text-xs">
                    <div class="grid gap-3 md:grid-cols-2">
                      <div>
                        <div class="font-semibold mb-1 text-muted">{{ t('requestLogs.requestBody') }}</div>
                        <pre v-if="row.request_body" class="m-0 p-2 rounded-md bg-[var(--bg-card)] border border-glass overflow-auto max-h-64 whitespace-pre-wrap break-all font-mono text-[11px]">{{ prettyBody(row.request_body) }}</pre>
                        <div v-else class="text-muted">{{ t('requestLogs.noBody') }}</div>
                      </div>
                      <div>
                        <div class="font-semibold mb-1 text-muted">{{ t('requestLogs.responseBody') }}</div>
                        <pre v-if="row.response_body" class="m-0 p-2 rounded-md bg-[var(--bg-card)] border border-glass overflow-auto max-h-64 whitespace-pre-wrap break-all font-mono text-[11px]">{{ prettyBody(row.response_body) }}</pre>
                        <div v-else class="text-muted">{{ t('requestLogs.noBody') }}</div>
                      </div>
                    </div>
                  </div>
                </td>
              </tr>
            </template>
          </tbody>
        </table>
        <!-- 移动端卡片 (<768px)：body 在卡内纵向展开 -->
        <div class="md:hidden p-3 flex flex-col gap-3">
          <div v-if="loading" class="text-center p-6 text-sm text-muted"><span class="spinner spinner-inline"></span>{{ t('common.loading') }}</div>
          <div v-else-if="!ritems.length" class="text-center p-6 text-sm text-muted">{{ t('releaseLogs.reqEmpty') }}</div>
          <div v-for="row in ritems" :key="'rcard-' + row.id" class="rounded-xl border border-glass bg-card p-3.5 flex flex-col gap-2">
            <div class="flex items-center justify-between gap-2">
              <span class="flex items-center gap-2 min-w-0"><code class="font-mono text-sm font-semibold">{{ row.method }}</code><span :class="reqStatusCls(row.http_status)">{{ row.http_status }}</span></span>
              <code class="mono-id text-muted shrink-0">#{{ row.id }}</code>
            </div>
            <div class="flex flex-col gap-1 text-sm">
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.reqColRoute') }}</span><code class="font-mono text-xs break-all text-right min-w-0" :title="row.route">{{ row.route }}</code></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.reqColResource') }}</span><code class="font-mono text-xs break-all text-right min-w-0" :title="row.resource || ''">{{ row.resource || '-' }}</code></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.reqColCaller') }}</span><code class="font-mono text-xs break-all text-right min-w-0" :title="row.request_id || ''">{{ row.caller_ip }}</code></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.colLatency') }}</span><span class="muted-sm">{{ row.latency_ms }}ms</span></div>
              <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('releaseLogs.colTime') }}</span><time class="muted-xs break-all text-right min-w-0" :datetime="row.created_at">{{ formatTime(row.created_at) }}</time></div>
            </div>
            <div class="border-t border-glass pt-2.5">
              <button class="btn btn-secondary btn-sm" @click="toggleRequestExpand(row.id)" :aria-expanded="rexpandedId === row.id">
                {{ rexpandedId === row.id ? t('requestLogs.hideBody') : t('requestLogs.showBody') }}
              </button>
            </div>
            <div v-if="rexpandedId === row.id" class="rounded-md bg-[var(--bg-soft)] border border-glass p-3 flex flex-col gap-3 text-xs">
              <div>
                <div class="font-semibold mb-1 text-muted">{{ t('requestLogs.requestBody') }}</div>
                <pre v-if="row.request_body" class="m-0 p-2 rounded-md bg-[var(--bg-card)] border border-glass overflow-auto max-h-64 whitespace-pre-wrap break-all font-mono text-[11px]">{{ prettyBody(row.request_body) }}</pre>
                <div v-else class="text-muted">{{ t('requestLogs.noBody') }}</div>
              </div>
              <div>
                <div class="font-semibold mb-1 text-muted">{{ t('requestLogs.responseBody') }}</div>
                <pre v-if="row.response_body" class="m-0 p-2 rounded-md bg-[var(--bg-card)] border border-glass overflow-auto max-h-64 whitespace-pre-wrap break-all font-mono text-[11px]">{{ prettyBody(row.response_body) }}</pre>
                <div v-else class="text-muted">{{ t('requestLogs.noBody') }}</div>
              </div>
            </div>
          </div>
        </div>
      </div>

      <div class="pagination-bar">
        <div class="pagination-info">{{ t('releaseLogs.pageInfo', { page: rpage, totalPages: rtotalPages }) }}</div>
        <div class="pagination-actions">
          <button class="btn btn-secondary btn-sm" :disabled="rpage<=1 || loading" @click="fetchRequestPage(rpage-1)">{{ t('releaseLogs.btnPrev') }}</button>
          <span class="page-text">{{ rpage }} / {{ rtotalPages || 1 }}</span>
          <button class="btn btn-secondary btn-sm" :disabled="rpage>=rtotalPages || loading" @click="fetchRequestPage(rpage+1)">{{ t('releaseLogs.btnNext') }}</button>
        </div>
      </div>
    </template>
  </section>

  <!-- Detail — native dialog pattern via overlay -->
  <div class="modal-overlay" :class="{active: showDetail}" @mousedown.self="showDetail=false" role="dialog" aria-modal="true">
    <div class="modal modal-detail">
      <div class="modal-header">
        <div class="modal-title">{{ t('releaseLogs.detailTitle', { id: detail?.id }) }}</div>
        <button class="modal-close" @click="showDetail=false" :aria-label="t('common.close')">&times;</button>
      </div>
      <div v-if="detail" class="detail-grid">
        <div class="detail-row"><span class="detail-label">{{ t('releaseLogs.detailSubId') }}</span><code class="detail-code">{{ detail.subscription_id }}</code></div>
        <div class="detail-row"><span class="detail-label">{{ t('releaseLogs.detailEndpoint') }}</span><span>{{ detail.endpoint_id }} / {{ detail.credential_id || '-' }}</span></div>
        <div class="detail-row"><span class="detail-label">{{ t('releaseLogs.detailExternalRef') }}</span><span>{{ detail.external_ref || '-' }}</span></div>
        <div class="detail-row"><span class="detail-label">{{ t('releaseLogs.detailCaller') }}</span><span>{{ detail.caller_ip }} · {{ detail.request_id || '-' }}</span></div>
        <div class="detail-row"><span class="detail-label">{{ t('releaseLogs.detailResult') }}</span><span>HTTP {{ detail.http_status }} / 业务 {{ detail.business_code }} · {{ detail.error_code || t('releaseLogs.ok') }} · {{ detail.delivered ? t('releaseLogs.delivered') : t('releaseLogs.notDelivered') }} · Agent {{ detail.agent_online ? t('releaseLogs.online') : t('releaseLogs.offline') }} · {{ detail.deployment_count }} {{ t('releaseLogs.detailDeployments') }}</span></div>
        <div class="detail-row"><span class="detail-label">{{ t('releaseLogs.detailMessage') }}</span><span class="detail-message">{{ detail.message || '-' }}</span></div>
        <div class="detail-row"><span class="detail-label">{{ t('releaseLogs.detailTime') }}</span><span><time :datetime="detail.created_at">{{ formatTime(detail.created_at) }}</time> · {{ detail.latency_ms }}ms</span></div>
        <div class="detail-row"><span class="detail-label">{{ t('webhooks.title') }}</span>
          <span v-if="detailWebhookLoading" class="detail-message">loading…</span>
          <span v-else-if="!detailWebhooks.length" class="detail-message">- {{ t('webhooks.empty') }}</span>
          <span v-else class="webhook-list">
            <span v-for="ev in detailWebhooks" :key="ev.id" class="webhook-row">
              <code>{{ ev.event_type }} · {{ ev.status }}#{{ ev.attempts }}</code>
              <span class="webhook-err" :title="ev.last_error || ''">{{ ev.last_error || '' }}</span>
              <button v-if="ev.status === 'retry' || ev.status === 'failed'" class="btn btn-secondary btn-sm" :disabled="retryingWebhookId === ev.id" @click="retryDetailWebhook(ev)">{{ t('webhooks.retry') }}</button>
            </span>
          </span>
        </div>
        <div class="detail-actions"><button class="btn btn-secondary btn-sm" @click="detail && copyId(detail.subscription_id)">{{ t('releaseLogs.copySubId') }}</button> <button class="btn btn-primary btn-sm" @click="showDetail=false">{{ t('releaseLogs.btnClose') }}</button></div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.filter-panel{
  margin:12px 0 16px;
  border:1px solid var(--border-glass);
  border-radius:12px;
  padding:14px;
  background:var(--bg-card);
  backdrop-filter:blur(8px);
}
.filter-grid{
  display:grid;
  grid-template-columns:repeat(auto-fit,minmax(180px,1fr));
  gap:10px 12px;
}
.filter-field{ display:flex; flex-direction:column; gap:6px; }
.filter-field span{ font-size:0.72rem; color:var(--text-muted); font-weight:600; }
.filter-actions{ display:flex; gap:8px; align-items:center; margin-top:12px; flex-wrap:wrap; }
.pagination-bar{
  display:flex; justify-content:space-between; align-items:center;
  margin-top:12px; flex-wrap:wrap; gap:10px;
  font-size:0.85rem;
}
.pagination-actions{ display:flex; gap:8px; align-items:center; }
.sr-only{ position:absolute; width:1px; height:1px; padding:0; margin:-1px; overflow:hidden; clip:rect(0,0,0,0); white-space:nowrap; border:0; }

.logs-tab {
  display: block;
}
.api-path {
  font-weight: 400;
  color: var(--text-muted);
  font-size: 0.82rem;
  margin-left: 8px;
}
.total-text {
  font-size: 0.78rem;
  color: var(--text-muted);
}
.metrics-grid-flush {
  margin-top: 0;
}
.value-success {
  color: var(--accent-emerald);
}
.value-warning {
  color: var(--accent-amber);
}
.filter-applied {
  font-size: 0.75rem;
  color: var(--accent-amber);
}
.col-id { min-width: 78px; }
.col-sub { min-width: 160px; }
.col-endpoint { width: 84px; }
.col-status { width: 92px; }
.col-narrow { width: 72px; }
.col-center { text-align: center; }
.col-latency { width: 88px; }
.col-time { min-width: 150px; }
.col-action { width: 88px; }
.state-cell {
  text-align: center;
  padding: 28px;
  color: var(--text-muted);
}
.state-cell-lg {
  text-align: center;
  padding: 36px;
  color: var(--text-muted);
}
.spinner-inline {
  display: inline-block;
  width: 18px;
  height: 18px;
  border: 2px solid var(--bg-soft);
  border-top-color: var(--primary);
  border-radius: 50%;
  animation: spin 0.7s linear infinite;
  vertical-align: middle;
  margin-right: 8px;
}
.mono-id { font-size: 0.75rem; }
.mono-sub {
  font-size: 0.72rem;
  word-break: break-all;
}
.copy-sub-btn {
  margin-left: 6px;
  padding: 2px 6px;
}
.mono-endpoint {
  font-family: var(--font-mono);
  font-size: 0.78rem;
}
.error-code {
  font-size: 0.68rem;
  color: var(--text-muted);
  margin-top: 2px;
  overflow-wrap: anywhere;
}
.text-success { color: var(--accent-emerald); }
.text-muted { color: var(--text-muted); }
.muted-sm {
  font-size: 0.78rem;
  color: var(--text-muted);
}
.muted-xs {
  font-size: 0.75rem;
  color: var(--text-muted);
}
.page-text {
  font-size: 0.78rem;
  color: var(--text-muted);
}
.modal-detail { max-width: 640px; }
.detail-grid {
  padding: 4px 0 8px;
  display: grid;
  gap: 10px;
  font-size: 0.85rem;
}
.detail-row {
  display: grid;
  grid-template-columns: 110px 1fr;
  gap: 6px;
}
@media (max-width: 520px) {
  .detail-row {
    grid-template-columns: 1fr;
    gap: 2px;
  }
}
.detail-label { color: var(--text-muted); }
/* 值域长串（错误码/subId）必须可断行，否则单行顶出弹窗右沿 */
.detail-row > span:last-child,
.detail-row > code {
  min-width: 0;
  overflow-wrap: anywhere;
}
.detail-code { word-break: break-all; }
.detail-message {
  word-break: break-all;
  color: var(--text-muted);
}
.detail-actions {
  text-align: right;
  margin-top: 8px;
}
.webhook-list { display: flex; flex-direction: column; gap: 6px; }
.webhook-row { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; font-size: 0.78rem; }
.webhook-row code { font-size: 0.72rem; }
.webhook-err { color: var(--accent-amber); font-size: 0.72rem; word-break: break-all; }
</style>
