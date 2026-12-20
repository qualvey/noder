<script setup lang="ts">
// 用户接入点与凭证管理弹窗（钥匙入口）：
// 接入点（AccessGrant）参数与凭证（Credential）材料是两个聚合、分别保存；
// 新建接入点走弹窗顶部统一表单一次原子提交（新建/选择已有凭证）。
import { computed, inject, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, ApiError } from '../api'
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
// 统一新建接入点表单（P1-A）：一个入口、一个表单，按模式组装 payload——
// new=原子新建凭证（材料留空后端生成），existing=给已有凭证绑新接入点。
const creatingAccessPoint = ref(false)
const createMode = ref<'new' | 'existing'>('new')
const createCredentialId = ref('')
const createMaterial = ref({ uuid_value: '', username: '', password: '' })
const highlightedGrantId = ref<string | null>(null)
// 独立创建凭证（P2-A）：无入口机先建 pending_binding 孤立凭证，部署邮箱可手输。
const creatingStandalone = ref(false)
const savingStandalone = ref(false)
const standaloneForm = ref<{ scheme: 'vless' | 'tuic' | 'socks'; email: string; uuid_value: string; username: string; password: string }>({
  scheme: 'vless',
  email: '',
  uuid_value: '',
  username: '',
  password: '',
})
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

function normProto(p?: string | null) {
  return (p || '').toLowerCase().trim()
}

// 与后端 expectedSchemeForProtocol 一致（P1-B3 前端预检，后端仍做硬校验）。
function credentialSchemeCompatible(c: CredentialView, endpointId: number) {
  const scheme = normProto(c.scheme)
  if (!scheme) return true
  switch (normProto(nodeProtocol(endpointId))) {
    case 'socks':
    case 'socks5':
      return scheme === 'socks'
    case 'tuic':
      return scheme === 'tuic'
    case 'vless':
      return scheme === 'vless'
    case 'anytls':
      return scheme === 'vless' || scheme === 'anytls'
    default:
      return true
  }
}

// 已有凭证不可选原因（统一表单 existing 下拉置灰）：商城锁定 > 协议不匹配 > 重复绑定。
function credentialDisabledReason(c: CredentialView): string | null {
  if (credentialHasMallGrant(c)) return t('users.credentials.mallLockedSelectHint')
  if (!credentialSchemeCompatible(c, grantForm.value.endpoint_id)) return t('users.credentials.protocolMismatch')
  const bound = grantsOf(c).some(
    (g) => g.endpointId === grantForm.value.endpoint_id && (g.status === 'active' || g.status === 'pending'),
  )
  if (bound) return t('users.credentials.duplicateBindHint')
  return null
}

function credentialOptionLabel(c: CredentialView): string {
  const material = c.uuid_value || c.username || '-'
  const binding = grantsOf(c).length
    ? t('users.credentials.bindingCount', { count: grantsOf(c).length })
    : t('users.credentials.orphanBadge')
  const reason = credentialDisabledReason(c)
  return `${c.scheme} · ${material} · ${binding}${reason ? ` · ${reason}` : ''}`
}

function endpointNamesOf(c: CredentialView): string[] {
  const seen = new Set<string>()
  const names: string[] = []
  for (const g of grantsOf(c)) {
    const name = g.endpointTag || nodeName(g.endpointId)
    if (!seen.has(name)) {
      seen.add(name)
      names.push(name)
    }
  }
  return names
}

// 材料编辑影响提示按绑定范围三档（孤立不下发 / 单绑定下发到该入口机 / 共享列清单）。
function editHintFor(c: CredentialView): string {
  const grants = grantsOf(c)
  if (!grants.length) return t('users.credentials.editHintOrphan')
  const names = endpointNamesOf(c)
  if (grants.length === 1) return t('users.credentials.editHintSingle', { endpoint: names[0] || '' })
  return t('users.credentials.editHintShared', { count: grants.length, endpoints: names.join(', ') })
}

function deploymentsForGrant(c: CredentialView, g: CredentialGrantView) {
  return (c.deployments || []).filter((d) => d.endpointId === g.endpointId)
}

function unmatchedDeployments(c: CredentialView) {
  const boundEndpoints = new Set(grantsOf(c).map((g) => g.endpointId))
  return (c.deployments || []).filter((d) => !boundEndpoints.has(d.endpointId))
}

// 新建表单材料字段按入口机协议显隐（R8）：socks=用户名+密码，tuic=UUID+密码，其余=UUID。
const createNodeProtocol = computed(() => normProto(nodeProtocol(grantForm.value.endpoint_id)))
const showCreateUuid = computed(() => createNodeProtocol.value !== 'socks' && createNodeProtocol.value !== 'socks5')
const showCreateUsername = computed(() => createNodeProtocol.value === 'socks' || createNodeProtocol.value === 'socks5')
const showCreatePassword = computed(
  () => createNodeProtocol.value === 'tuic' || createNodeProtocol.value === 'socks' || createNodeProtocol.value === 'socks5',
)

// 独立凭证材料字段按所选 scheme 显隐（与后端校验一致）。
const showStandaloneUuid = computed(() => standaloneForm.value.scheme !== 'socks')
const showStandaloneUsername = computed(() => standaloneForm.value.scheme === 'socks')
const showStandalonePassword = computed(() => standaloneForm.value.scheme !== 'vless')

// 切入口机后已选凭证变为不可选时清空选择，避免提交必然 400/409 的组合。
watch(
  () => grantForm.value.endpoint_id,
  () => {
    if (!creatingAccessPoint.value || createMode.value !== 'existing' || !createCredentialId.value) return
    const c = credentials.value.find((x) => x.id === createCredentialId.value)
    if (c && credentialDisabledReason(c)) createCredentialId.value = ''
  },
)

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
    // 新用户空壳：直接展开统一新建接入点表单，一步开通（场景 1）。
    if (!credentials.value.length && !creatingAccessPoint.value) startCreateAccessPoint()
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
    toast?.(t(grantsOf(c).length ? 'users.credentials.rotated' : 'users.credentials.rotatedNoDeploy'), 'info')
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
  cancelCreateAccessPoint()
  cancelStandalone()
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

function resetCreateState() {
  createMode.value = 'new'
  createCredentialId.value = ''
  createMaterial.value = { uuid_value: '', username: '', password: '' }
}

function cancelCreateAccessPoint() {
  creatingAccessPoint.value = false
  resetCreateState()
}

function cancelGrantEdit() {
  editingGrantId.value = null
  cancelCreateAccessPoint()
  cancelStandalone()
}

function resetStandalone() {
  standaloneForm.value = { scheme: 'vless', email: '', uuid_value: '', username: '', password: '' }
}

function cancelStandalone() {
  creatingStandalone.value = false
  resetStandalone()
}

function startCreateStandalone() {
  editingGrantId.value = null
  cancelEdit()
  cancelCreateAccessPoint()
  resetStandalone()
  creatingStandalone.value = true
  void nextTick(() => {
    document.getElementById('standalone-credential-form')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  })
}

async function saveStandaloneCredential() {
  if (!props.user) return
  savingStandalone.value = true
  try {
    const f = standaloneForm.value
    const created = await api.credentials.create({
      user_id: props.user.id,
      scheme: f.scheme,
      ...(f.email.trim() ? { email: f.email.trim() } : {}),
      ...(showStandaloneUuid.value && f.uuid_value.trim() ? { uuid_value: f.uuid_value.trim() } : {}),
      ...(showStandaloneUsername.value && f.username.trim() ? { username: f.username.trim() } : {}),
      ...(showStandalonePassword.value && f.password.trim() ? { password: f.password.trim() } : {}),
    })
    toast?.(t('users.credentials.credentialCreatedOrphan'), 'info')
    cancelStandalone()
    await load()
    emit('updated')
    await nextTick(() => {
      document.getElementById(`credential-${created.id}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
    })
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    savingStandalone.value = false
  }
}

// 统一新建接入点入口：无参 = 默认新建凭证模式；带凭证 = 预填 existing 模式
// （孤立凭证卡「以此新建接入点」与任一凭证卡的快捷入口共用此动线，表单只有一份在弹窗顶部）。
function startCreateAccessPoint(prefill?: CredentialView) {
  if (prefill && credentialHasMallGrant(prefill)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  editingGrantId.value = null
  cancelEdit()
  cancelStandalone()
  resetCreateState()
  creatingAccessPoint.value = true
  if (prefill) {
    createMode.value = 'existing'
    createCredentialId.value = prefill.id
    const usedEndpoints = new Set(grantsOf(prefill).map((g) => g.endpointId))
    const available =
      props.nodes.find((n) => !usedEndpoints.has(n.id) && credentialSchemeCompatible(prefill, n.id)) ||
      props.nodes.find((n) => credentialSchemeCompatible(prefill, n.id))
    grantForm.value = {
      ...emptyGrantForm(),
      endpoint_id: available?.id || props.nodes[0]?.id || 0,
    }
  } else {
    const usedEndpoints = new Set(credentials.value.flatMap((c) => grantsOf(c).map((g) => g.endpointId)))
    const available = props.nodes.find((n) => !usedEndpoints.has(n.id))
    grantForm.value = {
      ...emptyGrantForm(),
      endpoint_id: available?.id || props.nodes[0]?.id || 0,
    }
  }
  void nextTick(() => {
    document.getElementById('create-access-point-form')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  })
}

// 接入点卡「编辑材料」：不复制材料字段，只定位到其引用凭证卡的编辑区（单一材料入口）。
function focusCredentialMaterial(c: CredentialView) {
  if (credentialHasMallGrant(c)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  cancelGrantEdit()
  startEdit(c)
  void nextTick(() => {
    document.getElementById(`credential-${c.id}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
  })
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

// 统一新建接入点提交（P1-A）：一次原子 POST，按 createMode 组装 payload。
// new 模式只传非空手输材料（留空由后端按协议生成）；前端不做格式校验，
// 非法 UUID 等由后端 400 回显。重复绑定 409 映射为「换新凭证」提示。
async function saveAccessPoint() {
  if (!props.user || !grantForm.value.endpoint_id) return
  if (createMode.value === 'existing' && !createCredentialId.value) return
  savingGrant.value = true
  try {
    const f = grantForm.value
    const base = {
      user_id: props.user.id,
      endpoint_id: f.endpoint_id,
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
    }
    let created
    if (createMode.value === 'existing') {
      created = await api.accessGrants.create({
        ...base,
        credential_mode: 'existing',
        credential_id: createCredentialId.value,
      })
    } else {
      const m = createMaterial.value
      created = await api.accessGrants.create({
        ...base,
        credential_mode: 'new',
        ...(showCreateUuid.value && m.uuid_value.trim() ? { uuid_value: m.uuid_value.trim() } : {}),
        ...(showCreateUsername.value && m.username.trim() ? { username: m.username.trim() } : {}),
        ...(showCreatePassword.value && m.password.trim() ? { password: m.password.trim() } : {}),
      })
    }
    toast?.(t('users.credentials.accessPointCreated'), 'info')
    highlightedGrantId.value = created.id
    cancelGrantEdit()
    await load()
    emit('updated')
    await nextTick(() => {
      document.getElementById(`grant-${created.id}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
    })
  } catch (e) {
    const err = e as ApiError
    if (err instanceof ApiError && err.status === 409 && err.message.includes('already exists')) {
      toast?.(t('users.credentials.duplicateBindHint'), 'error')
    } else {
      toast?.(err.message, 'error')
    }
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
      highlightedGrantId.value = null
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
      // 空状态下统一新建表单在 load() 后自动展开：此处先按当前节点列表
      // 初始化默认端点，否则 setup 期 nodes 为空会留下 endpoint_id=0 的空白下拉。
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
          <!-- 统一新建接入点表单（P1-A）：顶部唯一入口，空状态下 load() 后自动展开 -->
          <div
            v-if="creatingAccessPoint"
            id="create-access-point-form"
            class="flex flex-col gap-3 rounded-lg border border-glass p-3 bg-soft/50"
          >
            <div class="text-xs font-semibold">{{ t('users.credentials.newAccessPoint') }}</div>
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
            <!-- 凭证模式分段：新建凭证（可选材料，留空自动生成）/ 选择已有凭证 -->
            <div v-if="credentials.length" class="flex gap-2">
              <button type="button" class="btn btn-sm" :class="createMode === 'new' ? 'btn-primary' : 'btn-secondary'" @click="createMode = 'new'">
                {{ t('users.credentials.credentialModeNew') }}
              </button>
              <button type="button" class="btn btn-sm" :class="createMode === 'existing' ? 'btn-primary' : 'btn-secondary'" @click="createMode = 'existing'">
                {{ t('users.credentials.credentialModeExisting') }}
              </button>
            </div>
            <template v-if="createMode === 'new'">
              <div v-if="showCreateUuid" class="flex gap-2">
                <input
                  v-model="createMaterial.uuid_value"
                  class="form-control font-mono text-xs flex-1 min-w-0"
                  :placeholder="t('users.credentials.materialUuidPlaceholder')"
                />
                <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="createMaterial.uuid_value = randomUUID()">
                  {{ t('users.credentials.random') }}
                </button>
              </div>
              <div v-if="showCreateUsername || showCreatePassword" class="flex flex-col sm:flex-row gap-2">
                <input
                  v-if="showCreateUsername"
                  v-model="createMaterial.username"
                  class="form-control text-xs flex-1 min-w-0"
                  :placeholder="t('users.credentials.materialUsernamePlaceholder')"
                />
                <template v-if="showCreatePassword">
                  <input
                    v-model="createMaterial.password"
                    class="form-control font-mono text-xs flex-1 min-w-0"
                    type="password"
                    autocomplete="new-password"
                    :placeholder="t('users.credentials.materialPasswordPlaceholder')"
                  />
                  <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="createMaterial.password = randomPassword()">
                    {{ t('users.credentials.random') }}
                  </button>
                </template>
              </div>
            </template>
            <label v-else class="flex flex-col gap-1 text-xs">
              <span class="text-muted">{{ t('users.credentials.existingCredentialLabel') }}</span>
              <select v-model="createCredentialId" class="form-control text-xs">
                <option value="" disabled>{{ t('users.credentials.existingCredentialLabel') }}</option>
                <option v-for="c in credentials" :key="c.id" :value="c.id" :disabled="!!credentialDisabledReason(c)">
                  {{ credentialOptionLabel(c) }}
                </option>
              </select>
            </label>
            <div class="flex justify-end gap-2">
              <button type="button" class="btn btn-secondary btn-sm" :disabled="savingGrant" @click="cancelGrantEdit">
                {{ t('common.cancel') }}
              </button>
              <button
                type="button"
                class="btn btn-primary btn-sm"
                :disabled="savingGrant || !grantForm.endpoint_id || (createMode === 'existing' && !createCredentialId)"
                @click="saveAccessPoint"
              >
                {{ savingGrant ? t('common.loading') : t('users.credentials.newAccessPoint') }}
              </button>
            </div>
          </div>
          <div v-if="!creatingAccessPoint && !creatingStandalone" class="flex flex-col gap-2">
            <div v-if="!credentials.length" class="text-xs text-muted">{{ t('users.credentials.empty') }}</div>
            <div class="flex justify-end gap-2">
              <button type="button" class="btn btn-secondary btn-sm" @click="startCreateStandalone">
                + {{ t('users.credentials.credentialModeNew') }}
              </button>
              <button type="button" class="btn btn-secondary btn-sm" @click="startCreateAccessPoint()">
                + {{ t('users.credentials.newAccessPoint') }}
              </button>
            </div>
          </div>
          <!-- 独立创建凭证（P2-A）：先建待绑定孤立凭证，部署邮箱可手输 -->
          <div
            v-if="creatingStandalone"
            id="standalone-credential-form"
            class="flex flex-col gap-3 rounded-lg border border-glass p-3 bg-soft/50"
          >
            <div class="text-xs font-semibold">{{ t('users.credentials.newStandaloneCredential') }}</div>
            <div class="text-xs text-muted">{{ t('users.credentials.standaloneHint') }}</div>
            <div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5 text-xs">
              <label class="flex flex-col gap-1">
                <span class="text-muted">{{ t('users.credentials.schemeLabel') }}</span>
                <select v-model="standaloneForm.scheme" class="form-control text-xs">
                  <option value="vless">VLESS</option>
                  <option value="tuic">TUIC</option>
                  <option value="socks">SOCKS</option>
                </select>
              </label>
              <label class="flex flex-col gap-1">
                <span class="text-muted">{{ t('users.credentials.deploymentEmail') }}</span>
                <input
                  v-model="standaloneForm.email"
                  class="form-control font-mono text-xs"
                  :placeholder="t('users.credentials.deploymentEmailPlaceholder')"
                />
              </label>
            </div>
            <div v-if="showStandaloneUuid" class="flex gap-2">
              <input
                v-model="standaloneForm.uuid_value"
                class="form-control font-mono text-xs flex-1 min-w-0"
                :placeholder="t('users.credentials.materialUuidPlaceholder')"
              />
              <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="standaloneForm.uuid_value = randomUUID()">
                {{ t('users.credentials.random') }}
              </button>
            </div>
            <div v-if="showStandaloneUsername || showStandalonePassword" class="flex flex-col sm:flex-row gap-2">
              <input
                v-if="showStandaloneUsername"
                v-model="standaloneForm.username"
                class="form-control text-xs flex-1 min-w-0"
                :placeholder="t('users.credentials.materialUsernamePlaceholder')"
              />
              <template v-if="showStandalonePassword">
                <input
                  v-model="standaloneForm.password"
                  class="form-control font-mono text-xs flex-1 min-w-0"
                  type="password"
                  autocomplete="new-password"
                  :placeholder="t('users.credentials.materialPasswordPlaceholder')"
                />
                <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="standaloneForm.password = randomPassword()">
                  {{ t('users.credentials.random') }}
                </button>
              </template>
            </div>
            <div class="flex justify-end gap-2">
              <button type="button" class="btn btn-secondary btn-sm" :disabled="savingStandalone" @click="cancelStandalone">
                {{ t('common.cancel') }}
              </button>
              <button type="button" class="btn btn-primary btn-sm" :disabled="savingStandalone" @click="saveStandaloneCredential">
                {{ savingStandalone ? t('common.loading') : t('users.credentials.newStandaloneCredential') }}
              </button>
            </div>
          </div>
          <div
            v-for="c in credentials"
            :id="`credential-${c.id}`"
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
                class="rounded px-1.5 py-0.5 text-[11px]"
                :class="grantsOf(c).length ? 'bg-soft text-muted' : 'bg-amber-500/15 text-amber-400'"
              >
                {{ grantsOf(c).length ? t('users.credentials.bindingCount', { count: grantsOf(c).length }) : t('users.credentials.orphanBadge') }}
              </span>
              <span
                v-if="credentialHasMallGrant(c)"
                class="rounded bg-primary/15 text-primary px-1.5 py-0.5 text-[11px]"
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
                v-if="!credentialHasMallGrant(c)"
                class="btn btn-secondary btn-sm"
                @click="startCreateAccessPoint(c)"
              >
                + {{ t('users.credentials.addInstance') }}
              </button>
              <button
                v-else
                class="btn btn-secondary btn-sm"
                disabled
                :title="t('users.credentials.mallLockedHint')"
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
                v-else-if="editingId !== c.id"
                class="btn btn-secondary btn-sm"
                disabled
                :title="t('users.credentials.mallLockedHint')"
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

            <div v-if="credentialHasMallGrant(c)" class="text-xs text-muted">
              {{ t('users.credentials.mallLockedHint') }}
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
              <div class="text-xs opacity-70">{{ editHintFor(c) }}</div>
              <div class="flex gap-2 justify-end">
                <button class="btn btn-secondary btn-sm" :disabled="saving" @click="cancelEdit">
                  {{ t('common.cancel') }}
                </button>
                <button class="btn btn-primary btn-sm" :disabled="saving" @click="saveEdit(c)">
                  {{ saving ? t('common.loading') : grantsOf(c).length ? t('users.credentials.confirmRotate') : t('common.save') }}
                </button>
              </div>
            </div>

            <!-- Instances (AccessGrants) -->
            <div v-if="grantsOf(c).length" class="flex flex-col gap-2 mt-1 border-t border-glass pt-2.5">
              <div class="text-xs text-muted font-medium">{{ t('users.credentials.instancesTitle') }}</div>
              <div
                v-for="g in grantsOf(c)"
                :id="`grant-${g.id}`"
                :key="g.id"
                class="flex flex-col gap-2 rounded-md border border-glass p-2.5 bg-soft/20"
                :class="highlightedGrantId === g.id ? 'ring-1 ring-primary' : ''"
              >
                <div class="flex items-center gap-2 text-xs flex-wrap">
                  <span class="font-medium">{{ g.endpointTag || nodeName(g.endpointId) }}</span>
                  <span v-if="nodeProtocol(g.endpointId)" class="font-mono uppercase opacity-70">{{ nodeProtocol(g.endpointId) }}</span>
                  <span class="rounded px-1.5 py-0.5 text-[11px]" :class="grantStatusClass(g.status)">{{ g.status }}</span>
                  <span
                    v-if="g.externalRef"
                    class="rounded bg-primary/15 text-primary px-1.5 py-0.5 text-[11px]"
                    :title="g.externalRef"
                  >{{ t('users.credentials.sourceMall') }}</span>
                  <span v-else class="rounded bg-soft px-1.5 py-0.5 text-[11px] text-muted">{{ t('users.credentials.sourceManual') }}</span>
                  <span
                    v-if="isMallGrant(g)"
                    class="rounded bg-soft px-1.5 py-0.5 text-[11px] text-muted"
                    :title="t('users.credentials.mallLockedHint')"
                  >{{ t('users.credentials.locked') }}</span>
                  <span
                    v-if="grantsOf(c).length >= 2"
                    class="rounded bg-amber-500/15 text-amber-400 px-1.5 py-0.5 text-[11px]"
                  >{{ t('users.credentials.sharedBadge', { count: grantsOf(c).length }) }}</span>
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

                <!-- 引用凭证只读摘要（材料单一入口：编辑去凭证卡编辑区，不在接入点卡复制字段） -->
                <div class="flex items-center gap-2 text-[11px] text-muted flex-wrap">
                  <span>{{ t('users.credentials.referencedCredential') }}:</span>
                  <span class="uppercase">{{ c.scheme }}</span>
                  <code
                    v-if="c.uuid_value"
                    class="font-mono cursor-pointer"
                    @click="copyValue(c.uuid_value, 'UUID')"
                  >{{ c.uuid_value }}</code>
                  <code v-else-if="c.username" class="font-mono">{{ c.username }}</code>
                  <span v-else>-</span>
                  <span class="flex-1"></span>
                  <button
                    v-if="!credentialHasMallGrant(c)"
                    type="button"
                    class="btn btn-secondary btn-sm"
                    @click="focusCredentialMaterial(c)"
                  >
                    {{ t('users.credentials.edit') }}
                  </button>
                </div>

                <!-- 该入口机部署（按 endpointId 从凭证部署中过滤归位） -->
                <div v-if="deploymentsForGrant(c, g).length" class="flex flex-col gap-1">
                  <div class="text-[11px] text-muted">{{ t('users.credentials.deploymentsTitle') }}</div>
                  <div
                    v-for="d in deploymentsForGrant(c, g)"
                    :key="`${d.credentialId}:${d.endpointId}:${d.agentNodeId}`"
                    class="flex items-center gap-2 text-[11px] opacity-90 flex-wrap"
                  >
                    <span class="opacity-70">{{ d.agentName || d.agentNodeId }}</span>
                    <span>desired={{ d.desiredState }}</span>
                    <span>applied={{ d.appliedState }}</span>
                    <span :class="d.agentOnline ? 'text-[var(--accent-emerald)]' : 'text-muted'">{{ d.agentState }}</span>
                    <span v-if="d.lastSyncAt" class="opacity-70">{{ d.lastSyncAt }}</span>
                    <span v-if="d.lastError" class="text-red-400 truncate max-w-[220px]" :title="d.lastError">{{ d.lastError }}</span>
                  </div>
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

            <!-- Deployments：已归位到对应接入点卡（按 endpointId），此处仅留无对应接入点的残留部署 -->
            <div v-if="unmatchedDeployments(c).length" class="flex flex-col gap-1 mt-1 border-t border-glass pt-2">
              <div
                v-for="d in unmatchedDeployments(c)"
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
