<script setup lang="ts">
import { computed, inject, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { RequestLog, RequestLogPage, RequestLogStats } from '../types'
import { copyText } from '../utils'
import { ToastKey } from '../injectionKeys'
import AppSelect, { type AppSelectOption } from '../components/AppSelect.vue'

const { t } = useI18n()
const toast = inject(ToastKey)

type LogTab = 'mall' | 'agent' | 'noder'
const logTab = ref<LogTab>('mall')

function switchLogTab(next: LogTab) {
  if (logTab.value === next) return
  logTab.value = next
  fetchPage(1)
  fetchStats()
}

const loading = ref(false)
const items = ref<RequestLog[]>([])
const total = ref(0)
const page = ref(1)
const limit = ref(20)
const totalPages = ref(0)

const stats = ref<RequestLogStats | null>(null)
const expandedId = ref<number | null>(null)

const colCount = computed(() => (logTab.value === 'mall' ? 9 : 11))

// Filters — synced to query params
const filters = ref({
  source: '',
  direction: '',
  method: '',
  route: '',
  resource: '',
  http_status: '',
  request_id: '',
  since: '',
  until: '',
})

const sourceOptions = computed<AppSelectOption<string>[]>(() => [
  { value: '', label: t('requestLogs.filterSourceAll') },
  { value: 'mall', label: t('requestLogs.filterSourceMall') },
  { value: 'agent', label: t('requestLogs.filterSourceAgent') },
  { value: 'noder', label: t('requestLogs.filterSourceNoder') },
])
const directionOptions = computed<AppSelectOption<string>[]>(() => [
  { value: '', label: t('requestLogs.filterDirectionAll') },
  { value: 'inbound', label: t('requestLogs.filterDirectionInbound') },
  { value: 'outbound', label: t('requestLogs.filterDirectionOutbound') },
])
const limitOptions: AppSelectOption<number>[] = [
  { value: 20, label: '20' },
  { value: 50, label: '50' },
  { value: 100, label: '100' },
]

function currentSource() {
  if (logTab.value === 'mall') return 'mall'
  if (logTab.value === 'agent') return 'agent'
  return 'noder'
}

function currentDirection() {
  if (logTab.value === 'noder') return 'outbound'
  return 'inbound'
}

function formatTime(v?: string | null) {
  if (!v) return '-'
  try { return new Date(v).toLocaleString() } catch { return v }
}

function sourceLabel(s: string) {
  return t(`requestLogs.source${s.charAt(0).toUpperCase() + s.slice(1)}`)
}
function dirLabel(d: string) {
  return t(`requestLogs.dir${d.charAt(0).toUpperCase() + d.slice(1)}`)
}

function statusCls(s: number) {
  if (s >= 200 && s < 300) return 'text-emerald-500'
  if (s >= 500) return 'text-red-500 font-semibold'
  if (s >= 400) return 'text-amber-500 font-semibold'
  return ''
}

const hasFilters = computed(() =>
  Object.values(filters.value).some(v => String(v).trim() !== ''),
)

async function fetchPage(p = page.value) {
  loading.value = true
  page.value = p
  try {
    const params: Record<string, string> = {
      page: String(p),
      limit: String(limit.value),
      source: currentSource(),
      direction: currentDirection(),
    }
    if (filters.value.method.trim()) params.method = filters.value.method.trim()
    if (filters.value.route.trim()) params.route = filters.value.route.trim()
    if (filters.value.resource.trim()) params.resource = filters.value.resource.trim()
    if (filters.value.http_status.trim()) params.http_status = filters.value.http_status.trim()
    if (filters.value.request_id.trim()) params.request_id = filters.value.request_id.trim()
    if (filters.value.since.trim()) params.since = filters.value.since.trim()
    if (filters.value.until.trim()) params.until = filters.value.until.trim()

    // Mall 入站复用 service_request_logs 接口；Agent/Noder 用统一 request-logs 接口。
    const data =
      logTab.value === 'mall'
        ? await api.requestLogs.list({
            page: p,
            limit: limit.value,
            route: filters.value.route.trim() || undefined,
            resource: filters.value.resource.trim() || undefined,
            http_status: filters.value.http_status.trim() ? Number(filters.value.http_status.trim()) : undefined,
            request_id: filters.value.request_id.trim() || undefined,
            since: filters.value.since || undefined,
            until: filters.value.until || undefined,
          })
        : await api.unifiedLogs.list({
            page: p,
            limit: limit.value,
            source: currentSource(),
            direction: currentDirection(),
            method: filters.value.method.trim() || undefined,
            route: filters.value.route.trim() || undefined,
            resource: filters.value.resource.trim() || undefined,
            http_status: filters.value.http_status.trim() ? Number(filters.value.http_status.trim()) : undefined,
            request_id: filters.value.request_id.trim() || undefined,
            since: filters.value.since || undefined,
            until: filters.value.until || undefined,
          })

    items.value = (data as RequestLogPage).items ?? []
    total.value = (data as RequestLogPage).total ?? 0
    totalPages.value = (data as RequestLogPage).total_pages ?? Math.ceil(total.value / limit.value)
  } catch (e) { toast?.((e as Error).message, 'error') } finally { loading.value = false }
}

async function fetchStats() {
  try {
    if (logTab.value === 'mall') {
      stats.value = await api.requestLogs.stats({
        since: filters.value.since || undefined,
        until: filters.value.until || undefined,
      }) as unknown as RequestLogStats
    } else {
      stats.value = await api.unifiedLogs.stats({
        since: filters.value.since || undefined,
        until: filters.value.until || undefined,
      })
    }
  } catch { /* ignore */ }
}

function onSearch() { fetchPage(1); fetchStats() }
function onReset() {
  filters.value = { source: '', direction: '', method: '', route: '', resource: '', http_status: '', request_id: '', since: '', until: '' }
  fetchPage(1); fetchStats()
}
function onLimitChange(v: number) {
  limit.value = v
  fetchPage(1)
}
async function copyId(v: string) {
  const ok = await copyText(v)
  toast?.(ok ? t('requestLogs.copySuccess') : t('requestLogs.copyFailed'), ok ? 'info' : 'error')
}

function toggleExpand(id: number) {
  expandedId.value = expandedId.value === id ? null : id
}

function prettyBody(body?: string | null) {
  if (!body) return ''
  try {
    return JSON.stringify(JSON.parse(body), null, 2)
  } catch {
    return body
  }
}

function hasBody(row: RequestLog) {
  return !!(row.request_body || row.response_body)
}

// debounce route input
let routeTimer: number | undefined
watch(() => filters.value.route, () => {
  window.clearTimeout(routeTimer)
  routeTimer = window.setTimeout(() => fetchPage(1), 380)
})

onMounted(() => { fetchPage(1); fetchStats() })
</script>

<template>
  <section class="tab-content logs-tab">
    <div class="section-header">
      <div class="section-title">{{ t('requestLogs.title') }} <span class="font-normal text-muted text-[0.82rem] ml-2">{{ t('requestLogs.apiPath') }}</span></div>
      <div class="flex gap-3 items-center flex-wrap">
        <span class="text-[0.78rem] text-muted">{{ t('requestLogs.total', { total, totalPages }) }}</span>
        <button class="btn btn-secondary btn-sm" @click="onSearch">{{ t('releaseLogs.refresh') }}</button>
      </div>
    </div>

    <div class="inline-flex max-w-full overflow-x-auto items-center gap-1 p-1 mb-4 rounded-[9px] border border-glass bg-soft backdrop-blur-md select-none" role="tablist" :aria-label="t('requestLogs.title')">
      <button
        type="button"
        role="tab"
        :aria-selected="logTab === 'mall'"
        @click="switchLogTab('mall')"
        class="inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-[6px] text-xs font-semibold whitespace-nowrap transition-all duration-150 cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
        :class="logTab === 'mall'
          ? 'bg-primary text-white shadow-xs'
          : 'text-muted hover:text-[var(--text-main)] hover:bg-[var(--bg-hover-weak)]'"
      >
        <span>{{ t('requestLogs.tabMall') }}</span>
        <span
          v-if="total > 0 && logTab === 'mall'"
          class="inline-flex items-center justify-center min-w-4.5 h-4.5 px-1.5 rounded-full text-[10px] font-bold leading-none tabular-nums bg-[var(--on-primary-overlay)] text-white"
        >
          {{ total }}
        </span>
      </button>

      <button
        type="button"
        role="tab"
        :aria-selected="logTab === 'agent'"
        @click="switchLogTab('agent')"
        class="inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-[6px] text-xs font-semibold whitespace-nowrap transition-all duration-150 cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
        :class="logTab === 'agent'
          ? 'bg-primary text-white shadow-xs'
          : 'text-muted hover:text-[var(--text-main)] hover:bg-[var(--bg-hover-weak)]'"
      >
        <span>{{ t('requestLogs.tabAgent') }}</span>
        <span
          v-if="total > 0 && logTab === 'agent'"
          class="inline-flex items-center justify-center min-w-4.5 h-4.5 px-1.5 rounded-full text-[10px] font-bold leading-none tabular-nums bg-[var(--on-primary-overlay)] text-white"
        >
          {{ total }}
        </span>
      </button>

      <button
        type="button"
        role="tab"
        :aria-selected="logTab === 'noder'"
        @click="switchLogTab('noder')"
        class="inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-[6px] text-xs font-semibold whitespace-nowrap transition-all duration-150 cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary"
        :class="logTab === 'noder'
          ? 'bg-primary text-white shadow-xs'
          : 'text-muted hover:text-[var(--text-main)] hover:bg-[var(--bg-hover-weak)]'"
      >
        <span>{{ t('requestLogs.tabNoder') }}</span>
        <span
          v-if="total > 0 && logTab === 'noder'"
          class="inline-flex items-center justify-center min-w-4.5 h-4.5 px-1.5 rounded-full text-[10px] font-bold leading-none tabular-nums bg-[var(--on-primary-overlay)] text-white"
        >
          {{ total }}
        </span>
      </button>
    </div>

    <!-- Stats header -->
    <div v-if="stats" class="flex flex-wrap gap-2 mb-3 text-sm">
      <span class="px-2 py-1 rounded-md border border-glass">{{ t('requestLogs.statsTotal', { n: stats.total }) }}</span>
      <span class="px-2 py-1 rounded-md border border-glass text-emerald-500">{{ t('requestLogs.statsSuccess') }} {{ stats.success_2xx }}</span>
      <span class="px-2 py-1 rounded-md border border-glass text-amber-500">{{ t('requestLogs.statsClient') }} {{ stats.client_4xx }}</span>
      <span class="px-2 py-1 rounded-md border border-glass text-red-500">{{ t('requestLogs.statsServer') }} {{ stats.server_5xx }}</span>
      <span v-if="logTab !== 'mall'" class="px-2 py-1 rounded-md border border-glass">
        {{ t('requestLogs.statsMallIn') }} {{ stats.mall_in }}
      </span>
      <span v-if="logTab === 'agent'" class="px-2 py-1 rounded-md border border-glass">
        {{ t('requestLogs.statsAgentIn') }} {{ stats.agent_in }}
      </span>
      <span v-if="logTab === 'noder'" class="px-2 py-1 rounded-md border border-glass">
        {{ t('requestLogs.statsNoderOut') }} {{ stats.noder_out }}
      </span>
    </div>

    <!-- Filters -->
    <fieldset class="my-3 mb-4 rounded-xl border border-glass bg-[var(--bg-card)] p-3.5 backdrop-blur-[8px]">
      <legend class="sr-only">{{ t('requestLogs.filterLegend') }}</legend>
      <div class="grid grid-cols-[repeat(auto-fit,minmax(180px,1fr))] gap-x-3 gap-y-2.5">
        <label class="flex flex-col gap-1.5" v-if="logTab !== 'mall'">
          <span class="text-[0.72rem] text-muted font-semibold">{{ t('requestLogs.filterSource') }}</span>
          <AppSelect
            v-model="filters.source"
            :options="sourceOptions"
            :aria-label="t('requestLogs.filterSource')"
            class="w-full"
          />
        </label>
        <label class="flex flex-col gap-1.5" v-if="logTab !== 'mall'">
          <span class="text-[0.72rem] text-muted font-semibold">{{ t('requestLogs.filterDirection') }}</span>
          <AppSelect
            v-model="filters.direction"
            :options="directionOptions"
            :aria-label="t('requestLogs.filterDirection')"
            class="w-full"
          />
        </label>
        <label class="flex flex-col gap-1.5">
          <span class="text-[0.72rem] text-muted font-semibold">{{ t('requestLogs.filterMethod') }}</span>
          <input v-model="filters.method" class="form-control" :placeholder="t('requestLogs.filterMethodAll')" @keydown.enter="onSearch" />
        </label>
        <label class="flex flex-col gap-1.5">
          <span class="text-[0.72rem] text-muted font-semibold">{{ t('requestLogs.filterRoute') }}</span>
          <input v-model="filters.route" class="form-control" :placeholder="t('requestLogs.filterRoutePlaceholder')" @keydown.enter="onSearch" />
        </label>
        <label class="flex flex-col gap-1.5">
          <span class="text-[0.72rem] text-muted font-semibold">{{ t('requestLogs.filterResource') }}</span>
          <input v-model="filters.resource" class="form-control" :placeholder="t('requestLogs.filterResourcePlaceholder')" @keydown.enter="onSearch" />
        </label>
        <label class="flex flex-col gap-1.5">
          <span class="text-[0.72rem] text-muted font-semibold">{{ t('requestLogs.filterHttpStatus') }}</span>
          <input v-model="filters.http_status" class="form-control" :placeholder="t('requestLogs.filterHttpStatusPlaceholder')" @keydown.enter="onSearch" />
        </label>
        <label class="flex flex-col gap-1.5">
          <span class="text-[0.72rem] text-muted font-semibold">{{ t('requestLogs.filterRequestId') }}</span>
          <input v-model="filters.request_id" class="form-control font-mono" placeholder="req_…" @keydown.enter="onSearch" />
        </label>
        <label class="flex flex-col gap-1.5">
          <span class="text-[0.72rem] text-muted font-semibold">{{ t('requestLogs.filterSince') }}</span>
          <input v-model="filters.since" class="form-control" type="date" />
        </label>
        <label class="flex flex-col gap-1.5">
          <span class="text-[0.72rem] text-muted font-semibold">{{ t('requestLogs.filterUntil') }}</span>
          <input v-model="filters.until" class="form-control" type="date" />
        </label>
      </div>
      <div class="flex gap-2 items-center mt-3 flex-wrap">
        <button class="btn btn-primary btn-sm" @click="onSearch" :disabled="loading">{{ t('requestLogs.btnSearch') }}</button>
        <button class="btn btn-secondary btn-sm" @click="onReset" :disabled="loading">{{ t('requestLogs.btnReset') }}</button>
        <span v-if="hasFilters" class="text-xs text-[var(--accent-amber)]">{{ t('releaseLogs.filterApplied') }}</span>
      </div>
    </fieldset>

    <!-- Table -->
    <div class="table-container">
      <table class="data-table max-md:hidden" role="table" :aria-label="t('requestLogs.title')">
        <thead>
          <tr>
            <th scope="col" class="min-w-[78px]">{{ t('requestLogs.colId') }}</th>
            <th scope="col" v-if="logTab !== 'mall'" class="min-w-[70px]">{{ t('requestLogs.colSource') }}</th>
            <th scope="col" v-if="logTab !== 'mall'" class="min-w-[70px]">{{ t('requestLogs.colDirection') }}</th>
            <th scope="col">{{ t('requestLogs.colMethod') }}</th>
            <th scope="col">{{ t('requestLogs.colRoute') }}</th>
            <th scope="col">{{ t('requestLogs.colResource') }}</th>
            <th scope="col" class="w-20">{{ t('requestLogs.colStatus') }}</th>
            <th scope="col">{{ t('requestLogs.colCaller') }}</th>
            <th scope="col" class="w-[88px]">{{ t('requestLogs.colLatency') }}</th>
            <th scope="col" class="min-w-[150px]">{{ t('requestLogs.colTime') }}</th>
            <th scope="col" class="min-w-[110px]">{{ t('requestLogs.colActions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="loading">
            <td :colspan="colCount" class="text-center py-7 text-muted">
              <span class="inline-block w-[18px] h-[18px] border-2 border-soft border-t-primary rounded-full animate-spin align-middle mr-2"></span>
              {{ t('common.loading') }}
            </td>
          </tr>
          <tr v-else-if="!items.length">
            <td :colspan="colCount" class="text-center py-9 text-muted">
              {{ t('requestLogs.empty') }}{{ hasFilters ? t('requestLogs.emptyWithFilters') : '' }}
            </td>
          </tr>
          <template v-for="row in items" :key="row.id">
            <tr>
              <td><code class="text-xs">{{ row.id }}</code></td>
              <td v-if="logTab !== 'mall'"><span class="inline-block text-[0.72rem] px-1.5 py-px rounded bg-soft text-[var(--text-main)]">{{ sourceLabel(row.source) }}</span></td>
              <td v-if="logTab !== 'mall'"><span class="inline-block text-[0.72rem] px-1.5 py-px rounded bg-soft text-muted">{{ dirLabel(row.direction) }}</span></td>
              <td><code class="text-xs">{{ row.method }}</code></td>
              <td class="font-mono text-[0.78rem]" :title="row.route">{{ row.route }}</td>
              <td class="font-mono text-[0.78rem]" :title="row.resource || ''">{{ row.resource || '-' }}</td>
              <td><span :class="statusCls(row.http_status)">{{ row.http_status }}</span></td>
              <td class="font-mono text-[0.78rem]" :title="row.caller_ip">{{ row.caller_ip || '-' }}</td>
              <td class="text-[0.78rem] text-muted">{{ row.latency_ms }}ms</td>
              <td class="text-xs text-muted"><time :datetime="row.created_at">{{ formatTime(row.created_at) }}</time></td>
              <td class="whitespace-nowrap">
                <button class="btn btn-secondary btn-sm !px-1.5 !py-0.5" @click="toggleExpand(row.id)" :aria-expanded="expandedId === row.id">
                  {{ expandedId === row.id ? t('requestLogs.hideBody') : t('requestLogs.showBody') }}
                </button>
                <button class="btn btn-secondary btn-sm ml-1.5 !px-1.5 !py-0.5" @click="copyId(String(row.id))" :aria-label="t('requestLogs.btnCopy')">⎘</button>
              </td>
            </tr>
            <tr v-if="expandedId === row.id">
              <td :colspan="colCount" class="!p-0">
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
        <div v-if="loading" class="text-center py-7 text-sm text-muted">
          <span class="inline-block w-[18px] h-[18px] border-2 border-soft border-t-primary rounded-full animate-spin align-middle mr-2"></span>
          {{ t('common.loading') }}
        </div>
        <div v-else-if="!items.length" class="text-center py-9 text-sm text-muted">{{ t('requestLogs.empty') }}{{ hasFilters ? t('requestLogs.emptyWithFilters') : '' }}</div>
        <div v-for="row in items" :key="'card-' + row.id" class="rounded-xl border border-glass bg-card p-3.5 flex flex-col gap-2">
          <div class="flex items-center justify-between gap-2">
            <span class="flex items-center gap-2 min-w-0">
              <code class="font-mono text-sm font-semibold">{{ row.method }}</code>
              <span :class="statusCls(row.http_status)">{{ row.http_status }}</span>
              <span v-if="logTab !== 'mall'" class="inline-block text-xs px-1.5 py-px rounded bg-soft text-[var(--text-main)]">{{ sourceLabel(row.source) }}</span>
              <span v-if="logTab !== 'mall'" class="inline-block text-xs px-1.5 py-px rounded bg-soft text-muted">{{ dirLabel(row.direction) }}</span>
            </span>
            <code class="text-xs text-muted shrink-0">#{{ row.id }}</code>
          </div>
          <div class="flex flex-col gap-1 text-sm">
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('requestLogs.colRoute') }}</span><code class="font-mono text-xs break-all text-right min-w-0" :title="row.route">{{ row.route }}</code></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('requestLogs.colResource') }}</span><code class="font-mono text-xs break-all text-right min-w-0" :title="row.resource || ''">{{ row.resource || '-' }}</code></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('requestLogs.colCaller') }}</span><code class="font-mono text-xs break-all text-right min-w-0" :title="row.caller_ip">{{ row.caller_ip || '-' }}</code></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('requestLogs.colLatency') }}</span><span class="text-muted text-xs">{{ row.latency_ms }}ms</span></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">{{ t('requestLogs.colTime') }}</span><time class="text-xs text-muted break-all text-right min-w-0" :datetime="row.created_at">{{ formatTime(row.created_at) }}</time></div>
          </div>
          <div class="border-t border-glass pt-2.5 flex gap-2 flex-wrap">
            <button class="btn btn-secondary btn-sm" @click="toggleExpand(row.id)" :aria-expanded="expandedId === row.id">
              {{ expandedId === row.id ? t('requestLogs.hideBody') : t('requestLogs.showBody') }}
            </button>
            <button class="btn btn-secondary btn-sm" @click="copyId(String(row.id))" :aria-label="t('requestLogs.btnCopy')">⎘</button>
          </div>
          <div v-if="expandedId === row.id" class="rounded-md bg-[var(--bg-soft)] border border-glass p-3 flex flex-col gap-3 text-xs">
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

    <!-- Pagination -->
    <div class="flex justify-between items-center mt-3 flex-wrap gap-2.5 text-[0.85rem]">
      <div>{{ t('releaseLogs.pageInfo', { page, totalPages }) }}
        <AppSelect
          :model-value="limit"
          :options="limitOptions"
          size="compact"
          class="w-[72px] align-middle"
          @update:model-value="onLimitChange"
        />
      </div>
      <div class="flex gap-2 items-center">
        <button class="btn btn-secondary btn-sm" :disabled="page<=1 || loading" @click="fetchPage(page-1)">{{ t('releaseLogs.btnPrev') }}</button>
        <span class="text-[0.78rem] text-muted">{{ page }} / {{ totalPages || 1 }}</span>
        <button class="btn btn-secondary btn-sm" :disabled="page>=totalPages || loading" @click="fetchPage(page+1)">{{ t('releaseLogs.btnNext') }}</button>
      </div>
    </div>
  </section>
</template>
