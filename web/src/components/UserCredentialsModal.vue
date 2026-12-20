<script setup lang="ts">
// 用户全量凭证与有效实例（Endpoint + Credential）管理弹窗：
// 支持凭证轮换（UUID/账号/密码）以及每个实例的计费周期（含单位切换）、
// 流量配额/已用清零、生命周期（生效/到期/重置时间/状态）、绑定新实例与删除实例。
import { inject, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { CredentialGrantView, CredentialOverview, Node, User } from '../types'
import { PopoverKey, ToastKey } from '../injectionKeys'
import { randomPassword, randomUUID } from '../utils'

const props = defineProps<{
  open: boolean
  user: User | null
  nodes: Node[]
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'updated'): void
}>()

const { t } = useI18n()
const toast = inject(ToastKey)
const popover = inject(PopoverKey)

type CredentialView = CredentialOverview & { id: string; uuid_value?: string | null }
type CycleUnit = 'seconds' | 'minutes' | 'hours' | 'days' | 'months' | 'years'
type TrafficUnit = 'MB' | 'GB' | 'TB'

const CYCLE_MULTIPLIERS: Record<CycleUnit, number> = {
  seconds: 1,
  minutes: 60,
  hours: 3600,
  days: 86400,
  months: 30 * 86400,
  years: 365 * 86400,
}

const TRAFFIC_MULTIPLIERS: Record<TrafficUnit, number> = {
  MB: 1024 * 1024,
  GB: 1024 * 1024 * 1024,
  TB: 1024 * 1024 * 1024 * 1024,
}

interface GrantFormState {
  endpoint_id: number
  status: string
  starts_at: string
  expires_at: string
  traffic_reset_at: string
  cycle_value: number
  cycle_unit: CycleUnit
  cycle_quota_value: number
  cycle_quota_unit: TrafficUnit
  traffic_quota_value: number
  traffic_quota_unit: TrafficUnit
  traffic_used_value: number
  traffic_used_unit: TrafficUnit
  speed_limit_mbps: number
  client_limit: number
  remark: string
}

const loading = ref(false)
const loadError = ref('')
const credentials = ref<CredentialView[]>([])
const editingId = ref<string | null>(null)
const saving = ref(false)
const form = ref({ uuid_value: '', username: '', password: '' })

const editingGrantId = ref<string | null>(null)
const creatingGrantCredId = ref<string | null>(null)
// 独立新建凭证（credential_mode=new，原子开户）：无凭证时常驻展示，
// 有凭证时由头部按钮展开；不占用 creatingGrantCredId（那是给既有凭证绑新实例）。
const creatingIndependent = ref(false)
const savingGrant = ref(false)
const deletingCredentialId = ref<string | null>(null)
const grantForm = ref<GrantFormState>(emptyGrantForm())

function emptyGrantForm(): GrantFormState {
  return {
    endpoint_id: props.nodes[0]?.id || 0,
    status: 'active',
    starts_at: '',
    expires_at: '',
    traffic_reset_at: '',
    cycle_value: 30,
    cycle_unit: 'days',
    cycle_quota_value: 0,
    cycle_quota_unit: 'GB',
    traffic_quota_value: 0,
    traffic_quota_unit: 'GB',
    traffic_used_value: 0,
    traffic_used_unit: 'MB',
    speed_limit_mbps: 0,
    client_limit: 0,
    remark: '',
  }
}

function secondsToCycle(sec: number): { value: number; unit: CycleUnit } {
  if (!sec || sec <= 0) return { value: 0, unit: 'days' }
  const order: CycleUnit[] = ['years', 'months', 'days', 'hours', 'minutes', 'seconds']
  for (const u of order) {
    const m = CYCLE_MULTIPLIERS[u]
    if (sec % m === 0) return { value: sec / m, unit: u }
  }
  return { value: sec, unit: 'seconds' }
}

function bytesToTraffic(bytes: number, defaultUnit: TrafficUnit = 'GB'): { value: number; unit: TrafficUnit } {
  if (!bytes || bytes <= 0) return { value: 0, unit: defaultUnit }
  if (bytes % TRAFFIC_MULTIPLIERS.TB === 0) return { value: bytes / TRAFFIC_MULTIPLIERS.TB, unit: 'TB' }
  if (bytes % TRAFFIC_MULTIPLIERS.GB === 0) return { value: bytes / TRAFFIC_MULTIPLIERS.GB, unit: 'GB' }
  if (bytes >= TRAFFIC_MULTIPLIERS.GB) return { value: Number((bytes / TRAFFIC_MULTIPLIERS.GB).toFixed(2)), unit: 'GB' }
  return { value: Number((bytes / TRAFFIC_MULTIPLIERS.MB).toFixed(2)), unit: 'MB' }
}

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  if (bytes >= TRAFFIC_MULTIPLIERS.TB) return `${(bytes / TRAFFIC_MULTIPLIERS.TB).toFixed(2)} TB`
  if (bytes >= TRAFFIC_MULTIPLIERS.GB) return `${(bytes / TRAFFIC_MULTIPLIERS.GB).toFixed(2)} GB`
  if (bytes >= TRAFFIC_MULTIPLIERS.MB) return `${(bytes / TRAFFIC_MULTIPLIERS.MB).toFixed(2)} MB`
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${bytes} B`
}

function formatCycle(sec: number): string {
  if (!sec || sec <= 0) return t('users.credentials.cycleNone')
  const { value, unit } = secondsToCycle(sec)
  const labelMap: Record<CycleUnit, string> = {
    seconds: t('users.credentials.cycleUnitSeconds'),
    minutes: t('users.credentials.cycleUnitMinutes'),
    hours: t('users.credentials.cycleUnitHours'),
    days: t('users.credentials.cycleUnitDays'),
    months: t('users.credentials.cycleUnitMonths'),
    years: t('users.credentials.cycleUnitYears'),
  }
  return `${value} ${labelMap[unit]}`
}

function toDatetimeLocal(iso?: string | null): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function fromDatetimeLocal(val: string): string | null {
  if (!val) return null
  const d = new Date(val)
  if (Number.isNaN(d.getTime())) return null
  return d.toISOString()
}

function formatShortTime(iso?: string | null): string {
  if (!iso) return '-'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString()
}

function usagePercent(g: CredentialGrantView): number {
  if (!g.trafficQuotaBytes || g.trafficQuotaBytes <= 0) return 0
  return Math.min(100, Math.round((g.trafficUsedBytes / g.trafficQuotaBytes) * 100))
}

function nodeName(id: number) {
  const n = props.nodes.find((x) => x.id === id)
  return n?.node_name || n?.tag || `#${id}`
}

function nodeProtocol(id: number) {
  return props.nodes.find((x) => x.id === id)?.protocol || ''
}

function grantsOf(c: CredentialView): CredentialGrantView[] {
  return c.grants || []
}

// 方案 A：商城来源（externalRef 非空）的实例在 Node 侧锁定，
// 修改一律去商城管理后台；后端对通用写接口同样强制 409。
function isMallGrant(g: CredentialGrantView) {
  return !!g.externalRef?.trim()
}

function credentialHasMallGrant(c: CredentialView) {
  return grantsOf(c).some((g) => isMallGrant(g))
}

async function copyValue(val: string, label: string) {
  try {
    await navigator.clipboard.writeText(val)
    toast?.(t('users.copiedToClipboard', { label }), 'info')
  } catch {
    toast?.(t('users.copiedToClipboard', { label }), 'error')
  }
}

function combinedStateClass(state: string) {
  if (state === 'active_online') return 'text-[var(--accent-emerald)]'
  if (state === 'active_offline' || state === 'pending_unbound' || state === 'pending_bound') return 'text-amber-400'
  if (state === 'revoked_online' || state === 'expired_online') return 'text-red-400 font-semibold'
  if (state === 'revoked_offline' || state === 'expired_offline' || state === 'disabled') return 'text-muted'
  return 'text-muted'
}

function grantStatusClass(status: string) {
  if (status === 'active') return 'bg-emerald-500/15 text-[var(--accent-emerald)]'
  if (status === 'pending' || status === 'pending_procurement') return 'bg-amber-500/15 text-amber-400'
  if (status === 'revoked' || status === 'expired' || status === 'exhausted') return 'bg-red-500/15 text-red-400'
  return 'bg-soft text-muted'
}

async function load() {
  if (!props.user) return
  loading.value = true
  loadError.value = ''
  try {
    const overview = await api.userCredentialsOverview(props.user.id)
    credentials.value = overview.map((c) => ({
      ...c,
      id: c.credentialId,
      uuid_value: c.uuidValue,
    }))
  } catch (e) {
    loadError.value = (e as Error).message
  } finally {
    loading.value = false
  }
}

function startEdit(c: CredentialView) {
  if (credentialHasMallGrant(c)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  editingId.value = c.id
  form.value = { uuid_value: c.uuid_value || '', username: c.username || '', password: '' }
}

function cancelEdit() {
  editingId.value = null
  form.value = { uuid_value: '', username: '', password: '' }
}

async function saveEdit(c: CredentialView) {
  if (credentialHasMallGrant(c)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  const body: { uuid_value?: string; username?: string; password?: string } = {}
  if (form.value.uuid_value.trim() !== (c.uuid_value || '')) body.uuid_value = form.value.uuid_value.trim()
  if (form.value.username.trim() !== (c.username || '')) body.username = form.value.username.trim()
  if (form.value.password.trim() !== '') body.password = form.value.password.trim()
  if (!Object.keys(body).length) {
    cancelEdit()
    return
  }
  saving.value = true
  try {
    await api.credentials.update(c.id, body)
    toast?.(t('users.credentials.rotated'), 'info')
    cancelEdit()
    await load()
    emit('updated')
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    saving.value = false
  }
}

function startEditGrant(g: CredentialGrantView) {
  if (isMallGrant(g)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  creatingGrantCredId.value = null
  creatingIndependent.value = false
  editingGrantId.value = g.id
  const cyc = secondsToCycle(g.cycleSeconds)
  const cycQ = bytesToTraffic(g.cycleQuotaBytes, 'GB')
  const quota = bytesToTraffic(g.trafficQuotaBytes, 'GB')
  const used = bytesToTraffic(g.trafficUsedBytes, 'MB')
  grantForm.value = {
    endpoint_id: g.endpointId,
    status: g.status === 'pending_procurement' ? 'pending' : g.status,
    starts_at: toDatetimeLocal(g.startsAt),
    expires_at: toDatetimeLocal(g.expiresAt),
    traffic_reset_at: toDatetimeLocal(g.trafficResetAt),
    cycle_value: cyc.value,
    cycle_unit: cyc.unit,
    cycle_quota_value: cycQ.value,
    cycle_quota_unit: cycQ.unit,
    traffic_quota_value: quota.value,
    traffic_quota_unit: quota.unit,
    traffic_used_value: used.value,
    traffic_used_unit: used.unit,
    speed_limit_mbps: g.speedLimitMbps || 0,
    client_limit: g.clientLimit || 0,
    remark: g.remark || '',
  }
}

function startCreateGrant(c: CredentialView) {
  if (credentialHasMallGrant(c)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  editingGrantId.value = null
  creatingIndependent.value = false
  creatingGrantCredId.value = c.id
  const usedEndpoints = new Set(grantsOf(c).map((g) => g.endpointId))
  const available = props.nodes.find((n) => !usedEndpoints.has(n.id))
  grantForm.value = {
    ...emptyGrantForm(),
    endpoint_id: available?.id || props.nodes[0]?.id || 0,
  }
}

function cancelGrantEdit() {
  editingGrantId.value = null
  creatingGrantCredId.value = null
  creatingIndependent.value = false
}

function startCreateIndependent() {
  editingGrantId.value = null
  creatingGrantCredId.value = null
  creatingIndependent.value = true
  const usedEndpoints = new Set(credentials.value.flatMap((c) => grantsOf(c).map((g) => g.endpointId)))
  const available = props.nodes.find((n) => !usedEndpoints.has(n.id))
  grantForm.value = {
    ...emptyGrantForm(),
    endpoint_id: available?.id || props.nodes[0]?.id || 0,
  }
}

function toBytes(val: number, unit: TrafficUnit): number {
  const n = Number(val)
  if (!Number.isFinite(n) || n <= 0) return 0
  return Math.round(n * TRAFFIC_MULTIPLIERS[unit])
}

function toSeconds(val: number, unit: CycleUnit): number {
  const n = Number(val)
  if (!Number.isFinite(n) || n <= 0) return 0
  return Math.round(n * CYCLE_MULTIPLIERS[unit])
}

async function saveGrantEdit(g: CredentialGrantView) {
  if (isMallGrant(g)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  savingGrant.value = true
  try {
    const f = grantForm.value
    const startsIso = fromDatetimeLocal(f.starts_at)
    const expiresIso = fromDatetimeLocal(f.expires_at)
    const resetIso = fromDatetimeLocal(f.traffic_reset_at)
    await api.accessGrants.update(g.id, {
      status: f.status,
      starts_at: startsIso ?? undefined,
      clear_starts_at: !startsIso && !!g.startsAt,
      expires_at: expiresIso ?? undefined,
      clear_expires_at: !expiresIso && !!g.expiresAt,
      traffic_reset_at: resetIso ?? undefined,
      clear_traffic_reset_at: !resetIso && !!g.trafficResetAt,
      cycle_seconds: toSeconds(f.cycle_value, f.cycle_unit),
      cycle_quota_bytes: toBytes(f.cycle_quota_value, f.cycle_quota_unit),
      traffic_quota_bytes: toBytes(f.traffic_quota_value, f.traffic_quota_unit),
      traffic_used_bytes: toBytes(f.traffic_used_value, f.traffic_used_unit),
      speed_limit_mbps: Math.max(0, Math.round(Number(f.speed_limit_mbps) || 0)),
      client_limit: Math.max(0, Math.round(Number(f.client_limit) || 0)),
      remark: f.remark,
    })
    toast?.(t('users.credentials.instanceSaved'), 'info')
    cancelGrantEdit()
    await load()
    emit('updated')
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    savingGrant.value = false
  }
}

async function resetGrantTraffic(g: CredentialGrantView) {
  if (isMallGrant(g)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  savingGrant.value = true
  try {
    await api.accessGrants.update(g.id, { reset_traffic: true })
    grantForm.value.traffic_used_value = 0
    toast?.(t('users.credentials.trafficResetDone'), 'info')
    await load()
    emit('updated')
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    savingGrant.value = false
  }
}

async function saveNewGrant(c: CredentialView) {
  if (!props.user || !grantForm.value.endpoint_id) return
  savingGrant.value = true
  try {
    const f = grantForm.value
    await api.accessGrants.create({
      user_id: props.user.id,
      endpoint_id: f.endpoint_id,
      credential_id: c.id,
      status: f.status === 'revoked' ? 'pending' : f.status,
      starts_at: fromDatetimeLocal(f.starts_at),
      expires_at: fromDatetimeLocal(f.expires_at),
      traffic_reset_at: fromDatetimeLocal(f.traffic_reset_at),
      cycle_seconds: toSeconds(f.cycle_value, f.cycle_unit),
      cycle_quota_bytes: toBytes(f.cycle_quota_value, f.cycle_quota_unit),
      traffic_quota_bytes: toBytes(f.traffic_quota_value, f.traffic_quota_unit),
      speed_limit_mbps: Math.max(0, Math.round(Number(f.speed_limit_mbps) || 0)),
      client_limit: Math.max(0, Math.round(Number(f.client_limit) || 0)),
      remark: f.remark || null,
    })
    toast?.(t('users.credentials.instanceCreated'), 'info')
    cancelGrantEdit()
    await load()
    emit('updated')
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    savingGrant.value = false
  }
}

async function saveIndependentGrant() {
  if (!props.user || !grantForm.value.endpoint_id) return
  savingGrant.value = true
  try {
    const f = grantForm.value
    await api.accessGrants.create({
      user_id: props.user.id,
      endpoint_id: f.endpoint_id,
      credential_mode: 'new',
      status: f.status === 'revoked' ? 'pending' : f.status,
      starts_at: fromDatetimeLocal(f.starts_at),
      expires_at: fromDatetimeLocal(f.expires_at),
      traffic_reset_at: fromDatetimeLocal(f.traffic_reset_at),
      cycle_seconds: toSeconds(f.cycle_value, f.cycle_unit),
      cycle_quota_bytes: toBytes(f.cycle_quota_value, f.cycle_quota_unit),
      traffic_quota_bytes: toBytes(f.traffic_quota_value, f.traffic_quota_unit),
      speed_limit_mbps: Math.max(0, Math.round(Number(f.speed_limit_mbps) || 0)),
      client_limit: Math.max(0, Math.round(Number(f.client_limit) || 0)),
      remark: f.remark || null,
    })
    toast?.(t('users.credentials.independentCreated'), 'info')
    cancelGrantEdit()
    await load()
    emit('updated')
  } catch (e) {
    savingGrant.value = false
    toast?.((e as Error).message, 'error')
  } finally {
    savingGrant.value = false
  }
}

function requestDeleteGrant(g: CredentialGrantView, e: MouseEvent) {
  if (isMallGrant(g)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  const el = e.currentTarget as Element
  const doDelete = async () => {
    savingGrant.value = true
    try {
      await api.accessGrants.remove(g.id)
      toast?.(t('users.credentials.instanceDeleted'), 'info')
      cancelGrantEdit()
      await load()
      emit('updated')
    } catch (err) {
      toast?.((err as Error).message, 'error')
    } finally {
      savingGrant.value = false
    }
  }
  if (popover) {
    popover.show(el, t('users.credentials.deleteInstanceConfirm'), doDelete)
  } else {
    void doDelete()
  }
}

// 孤立凭证（已无 AccessGrant）清理入口：删除实例只删 grant 行、不删凭证，
// 删完最后一个实例后的空卡用这里整卡删除。含实例时按钮不渲染，后端也拒绝。
function requestDeleteCredential(c: CredentialView, e: MouseEvent) {
  if (credentialHasMallGrant(c)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  const el = e.currentTarget as Element
  const doDelete = async () => {
    deletingCredentialId.value = c.id
    try {
      await api.credentials.remove(c.id)
      toast?.(t('users.credentials.credentialDeleted'), 'info')
      if (editingId.value === c.id) cancelEdit()
      await load()
      emit('updated')
    } catch (err) {
      toast?.((err as Error).message, 'error')
    } finally {
      deletingCredentialId.value = null
    }
  }
  if (popover) {
    popover.show(el, t('users.credentials.deleteCredentialConfirm'), doDelete)
  } else {
    void doDelete()
  }
}

watch(
  () => [props.open, props.user?.id],
  ([open]) => {
    if (open && props.user) {
      cancelEdit()
      cancelGrantEdit()
      // 空状态下独立开户表单常驻：打开时按当前节点列表初始化默认端点，
      // 否则 setup 期 nodes 为空会留下 endpoint_id=0 的空白下拉。
      grantForm.value = {
        ...emptyGrantForm(),
        endpoint_id: props.nodes[0]?.id || 0,
      }
      void load()
    }
  },
  { immediate: true },
)
</script>

<template>
  <div v-if="open && user" class="modal-overlay active" @mousedown.self="emit('close')">
    <div class="modal max-w-[880px]">
      <div class="modal-header">
        <div class="modal-title">{{ t('users.credentials.title', { name: user.name }) }}</div>
        <button class="modal-close" @click="emit('close')">&times;</button>
      </div>
      <div class="p-5 max-h-[72vh] overflow-y-auto">
        <div v-if="loading" class="text-center text-sm py-6">{{ t('common.loading') }}</div>
        <div v-else-if="loadError" class="text-center text-sm py-6 text-red-400">{{ loadError }}</div>
        <div v-else class="flex flex-col gap-4">
          <!-- 独立新建凭证（credential_mode=new）：无凭证时常驻，是手工开户唯一入口 -->
          <div
            v-if="!credentials.length || creatingIndependent"
            class="flex flex-col gap-3 rounded-lg border border-glass p-3 bg-soft/50"
          >
            <div class="text-xs font-semibold">{{ t('users.credentials.newCredential') }}</div>
            <div v-if="!credentials.length" class="text-xs text-muted">{{ t('users.credentials.empty') }}</div>
            <div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5 text-xs">
              <label class="flex flex-col gap-1">
                <span class="text-muted">{{ t('users.credentials.endpoint') }}</span>
                <select v-model.number="grantForm.endpoint_id" class="form-control text-xs">
                  <option v-for="n in nodes" :key="n.id" :value="n.id">
                    {{ n.node_name || n.tag }} ({{ n.protocol.toUpperCase() }})
                  </option>
                </select>
              </label>
              <label class="flex flex-col gap-1">
                <span class="text-muted">{{ t('users.credentials.status') }}</span>
                <select v-model="grantForm.status" class="form-control text-xs">
                  <option value="active">{{ t('users.credentials.statusActive') }}</option>
                  <option value="pending">{{ t('users.credentials.statusPending') }}</option>
                </select>
              </label>
              <label class="flex flex-col gap-1">
                <span class="text-muted">{{ t('users.credentials.cycleLabel') }}</span>
                <div class="flex gap-1.5">
                  <input v-model.number="grantForm.cycle_value" type="number" min="0" class="form-control text-xs flex-1 min-w-0" />
                  <select v-model="grantForm.cycle_unit" class="form-control text-xs basis-28 shrink-0">
                    <option value="seconds">{{ t('users.credentials.cycleUnitSeconds') }}</option>
                    <option value="minutes">{{ t('users.credentials.cycleUnitMinutes') }}</option>
                    <option value="hours">{{ t('users.credentials.cycleUnitHours') }}</option>
                    <option value="days">{{ t('users.credentials.cycleUnitDays') }}</option>
                    <option value="months">{{ t('users.credentials.cycleUnitMonths') }}</option>
                    <option value="years">{{ t('users.credentials.cycleUnitYears') }}</option>
                  </select>
                </div>
              </label>
              <label class="flex flex-col gap-1">
                <span class="text-muted">{{ t('users.credentials.trafficQuota') }} ({{ t('users.credentials.zeroUnlimitedHint') }})</span>
                <div class="flex gap-1.5">
                  <input v-model.number="grantForm.traffic_quota_value" type="number" min="0" step="0.1" class="form-control text-xs flex-1 min-w-0" />
                  <select v-model="grantForm.traffic_quota_unit" class="form-control text-xs basis-20 shrink-0">
                    <option value="MB">MB</option>
                    <option value="GB">GB</option>
                    <option value="TB">TB</option>
                  </select>
                </div>
              </label>
              <label class="flex flex-col gap-1">
                <span class="text-muted">{{ t('users.credentials.startsAt') }}</span>
                <input v-model="grantForm.starts_at" type="datetime-local" class="form-control text-xs" />
              </label>
              <label class="flex flex-col gap-1">
                <span class="text-muted">{{ t('users.credentials.expiresAt') }}</span>
                <input v-model="grantForm.expires_at" type="datetime-local" class="form-control text-xs" />
              </label>
            </div>
            <div class="flex justify-end gap-2">
              <button v-if="credentials.length" type="button" class="btn btn-secondary btn-sm" :disabled="savingGrant" @click="cancelGrantEdit">
                {{ t('common.cancel') }}
              </button>
              <button type="button" class="btn btn-primary btn-sm" :disabled="savingGrant || !grantForm.endpoint_id" @click="saveIndependentGrant">
                {{ savingGrant ? t('common.loading') : t('common.save') }}
              </button>
            </div>
          </div>
          <div v-if="credentials.length && !creatingIndependent" class="flex justify-end">
            <button type="button" class="btn btn-secondary btn-sm" @click="startCreateIndependent">
              + {{ t('users.credentials.newCredential') }}
            </button>
          </div>
          <div
            v-for="c in credentials"
            :key="c.id"
            class="flex flex-col gap-2.5 rounded-lg border border-glass bg-soft/30 p-3.5"
          >
            <!-- Credential Header -->
            <div class="flex items-center gap-2 text-sm flex-wrap">
              <span class="font-mono text-xs opacity-70">{{ c.id.slice(0, 8) }}</span>
              <span class="rounded bg-soft px-1.5 py-0.5 text-xs uppercase">{{ c.scheme }}</span>
              <span class="rounded px-1.5 py-0.5 text-xs" :class="combinedStateClass(c.combinedState)">
                {{ t('users.credentials.' + c.combinedState) }}
              </span>
              <span
                v-if="credentialHasMallGrant(c)"
                class="rounded bg-blue-500/20 text-blue-300 px-1.5 py-0.5 text-[11px]"
                :title="t('users.credentials.mallLockedHint')"
              >{{ t('users.credentials.sourceMall') }} · {{ t('users.credentials.locked') }}</span>
              <span class="text-xs opacity-60">desired={{ c.desiredState }}</span>
              <span class="text-xs opacity-60">applied={{ c.appliedState }}</span>
              <template v-if="c.deployments?.length">
                <span class="text-xs" :class="c.agentOnline ? 'text-[var(--accent-emerald)]' : 'text-muted'">
                  {{ c.agentOnline ? 'agent online' : 'agent offline' }}
                </span>
              </template>
              <template v-else-if="c.targetAgents?.length">
                <span
                  v-for="ta in c.targetAgents"
                  :key="`${ta.endpointId}:${ta.agentNodeId}`"
                  class="text-xs"
                  :class="ta.agentOnline ? 'text-[var(--accent-emerald)]' : 'text-amber-400'"
                >
                  agent {{ ta.agentName || ta.agentNodeId }}@{{ ta.endpointTag || ('#' + ta.endpointId) }} ({{ ta.agentState }})
                </span>
              </template>
              <span v-else class="text-xs text-muted">{{ t('users.credentials.noTargetAgent') }}</span>
              <span class="flex-1"></span>
              <button
                v-if="creatingGrantCredId !== c.id && !credentialHasMallGrant(c)"
                class="btn btn-secondary btn-sm"
                @click="startCreateGrant(c)"
              >
                + {{ t('users.credentials.addInstance') }}
              </button>
              <button
                v-if="editingId !== c.id && !credentialHasMallGrant(c)"
                class="btn btn-secondary btn-sm"
                @click="startEdit(c)"
              >
                {{ t('users.credentials.edit') }}
              </button>
              <button
                v-if="!grantsOf(c).length && !credentialHasMallGrant(c)"
                type="button"
                class="btn btn-danger btn-sm"
                :disabled="deletingCredentialId === c.id"
                @click="requestDeleteCredential(c, $event)"
              >
                {{ t('users.credentials.deleteCredential') }}
              </button>
            </div>

            <!-- Credential Material -->
            <div class="flex items-center gap-2 text-sm">
              <span class="text-xs opacity-70 w-14 shrink-0">UUID</span>
              <code
                v-if="c.uuid_value"
                class="font-mono text-xs break-all cursor-pointer"
                @click="copyValue(c.uuid_value, 'UUID')"
              >{{ c.uuid_value }}</code>
              <span v-else class="text-xs opacity-50">-</span>
            </div>
            <div class="flex items-center gap-2 text-sm flex-wrap">
              <span class="text-xs opacity-70 w-14 shrink-0">{{ t('users.credentials.userPass') }}</span>
              <code v-if="c.username" class="font-mono text-xs">{{ c.username }}</code>
              <span v-else class="text-xs opacity-50">-</span>
              <span class="text-xs opacity-50">{{ t('users.credentials.passHidden') }}</span>
            </div>

            <!-- Rotate Credential Form -->
            <div v-if="editingId === c.id" class="flex flex-col gap-2 mt-1 rounded border border-glass p-3 bg-soft/40">
              <div class="flex gap-2">
                <input
                  v-model="form.uuid_value"
                  class="form-control font-mono text-xs flex-1"
                  :placeholder="t('users.credentials.uuidPlaceholder')"
                />
                <button class="btn btn-secondary btn-sm shrink-0" @click="form.uuid_value = randomUUID()">
                  {{ t('users.credentials.random') }}
                </button>
              </div>
              <div class="flex gap-2">
                <input
                  v-model="form.username"
                  class="form-control text-xs flex-1 min-w-0"
                  :placeholder="t('users.credentials.usernamePlaceholder')"
                />
                <input
                  v-model="form.password"
                  class="form-control font-mono text-xs flex-1"
                  type="password"
                  autocomplete="new-password"
                  :placeholder="t('users.credentials.passwordPlaceholder')"
                />
                <button class="btn btn-secondary btn-sm shrink-0" @click="form.password = randomPassword()">
                  {{ t('users.credentials.random') }}
                </button>
              </div>
              <div class="text-xs opacity-70">{{ t('users.credentials.editHint') }}</div>
              <div class="flex gap-2 justify-end">
                <button class="btn btn-secondary btn-sm" :disabled="saving" @click="cancelEdit">
                  {{ t('common.cancel') }}
                </button>
                <button class="btn btn-primary btn-sm" :disabled="saving" @click="saveEdit(c)">
                  {{ saving ? t('common.loading') : t('common.save') }}
                </button>
              </div>
            </div>

            <!-- Create New Instance Form -->
            <div
              v-if="creatingGrantCredId === c.id && !credentialHasMallGrant(c)"
              class="flex flex-col gap-3 rounded-lg border border-glass p-3 bg-soft/50 mt-1"
            >
              <div class="text-xs font-semibold">{{ t('users.credentials.addInstance') }}</div>
              <div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5 text-xs">
                <label class="flex flex-col gap-1">
                  <span class="text-muted">{{ t('users.credentials.endpoint') }}</span>
                  <select v-model.number="grantForm.endpoint_id" class="form-control text-xs">
                    <option v-for="n in nodes" :key="n.id" :value="n.id">
                      {{ n.node_name || n.tag }} ({{ n.protocol.toUpperCase() }})
                    </option>
                  </select>
                </label>
                <label class="flex flex-col gap-1">
                  <span class="text-muted">{{ t('users.credentials.status') }}</span>
                  <select v-model="grantForm.status" class="form-control text-xs">
                    <option value="active">{{ t('users.credentials.statusActive') }}</option>
                    <option value="pending">{{ t('users.credentials.statusPending') }}</option>
                  </select>
                </label>
                <label class="flex flex-col gap-1">
                  <span class="text-muted">{{ t('users.credentials.cycleLabel') }}</span>
                  <div class="flex gap-1.5">
                    <input v-model.number="grantForm.cycle_value" type="number" min="0" class="form-control text-xs flex-1 min-w-0" />
                    <select v-model="grantForm.cycle_unit" class="form-control text-xs basis-28 shrink-0">
                      <option value="seconds">{{ t('users.credentials.cycleUnitSeconds') }}</option>
                      <option value="minutes">{{ t('users.credentials.cycleUnitMinutes') }}</option>
                      <option value="hours">{{ t('users.credentials.cycleUnitHours') }}</option>
                      <option value="days">{{ t('users.credentials.cycleUnitDays') }}</option>
                      <option value="months">{{ t('users.credentials.cycleUnitMonths') }}</option>
                      <option value="years">{{ t('users.credentials.cycleUnitYears') }}</option>
                    </select>
                  </div>
                </label>
                <label class="flex flex-col gap-1">
                  <span class="text-muted">{{ t('users.credentials.trafficQuota') }} ({{ t('users.credentials.zeroUnlimitedHint') }})</span>
                  <div class="flex gap-1.5">
                    <input v-model.number="grantForm.traffic_quota_value" type="number" min="0" step="0.1" class="form-control text-xs flex-1 min-w-0" />
                    <select v-model="grantForm.traffic_quota_unit" class="form-control text-xs basis-20 shrink-0">
                      <option value="MB">MB</option>
                      <option value="GB">GB</option>
                      <option value="TB">TB</option>
                    </select>
                  </div>
                </label>
                <label class="flex flex-col gap-1">
                  <span class="text-muted">{{ t('users.credentials.startsAt') }}</span>
                  <input v-model="grantForm.starts_at" type="datetime-local" class="form-control text-xs" />
                </label>
                <label class="flex flex-col gap-1">
                  <span class="text-muted">{{ t('users.credentials.expiresAt') }}</span>
                  <input v-model="grantForm.expires_at" type="datetime-local" class="form-control text-xs" />
                </label>
              </div>
              <div class="flex justify-end gap-2">
                <button class="btn btn-secondary btn-sm" :disabled="savingGrant" @click="cancelGrantEdit">
                  {{ t('common.cancel') }}
                </button>
                <button class="btn btn-primary btn-sm" :disabled="savingGrant || !grantForm.endpoint_id" @click="saveNewGrant(c)">
                  {{ savingGrant ? t('common.loading') : t('common.save') }}
                </button>
              </div>
            </div>

            <!-- Instances (AccessGrants) -->
            <div v-if="grantsOf(c).length" class="flex flex-col gap-2 mt-1 border-t border-glass pt-2.5">
              <div class="text-xs text-muted font-medium">{{ t('users.credentials.instancesTitle') }}</div>
              <div
                v-for="g in grantsOf(c)"
                :key="g.id"
                class="flex flex-col gap-2 rounded-md border border-glass p-2.5 bg-soft/20"
              >
                <div class="flex items-center gap-2 text-xs flex-wrap">
                  <span class="font-medium">{{ g.endpointTag || nodeName(g.endpointId) }}</span>
                  <span v-if="nodeProtocol(g.endpointId)" class="font-mono uppercase opacity-70">{{ nodeProtocol(g.endpointId) }}</span>
                  <span class="rounded px-1.5 py-0.5 text-[11px]" :class="grantStatusClass(g.status)">{{ g.status }}</span>
                  <span
                    v-if="g.externalRef"
                    class="rounded bg-blue-500/20 text-blue-300 px-1.5 py-0.5 text-[11px]"
                    :title="g.externalRef"
                  >{{ t('users.credentials.sourceMall') }}</span>
                  <span v-else class="rounded bg-soft px-1.5 py-0.5 text-[11px] text-muted">{{ t('users.credentials.sourceManual') }}</span>
                  <span
                    v-if="isMallGrant(g)"
                    class="rounded bg-soft px-1.5 py-0.5 text-[11px] text-muted"
                    :title="t('users.credentials.mallLockedHint')"
                  >{{ t('users.credentials.locked') }}</span>
                  <span class="rounded bg-soft px-1.5 py-0.5 text-[11px] text-muted">
                    {{ formatCycle(g.cycleSeconds) }}
                  </span>
                  <span class="text-muted">
                    {{ formatBytes(g.trafficUsedBytes) }} /
                    {{ g.trafficQuotaBytes > 0 ? formatBytes(g.trafficQuotaBytes) : t('users.credentials.unlimited') }}
                  </span>
                  <span v-if="g.expiresAt" class="text-muted">{{ t('users.credentials.expiresAt') }}: {{ formatShortTime(g.expiresAt) }}</span>
                  <span v-else class="text-muted">{{ t('users.credentials.neverExpires') }}</span>
                  <span class="flex-1"></span>
                  <button
                    v-if="editingGrantId !== g.id && !isMallGrant(g)"
                    class="btn btn-secondary btn-sm"
                    @click="startEditGrant(g)"
                  >
                    {{ t('users.credentials.editInstance') }}
                  </button>
                </div>
                <div v-if="isMallGrant(g)" class="text-[11px] text-muted">
                  {{ t('users.credentials.mallLockedHint') }}
                </div>

                <!-- Compact Traffic Progress Bar -->
                <div v-if="g.trafficQuotaBytes > 0" class="w-full h-1.5 rounded-full bg-soft overflow-hidden">
                  <div
                    class="h-full rounded-full transition-all"
                    :class="usagePercent(g) >= 90 ? 'bg-red-400' : usagePercent(g) >= 70 ? 'bg-amber-400' : 'bg-[var(--accent-emerald)]'"
                    :style="{ width: usagePercent(g) + '%' }"
                  ></div>
                </div>

                <!-- Instance Edit Form -->
                <div v-if="editingGrantId === g.id && !isMallGrant(g)" class="flex flex-col gap-3 pt-2 border-t border-glass">
                  <div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5 text-xs">
                    <label class="flex flex-col gap-1">
                      <span class="text-muted">{{ t('users.credentials.status') }}</span>
                      <select v-model="grantForm.status" class="form-control text-xs">
                        <option value="active">{{ t('users.credentials.statusActive') }}</option>
                        <option value="pending">{{ t('users.credentials.statusPending') }}</option>
                        <option value="revoked">{{ t('users.credentials.statusRevoked') }}</option>
                      </select>
                    </label>
                    <label class="flex flex-col gap-1">
                      <span class="text-muted">{{ t('users.credentials.cycleLabel') }}</span>
                      <div class="flex gap-1.5">
                        <input v-model.number="grantForm.cycle_value" type="number" min="0" class="form-control text-xs flex-1 min-w-0" />
                        <select v-model="grantForm.cycle_unit" class="form-control text-xs basis-28 shrink-0">
                          <option value="seconds">{{ t('users.credentials.cycleUnitSeconds') }}</option>
                          <option value="minutes">{{ t('users.credentials.cycleUnitMinutes') }}</option>
                          <option value="hours">{{ t('users.credentials.cycleUnitHours') }}</option>
                          <option value="days">{{ t('users.credentials.cycleUnitDays') }}</option>
                          <option value="months">{{ t('users.credentials.cycleUnitMonths') }}</option>
                          <option value="years">{{ t('users.credentials.cycleUnitYears') }}</option>
                        </select>
                      </div>
                    </label>

                    <label class="flex flex-col gap-1">
                      <span class="text-muted">{{ t('users.credentials.cycleQuota') }} ({{ t('users.credentials.zeroUnlimitedHint') }})</span>
                      <div class="flex gap-1.5">
                        <input v-model.number="grantForm.cycle_quota_value" type="number" min="0" step="0.1" class="form-control text-xs flex-1 min-w-0" />
                        <select v-model="grantForm.cycle_quota_unit" class="form-control text-xs basis-20 shrink-0">
                          <option value="MB">MB</option>
                          <option value="GB">GB</option>
                          <option value="TB">TB</option>
                        </select>
                      </div>
                    </label>
                    <label class="flex flex-col gap-1">
                      <span class="text-muted">{{ t('users.credentials.trafficQuota') }} ({{ t('users.credentials.zeroUnlimitedHint') }})</span>
                      <div class="flex gap-1.5">
                        <input v-model.number="grantForm.traffic_quota_value" type="number" min="0" step="0.1" class="form-control text-xs flex-1 min-w-0" />
                        <select v-model="grantForm.traffic_quota_unit" class="form-control text-xs basis-20 shrink-0">
                          <option value="MB">MB</option>
                          <option value="GB">GB</option>
                          <option value="TB">TB</option>
                        </select>
                      </div>
                    </label>

                    <label class="flex flex-col gap-1">
                      <span class="text-muted">{{ t('users.credentials.trafficUsed') }}</span>
                      <div class="flex gap-1.5">
                        <input v-model.number="grantForm.traffic_used_value" type="number" min="0" step="0.1" class="form-control text-xs flex-1 min-w-0" />
                        <select v-model="grantForm.traffic_used_unit" class="form-control text-xs basis-20 shrink-0">
                          <option value="MB">MB</option>
                          <option value="GB">GB</option>
                          <option value="TB">TB</option>
                        </select>
                        <button type="button" class="btn btn-secondary btn-sm shrink-0" :disabled="savingGrant" @click="resetGrantTraffic(g)">
                          {{ t('users.credentials.resetUsed') }}
                        </button>
                      </div>
                    </label>
                    <div class="grid grid-cols-2 gap-1.5">
                      <label class="flex flex-col gap-1">
                        <span class="text-muted">{{ t('users.credentials.speedLimit') }}</span>
                        <input v-model.number="grantForm.speed_limit_mbps" type="number" min="0" class="form-control text-xs" />
                      </label>
                      <label class="flex flex-col gap-1">
                        <span class="text-muted">{{ t('users.credentials.clientLimit') }}</span>
                        <input v-model.number="grantForm.client_limit" type="number" min="0" class="form-control text-xs" />
                      </label>
                    </div>

                    <label class="flex flex-col gap-1">
                      <span class="text-muted">{{ t('users.credentials.startsAt') }}</span>
                      <div class="flex gap-1.5">
                        <input v-model="grantForm.starts_at" type="datetime-local" class="form-control text-xs flex-1 min-w-0" />
                        <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="grantForm.starts_at = ''">
                          {{ t('users.credentials.clearDate') }}
                        </button>
                      </div>
                    </label>
                    <label class="flex flex-col gap-1">
                      <span class="text-muted">{{ t('users.credentials.expiresAt') }}</span>
                      <div class="flex gap-1.5">
                        <input v-model="grantForm.expires_at" type="datetime-local" class="form-control text-xs flex-1 min-w-0" />
                        <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="grantForm.expires_at = ''">
                          {{ t('users.credentials.clearDate') }}
                        </button>
                      </div>
                    </label>

                    <label class="flex flex-col gap-1 sm:col-span-2">
                      <span class="text-muted">{{ t('users.credentials.trafficResetAt') }}</span>
                      <div class="flex gap-1.5">
                        <input v-model="grantForm.traffic_reset_at" type="datetime-local" class="form-control text-xs flex-1 min-w-0" />
                        <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="grantForm.traffic_reset_at = ''">
                          {{ t('users.credentials.clearDate') }}
                        </button>
                      </div>
                    </label>
                  </div>

                  <div class="flex items-center gap-2 justify-between">
                    <button
                      type="button"
                      class="btn btn-danger btn-sm"
                      :disabled="savingGrant"
                      @click="requestDeleteGrant(g, $event)"
                    >
                      {{ t('users.credentials.deleteInstance') }}
                    </button>
                    <div class="flex gap-2">
                      <button type="button" class="btn btn-secondary btn-sm" :disabled="savingGrant" @click="cancelGrantEdit">
                        {{ t('common.cancel') }}
                      </button>
                      <button type="button" class="btn btn-primary btn-sm" :disabled="savingGrant" @click="saveGrantEdit(g)">
                        {{ savingGrant ? t('common.loading') : t('common.save') }}
                      </button>
                    </div>
                  </div>
                </div>
              </div>
            </div>

            <!-- Deployments -->
            <div v-if="c.deployments?.length" class="flex flex-col gap-1 mt-1 border-t border-glass pt-2">
              <div
                v-for="d in c.deployments"
                :key="`${d.credentialId}:${d.endpointId}:${d.agentNodeId}`"
                class="flex items-center gap-2 text-xs opacity-90 flex-wrap"
              >
                <span class="font-mono">{{ d.endpointTag || ('#' + d.endpointId) }}</span>
                <span class="opacity-70">{{ d.agentName || d.agentNodeId }}</span>
                <span>desired={{ d.desiredState }}</span>
                <span>applied={{ d.appliedState }}</span>
                <span :class="d.agentOnline ? 'text-[var(--accent-emerald)]' : 'text-muted'">{{ d.agentState }}</span>
                <span v-if="d.lastSyncAt" class="opacity-70">{{ d.lastSyncAt }}</span>
                <span v-if="d.lastError" class="text-red-400 truncate max-w-[220px]" :title="d.lastError">{{ d.lastError }}</span>
              </div>
            </div>
            <div v-if="!grantsOf(c).length && !c.deployments?.length" class="text-xs text-amber-400 mt-1">
              {{ t('users.credentials.noGrantDeploy') }}
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
