<script setup lang="ts">
import { computed, inject, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { WebhookEvent } from '../types'
import { copyText } from '../utils'
import { ToastKey } from '../injectionKeys'
import AppSelect, { type AppSelectOption } from '../components/AppSelect.vue'

const { t } = useI18n()
const toast = inject(ToastKey)

const loading = ref(false)
const items = ref<WebhookEvent[]>([])
const total = ref(0)
const page = ref(1)
const limit = ref(20)
const totalPages = ref(0)
const stats = ref<{ total: number; pending: number; retry: number; sent: number; failed: number } | null>(null)

const filters = ref({ status: '', event_type: '', q: '', subscription_id: '' })
const statusOptions = computed<AppSelectOption<string>[]>(() => [
  { value: '', label: t('webhooks.statusAll') },
  { value: 'pending', label: 'pending' },
  { value: 'retry', label: 'retry' },
  { value: 'sent', label: 'sent' },
  { value: 'failed', label: 'failed' },
])
const eventTypeOptions = computed<AppSelectOption<string>[]>(() => [
  { value: '', label: t('webhooks.typeAll') },
  { value: 'subscription.delivered', label: 'subscription.delivered' },
  { value: 'subscription.provision_failed', label: 'subscription.provision_failed' },
  { value: 'subscription.exhausted', label: 'subscription.exhausted' },
  { value: 'subscription.expired', label: 'subscription.expired' },
])
const retryingId = ref<string | number | null>(null)
const bulkRetrying = ref(false)

function statusCls(s: string) {
  if (s === 'sent') return 'text-emerald-400 border-emerald-500/40'
  if (s === 'failed') return 'text-red-400 border-red-500/40'
  if (s === 'retry') return 'text-amber-300 border-amber-500/40'
  return 'text-sky-300 border-sky-500/40'
}

async function fetchPage(p = page.value) {
  loading.value = true
  page.value = p
  try {
    const data = await api.webhookEvents.list({
      page: p,
      limit: limit.value,
      status: filters.value.status || undefined,
      event_type: filters.value.event_type || undefined,
      q: filters.value.q.trim() || undefined,
      subscription_id: filters.value.subscription_id.trim() || undefined,
    })
    items.value = data.items ?? []
    total.value = data.total ?? 0
    totalPages.value = data.total_pages ?? 1
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}

async function fetchStats() {
  try {
    stats.value = await api.webhookEvents.stats()
  } catch { /* ignore */ }
}

function onSearch() {
  void fetchPage(1)
  void fetchStats()
}
function onReset() {
  filters.value = { status: '', event_type: '', q: '', subscription_id: '' }
  onSearch()
}

async function retryOne(ev: WebhookEvent) {
  retryingId.value = ev.id
  try {
    await api.webhookEvents.retry(ev.id)
    toast?.(t('webhooks.retryQueued', { id: ev.event_id }), 'info')
    await fetchPage(page.value)
    await fetchStats()
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    retryingId.value = null
  }
}

async function retryAllFailed() {
  bulkRetrying.value = true
  try {
    const r = await api.webhookEvents.bulkRetry({ status: 'failed' })
    toast?.(t('webhooks.bulkRetried', { n: r.retried }), 'info')
    await fetchPage(1)
    await fetchStats()
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    bulkRetrying.value = false
  }
}

function formatTime(v?: string | null) {
  if (!v) return '-'
  try {
    return new Date(v).toLocaleString()
  } catch {
    return v
  }
}

const hasFilters = computed(() => Object.values(filters.value).some((v) => String(v).trim() !== ''))

// 详情（payload 含 Mall 凭据 token/subUrl）：列表接口不带 payload，按需调 get(id) 拉取。
const expandedId = ref<number | null>(null)
const detailPayload = ref<Record<number, string>>({})
const detailParsed = ref<Record<number, Record<string, unknown>>>({})
const detailLoading = ref<number | null>(null)

function parsePayload(raw?: string | null): Record<string, unknown> | null {
  try {
    if (!raw) return null
    const o = JSON.parse(raw) as unknown
    return typeof o === 'object' && o !== null ? (o as Record<string, unknown>) : null
  } catch {
    return null
  }
}

async function toggleDetail(ev: WebhookEvent) {
  if (expandedId.value === ev.id) {
    expandedId.value = null
    return
  }
  expandedId.value = ev.id
  if (detailPayload.value[ev.id] !== undefined) return
  detailLoading.value = ev.id
  try {
    const d = await api.webhookEvents.get(ev.id)
    const raw = (d as WebhookEvent).payload ?? ''
    detailPayload.value[ev.id] = raw
    const p = parsePayload(raw)
    if (p) detailParsed.value[ev.id] = p
  } catch (e) {
    toast?.((e as Error).message, 'error')
    expandedId.value = null
  } finally {
    detailLoading.value = null
  }
}

function copyPayloadField(evId: number, field: string) {
  const v = detailParsed.value[evId]?.[field]
  if (v === undefined || v === null || v === '') {
    toast?.(t('common.copyFailed'), 'error')
    return
  }
  copyText(String(v)).then((ok) => {
    toast?.(ok ? t('webhooks.copied') : t('common.copyFailed'), ok ? 'info' : 'error')
  })
}

let qTimer: number | undefined
watch(
  () => filters.value.q,
  () => {
    window.clearTimeout(qTimer)
    qTimer = window.setTimeout(() => void fetchPage(1), 380)
  },
)

onMounted(() => {
  void fetchPage(1)
  void fetchStats()
})
</script>

<template>
  <section class="block">
    <div class="flex flex-wrap items-center gap-3 mb-4">
      <h2 class="text-lg font-semibold">{{ t('webhooks.title') }}</h2>
      <span class="text-xs opacity-60">{{ t('webhooks.total', { total, totalPages }) }}</span>
      <div class="flex-1"></div>
      <button class="btn btn-secondary btn-sm" :disabled="loading" @click="onSearch">{{ t('common.refresh') }}</button>
      <button class="btn btn-primary btn-sm" :disabled="bulkRetrying || !stats?.failed" @click="retryAllFailed">
        {{ bulkRetrying ? t('common.submitting') : t('webhooks.retryAllFailed', { n: stats?.failed ?? 0 }) }}
      </button>
    </div>

    <div v-if="stats" class="grid grid-cols-2 md:grid-cols-5 gap-2 mb-4">
      <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-3">
        <div class="text-xs opacity-60">{{ t('webhooks.statsTotal') }}</div>
        <div class="text-xl font-semibold">{{ stats.total }}</div>
      </div>
      <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-3">
        <div class="text-xs opacity-60">{{ t('webhooks.statsPending') }}</div>
        <div class="text-xl font-semibold text-sky-300">{{ stats.pending }}</div>
      </div>
      <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-3">
        <div class="text-xs opacity-60">{{ t('webhooks.statsRetry') }}</div>
        <div class="text-xl font-semibold text-amber-300">{{ stats.retry }}</div>
      </div>
      <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-3">
        <div class="text-xs opacity-60">{{ t('webhooks.statsSent') }}</div>
        <div class="text-xl font-semibold text-emerald-400">{{ stats.sent }}</div>
      </div>
      <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-3">
        <div class="text-xs opacity-60">{{ t('webhooks.statsFailed') }}</div>
        <div class="text-xl font-semibold text-red-400">{{ stats.failed }}</div>
      </div>
    </div>

    <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-3 mb-4 grid gap-2 md:grid-cols-4">
      <label class="flex flex-col gap-1 text-xs">
        <span class="opacity-60">{{ t('webhooks.filterStatus') }}</span>
        <AppSelect
          v-model="filters.status"
          :options="statusOptions"
          :aria-label="t('webhooks.filterStatus')"
          class="w-full"
        />
      </label>
      <label class="flex flex-col gap-1 text-xs">
        <span class="opacity-60">{{ t('webhooks.filterType') }}</span>
        <AppSelect
          v-model="filters.event_type"
          :options="eventTypeOptions"
          :aria-label="t('webhooks.filterType')"
          class="w-full"
        />
      </label>
      <label class="flex flex-col gap-1 text-xs">
        <span class="opacity-60">{{ t('webhooks.filterSub') }}</span>
        <input v-model="filters.subscription_id" class="form-control" placeholder="subscription_id" @keydown.enter="onSearch" />
      </label>
      <label class="flex flex-col gap-1 text-xs">
        <span class="opacity-60">{{ t('webhooks.filterQ') }}</span>
        <input v-model="filters.q" class="form-control" :placeholder="t('webhooks.filterQPlaceholder')" />
      </label>
      <div class="flex gap-2 items-end md:col-span-4">
        <button class="btn btn-primary btn-sm" :disabled="loading" @click="onSearch">{{ t('common.search') }}</button>
        <button class="btn btn-secondary btn-sm" :disabled="loading" @click="onReset">{{ t('common.clearFilter') }}</button>
        <span v-if="hasFilters" class="text-xs text-amber-300">{{ t('webhooks.filterApplied') }}</span>
      </div>
    </div>

    <p class="text-xs opacity-60 mb-2">{{ t('webhooks.hint') }}</p>

    <div v-if="loading" class="text-sm opacity-70 py-8 text-center">{{ t('common.loading') }}</div>
    <div v-else-if="!items.length" class="text-sm opacity-70 py-8 text-center">{{ t('webhooks.empty') }}</div>
    <div v-else class="grid gap-2">
      <div v-for="ev in items" :key="ev.id" class="rounded-xl border border-glass bg-[var(--bg-card)] p-3">
        <div class="flex flex-wrap items-center gap-2">
          <span class="text-xs px-2 py-0.5 rounded-full border" :class="statusCls(ev.status)">{{ ev.status }} · #{{ ev.attempts }}</span>
          <code class="text-xs opacity-80">{{ ev.event_type }}</code>
          <div class="flex-1"></div>
        </div>
        <div class="mt-2 text-xs font-mono break-all opacity-80">event_id={{ ev.event_id }}</div>
        <div class="mt-1 text-xs font-mono break-all opacity-80">sub={{ ev.subscription_id }} · order={{ ev.external_order_no || '-' }}</div>
        <div v-if="ev.last_error" class="mt-1 text-xs text-red-300 font-mono break-all">{{ ev.last_error }}</div>
        <div class="mt-1 text-xs opacity-60">{{ formatTime(ev.created_at) }} · next={{ formatTime(ev.next_retry_at) }}</div>
        <div class="mt-2 flex flex-wrap gap-2">
          <button class="btn btn-secondary btn-sm" :disabled="detailLoading === ev.id" @click="toggleDetail(ev)">
            {{ expandedId === ev.id ? t('webhooks.hideDetail') : detailLoading === ev.id ? t('webhooks.loadingDetail') : t('webhooks.showDetail') }}
          </button>
          <button
            v-if="ev.status === 'retry' || ev.status === 'failed'"
            class="btn btn-primary btn-sm"
            :disabled="retryingId === ev.id"
            @click="retryOne(ev)"
          >
            {{ retryingId === ev.id ? t('common.submitting') : t('webhooks.retry') }}
          </button>
        </div>
        <div v-if="expandedId === ev.id" class="mt-2 rounded-lg border border-glass p-3 bg-[var(--bg-soft)]">
          <div v-if="detailLoading === ev.id" class="text-xs opacity-70">{{ t('webhooks.loadingDetail') }}</div>
          <template v-else-if="detailParsed[ev.id]">
            <div v-if="ev.event_type === 'subscription.delivered'" class="grid gap-2 text-xs">
              <div class="flex flex-wrap items-center gap-2">
                <span class="opacity-60 w-24">{{ t('webhooks.fieldToken') }}</span>
                <code class="font-mono break-all flex-1">{{ detailParsed[ev.id]['token'] }}</code>
                <button class="btn btn-secondary btn-sm" @click="copyPayloadField(ev.id, 'token')">⎘</button>
              </div>
              <div class="flex flex-wrap items-center gap-2">
                <span class="opacity-60 w-24">{{ t('webhooks.fieldSubUrl') }}</span>
                <code class="font-mono break-all flex-1">{{ detailParsed[ev.id]['subUrl'] }}</code>
                <button class="btn btn-secondary btn-sm" @click="copyPayloadField(ev.id, 'subUrl')">⎘</button>
                <a v-if="detailParsed[ev.id]['subUrl']" :href="String(detailParsed[ev.id]['subUrl'])" target="_blank" rel="noopener" class="btn btn-secondary btn-sm">{{ t('webhooks.openTest') }}</a>
              </div>
              <div v-if="detailParsed[ev.id]['subUrlLegacy']" class="flex flex-wrap items-center gap-2">
                <span class="opacity-60 w-24">{{ t('webhooks.fieldSubUrlLegacy') }}</span>
                <code class="font-mono break-all flex-1">{{ detailParsed[ev.id]['subUrlLegacy'] }}</code>
                <button class="btn btn-secondary btn-sm" @click="copyPayloadField(ev.id, 'subUrlLegacy')">⎘</button>
              </div>
            </div>
            <details class="mt-2">
              <summary class="text-xs opacity-60 cursor-pointer">{{ t('webhooks.rawPayload') }}</summary>
              <pre class="mt-1 text-[11px] font-mono break-all whitespace-pre-wrap opacity-80">{{ detailPayload[ev.id] }}</pre>
            </details>
          </template>
          <div v-else class="text-xs opacity-70">{{ t('webhooks.emptyPayload') }}</div>
        </div>
      </div>
    </div>

    <div class="flex items-center justify-between mt-4 text-sm">
      <span class="opacity-60">{{ t('webhooks.pageInfo', { page, totalPages }) }}</span>
      <div class="flex gap-2">
        <button class="btn btn-secondary btn-sm" :disabled="page <= 1 || loading" @click="fetchPage(page - 1)">{{ t('webhooks.prev') }}</button>
        <button class="btn btn-secondary btn-sm" :disabled="page >= totalPages || loading" @click="fetchPage(page + 1)">{{ t('webhooks.next') }}</button>
      </div>
    </div>
  </section>
</template>
