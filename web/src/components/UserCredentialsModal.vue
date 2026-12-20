<script setup lang="ts">
// 用户接入点与凭证管理弹窗（钥匙入口）：
// 接入点（AccessGrant）参数与凭证（Credential）材料是两个聚合、分别保存；
// 新建接入点走弹窗顶部统一表单一次原子提交（新建/选择已有凭证）。
// 列表以接入点为主行（完整可用节点=入口机×凭证），孤立凭证单独成区；
// 同一时刻只有一个编辑面，材料只有一个编辑入口（编辑材料面板）。
import { computed, inject, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api, ApiError } from '../api'
import type { CredentialGrantView, CredentialOverview, Node, User } from '../types'
import { PopoverKey, ToastKey } from '../injectionKeys'
import { randomPassword, randomUUID } from '../utils'
import AppSelect, { type AppSelectOption } from './AppSelect.vue'
import AppIcon from './AppIcon.vue'
import LoadingSpinner from './LoadingSpinner.vue'

const props = defineProps<{
  open: boolean
  user: User | null
  nodes: Node[]
}>()

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'updated'): void
}>()

const { t, locale } = useI18n()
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
// 从某张凭证卡定向进入新建面板时记住来源，面板顶部显示定向提示条并预选已有凭证。
const createDirectedFor = ref<string | null>(null)
// 切入口机导致已选凭证不可用被清空时，给一次内联提示。
const createSelectionCleared = ref(false)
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
const highlightedCredentialId = ref<string | null>(null)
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
  return d.toLocaleDateString(locale.value, { year: 'numeric', month: '2-digit', day: '2-digit' })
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

function credentialMaterial(c: CredentialView): string {
  return c.uuid_value || c.username || '-'
}

// chip/选项里的截断材料：前 4…后 4（完整值点击复制/悬停查看）。
function shortMaterial(value: string): string {
  const v = value.trim()
  if (!v) return '-'
  if (v.length <= 12) return v
  return `${v.slice(0, 4)}…${v.slice(-4)}`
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

// 已有凭证不可选原因分类（统一表单 existing 下拉置灰）：
// 商城锁定 > 协议不匹配 > 重复绑定（同入口机已绑同一凭证且 active/pending）。
type CredentialDisabledKind = 'mall' | 'protocol' | 'duplicate'
function credentialDisabledKind(c: CredentialView): CredentialDisabledKind | null {
  if (credentialHasMallGrant(c)) return 'mall'
  if (!credentialSchemeCompatible(c, grantForm.value.endpoint_id)) return 'protocol'
  const bound = grantsOf(c).some(
    (g) => g.endpointId === grantForm.value.endpoint_id && (g.status === 'active' || g.status === 'pending'),
  )
  if (bound) return 'duplicate'
  return null
}

function credentialDisabledReason(c: CredentialView): string | null {
  switch (credentialDisabledKind(c)) {
    case 'mall': return t('users.credentials.mallLockedSelectHint')
    case 'protocol': return t('users.credentials.protocolMismatch')
    case 'duplicate': return t('users.credentials.duplicateBindHint')
    default: return null
  }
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

// 接入点行的部署点状态：命中部署在线=online，命中部署离线=offline，
// 无命中部署则回退到该入口机的目标 Agent，再无任何部署信息看凭证级在线信号。
function deploymentStateForGrant(c: CredentialView, g: CredentialGrantView): 'online' | 'offline' | 'none' {
  const deps = deploymentsForGrant(c, g)
  if (deps.some((d) => d.agentOnline)) return 'online'
  if (deps.length) return 'offline'
  const ta = (c.targetAgents || []).find((x) => x.endpointId === g.endpointId)
  if (ta) return ta.agentOnline ? 'online' : 'offline'
  if (!c.deployments?.length && !c.targetAgents?.length) return c.agentOnline ? 'online' : 'none'
  return 'none'
}

function grantStatusText(status: string): string {
  if (status === 'active') return t('users.credentials.statusActive')
  if (status === 'pending' || status === 'pending_procurement') return t('users.credentials.statusPending')
  if (status === 'revoked') return t('users.credentials.statusRevoked')
  return status
}

function grantStatusPillClass(status: string): string {
  if (status === 'active') return 'border-emerald/30 bg-emerald/15 text-emerald'
  if (status === 'pending' || status === 'pending_procurement') return 'border-amber/30 bg-amber/15 text-amber'
  if (status === 'revoked' || status === 'expired' || status === 'exhausted') return 'border-rose/30 bg-rose/15 text-rose'
  return 'border-glass bg-soft text-muted'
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

// 材料编辑字段按凭证 scheme 显隐（与新建口径对齐）：vless=UUID，tuic=UUID+密码，socks=账号+密码。
const editingCredential = computed(() => credentials.value.find((c) => c.id === editingId.value) ?? null)
const editScheme = computed(() => normProto(editingCredential.value?.scheme))
const showEditUuid = computed(() => editScheme.value !== 'socks')
const showEditUsername = computed(() => editScheme.value === 'socks')
const showEditPassword = computed(() => editScheme.value !== 'vless')

// 主列表派生：以接入点（grant）为主行、孤立凭证单独成区，计数全部由数据派生。
interface GrantRow {
  credential: CredentialView
  grant: CredentialGrantView
}
const grantRows = computed<GrantRow[]>(() =>
  credentials.value.flatMap((c) => grantsOf(c).map((grant) => ({ credential: c, grant }))),
)
const orphanCredentials = computed(() => credentials.value.filter((c) => !grantsOf(c).length))
const totalGrants = computed(() => grantRows.value.length)
const directedCredential = computed(() =>
  createDirectedFor.value ? credentials.value.find((c) => c.id === createDirectedFor.value) ?? null : null,
)

// 选择框选项（全部走共用 AppSelect，触发器/菜单只用 styles.css token，明暗主题自动跟随）。
const nodeOptions = computed<AppSelectOption<number>[]>(() =>
  props.nodes.map((n) => ({
    value: n.id,
    label: n.node_name || n.tag || `#${n.id}`,
    ...(n.protocol ? { badge: n.protocol.toUpperCase(), badgeTone: 'cyan' as const } : {}),
  })),
)
const createStatusOptions = computed<AppSelectOption<string>[]>(() => [
  { value: 'active', label: t('users.credentials.statusActive') },
  { value: 'pending', label: t('users.credentials.statusPending') },
])
const editStatusOptions = computed<AppSelectOption<string>[]>(() => [
  { value: 'active', label: t('users.credentials.statusActive') },
  { value: 'pending', label: t('users.credentials.statusPending') },
  { value: 'revoked', label: t('users.credentials.statusRevoked') },
])
const cycleUnitOptions = computed<AppSelectOption<CycleUnit>[]>(() => [
  { value: 'seconds', label: t('users.credentials.cycleUnitSeconds') },
  { value: 'minutes', label: t('users.credentials.cycleUnitMinutes') },
  { value: 'hours', label: t('users.credentials.cycleUnitHours') },
  { value: 'days', label: t('users.credentials.cycleUnitDays') },
  { value: 'months', label: t('users.credentials.cycleUnitMonths') },
  { value: 'years', label: t('users.credentials.cycleUnitYears') },
])
const trafficUnitOptions: AppSelectOption<TrafficUnit>[] = [
  { value: 'MB', label: 'MB' },
  { value: 'GB', label: 'GB' },
  { value: 'TB', label: 'TB' },
]
const schemeOptions: AppSelectOption<'vless' | 'tuic' | 'socks'>[] = [
  { value: 'vless', label: 'VLESS' },
  { value: 'tuic', label: 'TUIC' },
  { value: 'socks', label: 'SOCKS' },
]
// 已有凭证富选项：截断材料 + scheme 徽章；副行绑定信息（商城锁定行改为锁定说明）；
// 右侧原因徽章（协议不匹配/同入口已绑定为 amber，商城锁定为 muted 锁）。
const existingCredentialOptions = computed<AppSelectOption<string>[]>(() =>
  credentials.value.map((c) => {
    const kind = credentialDisabledKind(c)
    const grants = grantsOf(c)
    const sep = locale.value.startsWith('en') ? ', ' : '、'
    const bindingText = grants.length
      ? `${t('users.credentials.bindingCount', { count: grants.length })} · ${endpointNamesOf(c).join(sep)}`
      : t('users.credentials.orphanBadge')
    return {
      value: c.id,
      label: shortMaterial(credentialMaterial(c)),
      monoLabel: true,
      badge: c.scheme.toUpperCase(),
      badgeTone: 'cyan' as const,
      sublabel: kind === 'mall' ? t('users.credentials.mallLockedSelectHint') : bindingText,
      disabled: !!kind,
      ...(kind === 'protocol'
        ? { trailingBadge: t('users.credentials.protocolMismatch'), trailingBadgeTone: 'amber' as const }
        : {}),
      ...(kind === 'duplicate'
        ? { trailingBadge: t('users.credentials.duplicateBindShort'), trailingBadgeTone: 'amber' as const }
        : {}),
      ...(kind === 'mall' ? { trailingIcon: 'lock' } : {}),
    }
  }),
)

// 切入口机后已选凭证变为不可选时清空选择，避免提交必然 400/409 的组合，并留一次内联提示。
watch(
  () => grantForm.value.endpoint_id,
  () => {
    createSelectionCleared.value = false
    if (!creatingAccessPoint.value || createMode.value !== 'existing' || !createCredentialId.value) return
    const c = credentials.value.find((x) => x.id === createCredentialId.value)
    if (c && credentialDisabledReason(c)) {
      createCredentialId.value = ''
      createSelectionCleared.value = true
    }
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
  // 同一时刻只有一个编辑面：打开材料编辑时关掉其余编辑面。
  editingGrantId.value = null
  cancelCreateAccessPoint()
  cancelStandalone()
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
  cancelEdit()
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
  createDirectedFor.value = null
  createSelectionCleared.value = false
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
    highlightedCredentialId.value = created.id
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
    createDirectedFor.value = prefill.id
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

// 接入点行「编辑材料」：不复制材料字段，只打开唯一材料编辑面（单一材料入口）。
function focusCredentialMaterial(c: CredentialView) {
  if (credentialHasMallGrant(c)) {
    toast?.(t('users.credentials.mallLockedHint'), 'error')
    return
  }
  cancelGrantEdit()
  startEdit(c)
  void nextTick(() => {
    document.getElementById(`material-edit-${c.id}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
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
    <div class="modal max-w-[980px]" role="dialog" aria-modal="true" :aria-label="t('users.credentials.title', { name: user.name })">
      <!-- 头部：标题 + 计数汇总 + 新建入口（唯一主按钮） -->
      <div class="flex flex-col gap-3 border-b border-glass pb-4 sm:flex-row sm:items-start sm:justify-between">
        <div class="min-w-0">
          <h2 class="truncate text-lg font-semibold text-main">{{ t('users.credentials.title', { name: user.name }) }}</h2>
          <p class="mt-0.5 text-xs text-muted">
            {{ t('users.credentials.summary', { grants: totalGrants, credentials: credentials.length, orphans: orphanCredentials.length }) }}
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2 sm:justify-end sm:shrink-0">
          <button
            type="button"
            class="btn btn-primary h-9"
            :disabled="loading"
            :aria-expanded="creatingAccessPoint"
            @click="creatingAccessPoint ? cancelGrantEdit() : startCreateAccessPoint()"
          >
            + {{ t('users.credentials.newAccessPoint') }}
          </button>
          <button
            type="button"
            class="btn btn-secondary h-9"
            :disabled="loading"
            :aria-expanded="creatingStandalone"
            @click="creatingStandalone ? cancelStandalone() : startCreateStandalone()"
          >
            + {{ t('users.credentials.newStandaloneCredential') }}
          </button>
          <button type="button" class="modal-close" :aria-label="t('common.close')" @click="emit('close')">&times;</button>
        </div>
      </div>

      <div class="max-h-[74vh] overflow-y-auto pt-4">
        <LoadingSpinner v-if="loading" accent :text="t('common.loading')" />
        <div v-else-if="loadError" class="py-8 text-center text-sm text-rose">{{ loadError }}</div>
        <div v-else class="flex flex-col gap-5">
          <!-- 统一新建接入点面板（P1-A）：顶部唯一入口；空状态下 load() 后自动展开 -->
          <section
            v-if="creatingAccessPoint"
            id="create-access-point-form"
            class="rounded-xl border border-glass bg-soft/50 p-4"
          >
            <div class="flex items-center justify-between gap-2">
              <h3 class="text-sm font-semibold text-main">{{ t('users.credentials.newAccessPoint') }}</h3>
              <span class="font-mono text-[10px] uppercase tracking-[0.18em] text-dim">Access Grant</span>
            </div>
            <div
              v-if="directedCredential"
              class="mt-3 rounded-lg border border-primary/30 bg-primary/10 px-3 py-2 text-xs text-primary"
            >
              {{ t('users.credentials.createForCredentialHint', { material: shortMaterial(credentialMaterial(directedCredential)) }) }}
            </div>
            <p v-if="!credentials.length" class="mt-2 text-xs text-muted">{{ t('users.credentials.empty') }}</p>

            <div class="mt-3 grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div class="flex min-w-0 flex-col gap-1.5 text-xs">
                <span class="text-muted">{{ t('users.credentials.endpoint') }}</span>
                <AppSelect
                  v-model="grantForm.endpoint_id"
                  :options="nodeOptions"
                  :placeholder="t('users.credentials.endpoint')"
                  :aria-label="t('users.credentials.endpoint')"
                  menu-min-width="280px"
                  class="w-full"
                />
              </div>

              <div class="flex min-w-0 flex-col gap-1.5">
                <span class="text-xs text-muted">{{ t('users.credentials.sourceLabel') }}</span>
                <div v-if="credentials.length" class="flex gap-1 rounded-[10px] border border-glass bg-input p-1">
                  <button
                    type="button"
                    class="flex-1 rounded-md border px-2 py-1.5 text-xs leading-tight transition-colors"
                    :class="createMode === 'new' ? 'border-primary/40 bg-primary/15 font-medium text-primary' : 'border-transparent text-muted hover:text-main'"
                    :aria-pressed="createMode === 'new'"
                    @click="createMode = 'new'"
                  >
                    {{ t('users.credentials.createSourceNew') }}
                  </button>
                  <button
                    type="button"
                    class="flex-1 rounded-md border px-2 py-1.5 text-xs leading-tight transition-colors"
                    :class="createMode === 'existing' ? 'border-primary/40 bg-primary/15 font-medium text-primary' : 'border-transparent text-muted hover:text-main'"
                    :aria-pressed="createMode === 'existing'"
                    @click="createMode = 'existing'"
                  >
                    {{ t('users.credentials.credentialModeExisting') }}
                  </button>
                </div>

                <template v-if="createMode === 'new'">
                  <div v-if="showCreateUuid" class="flex gap-2">
                    <input
                      v-model="createMaterial.uuid_value"
                      class="form-control min-w-0 flex-1 font-mono text-xs"
                      :aria-label="t('users.credentials.materialUuidPlaceholder')"
                      :placeholder="t('users.credentials.materialUuidPlaceholder')"
                    />
                    <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="createMaterial.uuid_value = randomUUID()">
                      {{ t('users.credentials.random') }}
                    </button>
                  </div>
                  <div v-if="showCreateUsername || showCreatePassword" class="flex flex-col gap-2">
                    <input
                      v-if="showCreateUsername"
                      v-model="createMaterial.username"
                      class="form-control text-xs"
                      :aria-label="t('users.credentials.materialUsernamePlaceholder')"
                      :placeholder="t('users.credentials.materialUsernamePlaceholder')"
                    />
                    <div v-if="showCreatePassword" class="flex gap-2">
                      <input
                        v-model="createMaterial.password"
                        class="form-control min-w-0 flex-1 font-mono text-xs"
                        type="password"
                        autocomplete="new-password"
                        :aria-label="t('users.credentials.materialPasswordPlaceholder')"
                        :placeholder="t('users.credentials.materialPasswordPlaceholder')"
                      />
                      <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="createMaterial.password = randomPassword()">
                        {{ t('users.credentials.random') }}
                      </button>
                    </div>
                  </div>
                </template>

                <template v-else>
                  <AppSelect
                    v-model="createCredentialId"
                    :options="existingCredentialOptions"
                    :placeholder="t('users.credentials.credentialModeExisting')"
                    :aria-label="t('users.credentials.existingCredentialLabel')"
                    menu-min-width="340px"
                    class="w-full"
                  />
                  <p v-if="createSelectionCleared" class="text-[11px] leading-snug text-amber">
                    {{ t('users.credentials.selectionClearedHint') }}
                  </p>
                </template>
              </div>
            </div>

            <div class="mt-4 flex flex-col gap-3 border-t border-glass pt-3">
              <div>
                <h4 class="text-xs font-semibold text-main">{{ t('users.credentials.groupStatusValidity') }}</h4>
                <div class="mt-2 grid grid-cols-1 gap-2.5 text-xs sm:grid-cols-2 lg:grid-cols-4">
                  <div class="flex min-w-0 flex-col gap-1.5">
                    <span class="text-muted">{{ t('users.credentials.status') }}</span>
                    <AppSelect
                      v-model="grantForm.status"
                      :options="createStatusOptions"
                      :aria-label="t('users.credentials.status')"
                      class="w-full"
                    />
                  </div>
                  <div class="flex min-w-0 flex-col gap-1.5">
                    <span class="text-muted">{{ t('users.credentials.startsAt') }}</span>
                    <input v-model="grantForm.starts_at" type="datetime-local" class="form-control text-xs" />
                  </div>
                  <div class="flex min-w-0 flex-col gap-1.5">
                    <span class="text-muted">{{ t('users.credentials.expiresAt') }}</span>
                    <input v-model="grantForm.expires_at" type="datetime-local" class="form-control text-xs" />
                  </div>
                  <div class="flex min-w-0 flex-col gap-1.5">
                    <span class="text-muted">{{ t('users.credentials.trafficResetAt') }}</span>
                    <input v-model="grantForm.traffic_reset_at" type="datetime-local" class="form-control text-xs" />
                  </div>
                </div>
              </div>
              <div>
                <h4 class="text-xs font-semibold text-main">{{ t('users.credentials.groupBillingTraffic') }}</h4>
                <div class="mt-2 grid grid-cols-1 gap-2.5 text-xs sm:grid-cols-2 lg:grid-cols-3">
                  <div class="flex min-w-0 flex-col gap-1.5">
                    <span class="text-muted">{{ t('users.credentials.cycleLabel') }}</span>
                    <div class="flex gap-1.5">
                      <input v-model.number="grantForm.cycle_value" type="number" min="0" class="form-control min-w-0 flex-1 text-xs" />
                      <AppSelect
                        v-model="grantForm.cycle_unit"
                        :options="cycleUnitOptions"
                        size="compact"
                        menu-min-width="112px"
                        :aria-label="t('users.credentials.cycleLabel')"
                        class="w-[104px] shrink-0"
                      />
                    </div>
                  </div>
                  <div class="flex min-w-0 flex-col gap-1.5">
                    <span class="text-muted">{{ t('users.credentials.cycleQuota') }} ({{ t('users.credentials.zeroUnlimitedHint') }})</span>
                    <div class="flex gap-1.5">
                      <input v-model.number="grantForm.cycle_quota_value" type="number" min="0" step="0.1" class="form-control min-w-0 flex-1 text-xs" />
                      <AppSelect
                        v-model="grantForm.cycle_quota_unit"
                        :options="trafficUnitOptions"
                        size="compact"
                        :aria-label="t('users.credentials.cycleQuota')"
                        class="w-[72px] shrink-0"
                      />
                    </div>
                  </div>
                  <div class="flex min-w-0 flex-col gap-1.5">
                    <span class="text-muted">{{ t('users.credentials.trafficQuota') }} ({{ t('users.credentials.zeroUnlimitedHint') }})</span>
                    <div class="flex gap-1.5">
                      <input v-model.number="grantForm.traffic_quota_value" type="number" min="0" step="0.1" class="form-control min-w-0 flex-1 text-xs" />
                      <AppSelect
                        v-model="grantForm.traffic_quota_unit"
                        :options="trafficUnitOptions"
                        size="compact"
                        :aria-label="t('users.credentials.trafficQuota')"
                        class="w-[72px] shrink-0"
                      />
                    </div>
                  </div>
                  <div class="flex min-w-0 flex-col gap-1.5">
                    <span class="text-muted">{{ t('users.credentials.speedLimit') }}</span>
                    <input v-model.number="grantForm.speed_limit_mbps" type="number" min="0" class="form-control text-xs" />
                  </div>
                  <div class="flex min-w-0 flex-col gap-1.5">
                    <span class="text-muted">{{ t('users.credentials.clientLimit') }}</span>
                    <input v-model.number="grantForm.client_limit" type="number" min="0" class="form-control text-xs" />
                  </div>
                </div>
              </div>
            </div>

            <div class="mt-4 flex justify-end gap-2">
              <button type="button" class="btn btn-secondary" :disabled="savingGrant" @click="cancelGrantEdit">
                {{ t('common.cancel') }}
              </button>
              <button
                type="button"
                class="btn btn-primary"
                :disabled="savingGrant || !grantForm.endpoint_id || (createMode === 'existing' && !createCredentialId)"
                @click="saveAccessPoint"
              >
                {{ savingGrant ? t('common.loading') : t('users.credentials.createAccessPoint') }}
              </button>
            </div>
          </section>

          <!-- 独立创建凭证（P2-A）：先建待绑定孤立凭证，部署邮箱可手输 -->
          <section
            v-if="creatingStandalone"
            id="standalone-credential-form"
            class="flex flex-col gap-3 rounded-xl border border-glass bg-soft/50 p-4"
          >
            <div class="flex items-center justify-between gap-2">
              <h3 class="text-sm font-semibold text-main">{{ t('users.credentials.newStandaloneCredential') }}</h3>
              <span class="font-mono text-[10px] uppercase tracking-[0.18em] text-dim">Credential</span>
            </div>
            <p class="text-xs text-muted">{{ t('users.credentials.standaloneHint') }}</p>
            <div class="grid grid-cols-1 gap-2.5 text-xs sm:grid-cols-2">
              <div class="flex min-w-0 flex-col gap-1.5">
                <span class="text-muted">{{ t('users.credentials.schemeLabel') }}</span>
                <AppSelect
                  v-model="standaloneForm.scheme"
                  :options="schemeOptions"
                  :aria-label="t('users.credentials.schemeLabel')"
                  class="w-full"
                />
              </div>
              <div class="flex min-w-0 flex-col gap-1.5">
                <span class="text-muted">{{ t('users.credentials.deploymentEmail') }}</span>
                <input
                  v-model="standaloneForm.email"
                  class="form-control font-mono text-xs"
                  :aria-label="t('users.credentials.deploymentEmail')"
                  :placeholder="t('users.credentials.deploymentEmailPlaceholder')"
                />
              </div>
            </div>
            <div v-if="showStandaloneUuid" class="flex gap-2">
              <input
                v-model="standaloneForm.uuid_value"
                class="form-control min-w-0 flex-1 font-mono text-xs"
                :aria-label="t('users.credentials.materialUuidPlaceholder')"
                :placeholder="t('users.credentials.materialUuidPlaceholder')"
              />
              <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="standaloneForm.uuid_value = randomUUID()">
                {{ t('users.credentials.random') }}
              </button>
            </div>
            <div v-if="showStandaloneUsername || showStandalonePassword" class="flex flex-col gap-2 sm:flex-row">
              <input
                v-if="showStandaloneUsername"
                v-model="standaloneForm.username"
                class="form-control min-w-0 flex-1 text-xs"
                :aria-label="t('users.credentials.materialUsernamePlaceholder')"
                :placeholder="t('users.credentials.materialUsernamePlaceholder')"
              />
              <div v-if="showStandalonePassword" class="flex min-w-0 flex-1 gap-2">
                <input
                  v-model="standaloneForm.password"
                  class="form-control min-w-0 flex-1 font-mono text-xs"
                  type="password"
                  autocomplete="new-password"
                  :aria-label="t('users.credentials.materialPasswordPlaceholder')"
                  :placeholder="t('users.credentials.materialPasswordPlaceholder')"
                />
                <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="standaloneForm.password = randomPassword()">
                  {{ t('users.credentials.random') }}
                </button>
              </div>
            </div>
            <div class="flex justify-end gap-2">
              <button type="button" class="btn btn-secondary" :disabled="savingStandalone" @click="cancelStandalone">
                {{ t('common.cancel') }}
              </button>
              <button type="button" class="btn btn-primary" :disabled="savingStandalone" @click="saveStandaloneCredential">
                {{ savingStandalone ? t('common.loading') : t('users.credentials.newStandaloneCredential') }}
              </button>
            </div>
          </section>

          <!-- 唯一材料编辑面（换料）：按凭证 scheme 显隐字段；后果预览按孤立/单绑定/共享三档变样 -->
          <section
            v-if="editingCredential"
            :id="`material-edit-${editingCredential.id}`"
            class="flex flex-col gap-3 rounded-xl border border-glass bg-soft/50 p-4"
          >
            <div class="flex min-w-0 flex-wrap items-center gap-2">
              <h3 class="text-sm font-semibold text-main">{{ t('users.credentials.edit') }}</h3>
              <span class="inline-flex items-center gap-1.5 whitespace-nowrap rounded-md border border-glass bg-input px-2 py-0.5 font-mono text-[11px] text-main">
                <span class="rounded bg-soft px-1 py-px text-[9px] uppercase text-muted">{{ editingCredential.scheme }}</span>
                {{ shortMaterial(credentialMaterial(editingCredential)) }}
              </span>
            </div>
            <div v-if="showEditUuid" class="flex gap-2">
              <input
                v-model="form.uuid_value"
                class="form-control min-w-0 flex-1 font-mono text-xs"
                :aria-label="t('users.credentials.uuidPlaceholder')"
                :placeholder="t('users.credentials.uuidPlaceholder')"
              />
              <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="form.uuid_value = randomUUID()">
                {{ t('users.credentials.random') }}
              </button>
            </div>
            <div v-if="showEditUsername || showEditPassword" class="flex flex-col gap-2 sm:flex-row">
              <input
                v-if="showEditUsername"
                v-model="form.username"
                class="form-control min-w-0 flex-1 text-xs"
                :aria-label="t('users.credentials.usernamePlaceholder')"
                :placeholder="t('users.credentials.usernamePlaceholder')"
              />
              <div v-if="showEditPassword" class="flex min-w-0 flex-1 gap-2">
                <input
                  v-model="form.password"
                  class="form-control min-w-0 flex-1 font-mono text-xs"
                  type="password"
                  autocomplete="new-password"
                  :aria-label="t('users.credentials.passwordPlaceholder')"
                  :placeholder="t('users.credentials.passwordPlaceholder')"
                />
                <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="form.password = randomPassword()">
                  {{ t('users.credentials.random') }}
                </button>
              </div>
            </div>
            <div
              class="flex items-start gap-2 rounded-lg border px-3 py-2.5 text-xs leading-snug"
              :class="grantsOf(editingCredential).length === 0
                ? 'border-glass bg-soft/40 text-muted'
                : grantsOf(editingCredential).length === 1
                  ? 'border-primary/30 bg-primary/10 text-primary'
                  : 'border-amber/40 bg-amber/10 text-amber'"
            >
              <AppIcon v-if="grantsOf(editingCredential).length >= 2" name="alert" :size="15" class="mt-px shrink-0" />
              <p>{{ editHintFor(editingCredential) }}</p>
            </div>
            <div class="flex justify-end gap-2">
              <button type="button" class="btn btn-secondary" :disabled="saving" @click="cancelEdit">
                {{ t('common.cancel') }}
              </button>
              <button
                v-if="grantsOf(editingCredential).length >= 2"
                type="button"
                class="inline-flex h-9 items-center rounded-lg border border-amber/50 bg-amber/10 px-4 text-sm font-medium text-amber transition-colors hover:bg-amber/20 disabled:cursor-not-allowed disabled:opacity-50"
                :disabled="saving"
                @click="saveEdit(editingCredential)"
              >
                {{ saving ? t('common.loading') : t('users.credentials.confirmRotateShared', { count: grantsOf(editingCredential).length }) }}
              </button>
              <button v-else type="button" class="btn btn-primary" :disabled="saving" @click="saveEdit(editingCredential)">
                {{ saving ? t('common.loading') : grantsOf(editingCredential).length ? t('users.credentials.confirmRotate') : t('common.save') }}
              </button>
            </div>
          </section>

          <!-- 空状态回落：无凭证且面板已关时，一步开通入口常驻 -->
          <div
            v-if="!credentials.length && !creatingAccessPoint && !creatingStandalone"
            class="rounded-xl border border-dashed border-glass p-6 text-center"
          >
            <p class="text-sm text-muted">{{ t('users.credentials.empty') }}</p>
            <button type="button" class="btn btn-primary mt-3" @click="startCreateAccessPoint()">
              + {{ t('users.credentials.newAccessPoint') }}
            </button>
          </div>

          <!-- 已授权接入点：以 grant 为主行 -->
          <section v-if="credentials.length">
            <div class="flex items-baseline gap-2">
              <h3 class="text-sm font-semibold text-main">{{ t('users.credentials.instancesTitle') }}</h3>
              <span class="flex-1"></span>
              <span class="font-mono text-[10px] uppercase tracking-[0.18em] text-dim">{{ totalGrants }} grants</span>
            </div>
            <div v-if="grantRows.length" class="mt-2 flex flex-col gap-2">
              <article
                v-for="{ credential: c, grant: g } in grantRows"
                :id="`grant-${g.id}`"
                :key="g.id"
                class="rounded-xl border border-glass bg-soft/30 px-3.5 py-3"
                :class="highlightedGrantId === g.id ? 'bg-primary/5 ring-1 ring-primary' : ''"
              >
                <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1.5">
                  <span class="whitespace-nowrap text-sm font-medium text-main">{{ g.endpointTag || nodeName(g.endpointId) }}</span>
                  <span
                    v-if="nodeProtocol(g.endpointId)"
                    class="whitespace-nowrap rounded border border-accent-cyan/30 bg-accent-cyan/15 px-1.5 py-px font-mono text-[10px] font-medium uppercase text-accent-cyan"
                  >{{ nodeProtocol(g.endpointId) }}</span>

                  <template v-if="isMallGrant(g)">
                    <span class="inline-flex items-center gap-1 whitespace-nowrap rounded-full border border-glass bg-soft px-2 py-0.5 text-[11px] text-muted">
                      <AppIcon name="lock" :size="11" class="shrink-0" />
                      {{ t('users.credentials.sourceMall') }} · {{ t('users.credentials.locked') }}
                    </span>
                    <span class="min-w-[220px] flex-1 text-xs leading-snug text-muted xl:text-right">{{ t('users.credentials.mallLockedHint') }}</span>
                  </template>

                  <template v-else>
                    <span class="inline-flex items-center gap-1.5 whitespace-nowrap rounded-full border px-2 py-0.5 text-[11px] font-medium" :class="grantStatusPillClass(g.status)">
                      <span class="h-1.5 w-1.5 rounded-full bg-current"></span>
                      {{ grantStatusText(g.status) }}
                    </span>
                    <button
                      v-if="c.uuid_value"
                      type="button"
                      class="inline-flex max-w-full items-center gap-1.5 whitespace-nowrap rounded-md border border-glass bg-input px-2 py-0.5 font-mono text-[11px] text-main transition-colors hover:border-primary/40 hover:text-primary"
                      :title="c.uuid_value"
                      @click="copyValue(c.uuid_value, 'UUID')"
                    >
                      <span class="rounded bg-soft px-1 py-px text-[9px] uppercase text-muted">{{ c.scheme }}</span>
                      <span class="truncate">{{ shortMaterial(credentialMaterial(c)) }}</span>
                    </button>
                    <span
                      v-else
                      class="inline-flex max-w-full items-center gap-1.5 whitespace-nowrap rounded-md border border-glass bg-input px-2 py-0.5 font-mono text-[11px] text-main"
                    >
                      <span class="rounded bg-soft px-1 py-px text-[9px] uppercase text-muted">{{ c.scheme }}</span>
                      <span class="truncate">{{ shortMaterial(credentialMaterial(c)) }}</span>
                    </span>
                    <span
                      v-if="grantsOf(c).length >= 2"
                      class="whitespace-nowrap rounded-full border border-amber/40 bg-amber/10 px-2 py-0.5 text-[11px] font-medium text-amber"
                    >{{ t('users.credentials.sharedBadge', { count: grantsOf(c).length }) }}</span>
                    <span class="whitespace-nowrap font-mono text-[11px] text-muted">
                      {{ formatBytes(g.trafficUsedBytes) }} / {{ g.trafficQuotaBytes > 0 ? formatBytes(g.trafficQuotaBytes) : t('users.credentials.unlimited') }}
                    </span>
                    <span class="whitespace-nowrap text-[11px] text-muted">
                      {{ g.expiresAt ? formatShortTime(g.expiresAt) : t('users.credentials.neverExpires') }}
                    </span>
                    <span
                      class="inline-flex items-center gap-1.5 whitespace-nowrap text-[11px]"
                      :class="deploymentStateForGrant(c, g) === 'online' ? 'text-primary' : deploymentStateForGrant(c, g) === 'offline' ? 'text-amber' : 'text-muted'"
                    >
                      <span
                        class="h-1.5 w-1.5 rounded-full"
                        :class="deploymentStateForGrant(c, g) === 'online' ? 'bg-primary' : deploymentStateForGrant(c, g) === 'offline' ? 'bg-amber' : 'bg-dim'"
                      ></span>
                      {{ deploymentStateForGrant(c, g) === 'online'
                        ? t('users.credentials.agentOnline')
                        : deploymentStateForGrant(c, g) === 'offline'
                          ? t('users.credentials.agentOffline')
                          : t('users.credentials.agentNone') }}
                    </span>
                    <span class="flex-1"></span>
                    <button type="button" class="btn btn-secondary btn-sm" @click="startEditGrant(g)">
                      {{ t('users.credentials.editInstance') }}
                    </button>
                    <button type="button" class="btn btn-secondary btn-sm" @click="focusCredentialMaterial(c)">
                      {{ t('users.credentials.edit') }}
                    </button>
                  </template>
                </div>

                <!-- 流量条（配额为 0 = 不限，不画） -->
                <div
                  v-if="!isMallGrant(g) && g.trafficQuotaBytes > 0"
                  class="mt-2.5 h-1.5 w-full overflow-hidden rounded-full bg-glass"
                  :title="`${formatBytes(g.trafficUsedBytes)} / ${formatBytes(g.trafficQuotaBytes)}`"
                >
                  <div
                    class="h-full rounded-full transition-all"
                    :class="usagePercent(g) >= 90 ? 'bg-rose' : usagePercent(g) >= 70 ? 'bg-amber' : 'bg-emerald'"
                    :style="{ width: usagePercent(g) + '%' }"
                  ></div>
                </div>

                <!-- 该入口机部署明细（命中本 grant 的 deployment） -->
                <div v-if="!isMallGrant(g) && deploymentsForGrant(c, g).length" class="mt-2 flex flex-col gap-0.5 border-t border-glass pt-2">
                  <div
                    v-for="d in deploymentsForGrant(c, g)"
                    :key="`${d.credentialId}:${d.endpointId}:${d.agentNodeId}`"
                    class="flex flex-wrap items-center gap-x-2 text-[11px] text-muted"
                  >
                    <span>{{ d.agentName || d.agentNodeId }}</span>
                    <span>desired={{ d.desiredState }}</span>
                    <span>applied={{ d.appliedState }}</span>
                    <span :class="d.agentOnline ? 'text-emerald' : ''">{{ d.agentState }}</span>
                    <span v-if="d.lastSyncAt" class="opacity-70">{{ d.lastSyncAt }}</span>
                    <span v-if="d.lastError" class="max-w-[260px] truncate text-rose" :title="d.lastError">{{ d.lastError }}</span>
                  </div>
                </div>

                <!-- 无对应接入点的残留部署：挂在该凭证的首个接入点行下，避免信息丢失 -->
                <div
                  v-if="!isMallGrant(g) && grantsOf(c)[0]?.id === g.id && unmatchedDeployments(c).length"
                  class="mt-2 flex flex-col gap-0.5 border-t border-glass pt-2"
                >
                  <div
                    v-for="d in unmatchedDeployments(c)"
                    :key="`${d.credentialId}:${d.endpointId}:${d.agentNodeId}`"
                    class="flex flex-wrap items-center gap-x-2 text-[11px] text-muted"
                  >
                    <span class="font-mono">{{ d.endpointTag || ('#' + d.endpointId) }}</span>
                    <span>{{ d.agentName || d.agentNodeId }}</span>
                    <span>desired={{ d.desiredState }}</span>
                    <span>applied={{ d.appliedState }}</span>
                    <span :class="d.agentOnline ? 'text-emerald' : ''">{{ d.agentState }}</span>
                    <span v-if="d.lastSyncAt" class="opacity-70">{{ d.lastSyncAt }}</span>
                    <span v-if="d.lastError" class="max-w-[260px] truncate text-rose" :title="d.lastError">{{ d.lastError }}</span>
                  </div>
                </div>

                <!-- 编辑接入点面板（行内展开）：只改 grant 参数，endpoint 不可改 -->
                <div v-if="editingGrantId === g.id && !isMallGrant(g)" class="mt-3 flex flex-col gap-3 border-t border-glass pt-3">
                  <div class="flex min-w-0 flex-wrap items-center gap-2 text-xs">
                    <span class="text-muted">{{ t('users.credentials.referencedCredential') }}:</span>
                    <span class="inline-flex items-center gap-1.5 whitespace-nowrap rounded-md border border-glass bg-input px-2 py-0.5 font-mono text-[11px] text-main">
                      <span class="rounded bg-soft px-1 py-px text-[9px] uppercase text-muted">{{ c.scheme }}</span>
                      {{ shortMaterial(credentialMaterial(c)) }}
                    </span>
                    <span class="flex-1"></span>
                    <button type="button" class="btn btn-secondary btn-sm" @click="focusCredentialMaterial(c)">
                      {{ t('users.credentials.edit') }}
                    </button>
                  </div>

                  <div>
                    <h4 class="text-xs font-semibold text-main">{{ t('users.credentials.groupStatusValidity') }}</h4>
                    <div class="mt-2 grid grid-cols-1 gap-2.5 text-xs sm:grid-cols-2 lg:grid-cols-4">
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.status') }}</span>
                        <AppSelect
                          v-model="grantForm.status"
                          :options="editStatusOptions"
                          :aria-label="t('users.credentials.status')"
                          class="w-full"
                        />
                      </div>
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.startsAt') }}</span>
                        <div class="flex gap-1.5">
                          <input v-model="grantForm.starts_at" type="datetime-local" class="form-control min-w-0 flex-1 text-xs" />
                          <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="grantForm.starts_at = ''">
                            {{ t('users.credentials.clearDate') }}
                          </button>
                        </div>
                      </div>
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.expiresAt') }}</span>
                        <div class="flex gap-1.5">
                          <input v-model="grantForm.expires_at" type="datetime-local" class="form-control min-w-0 flex-1 text-xs" />
                          <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="grantForm.expires_at = ''">
                            {{ t('users.credentials.clearDate') }}
                          </button>
                        </div>
                      </div>
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.trafficResetAt') }}</span>
                        <div class="flex gap-1.5">
                          <input v-model="grantForm.traffic_reset_at" type="datetime-local" class="form-control min-w-0 flex-1 text-xs" />
                          <button type="button" class="btn btn-secondary btn-sm shrink-0" @click="grantForm.traffic_reset_at = ''">
                            {{ t('users.credentials.clearDate') }}
                          </button>
                        </div>
                      </div>
                    </div>
                  </div>

                  <div>
                    <h4 class="text-xs font-semibold text-main">{{ t('users.credentials.groupBillingTraffic') }}</h4>
                    <div class="mt-2 grid grid-cols-1 gap-2.5 text-xs sm:grid-cols-2 lg:grid-cols-3">
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.cycleLabel') }}</span>
                        <div class="flex gap-1.5">
                          <input v-model.number="grantForm.cycle_value" type="number" min="0" class="form-control min-w-0 flex-1 text-xs" />
                          <AppSelect
                            v-model="grantForm.cycle_unit"
                            :options="cycleUnitOptions"
                            size="compact"
                            menu-min-width="112px"
                            :aria-label="t('users.credentials.cycleLabel')"
                            class="w-[104px] shrink-0"
                          />
                        </div>
                      </div>
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.cycleQuota') }} ({{ t('users.credentials.zeroUnlimitedHint') }})</span>
                        <div class="flex gap-1.5">
                          <input v-model.number="grantForm.cycle_quota_value" type="number" min="0" step="0.1" class="form-control min-w-0 flex-1 text-xs" />
                          <AppSelect
                            v-model="grantForm.cycle_quota_unit"
                            :options="trafficUnitOptions"
                            size="compact"
                            :aria-label="t('users.credentials.cycleQuota')"
                            class="w-[72px] shrink-0"
                          />
                        </div>
                      </div>
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.trafficQuota') }} ({{ t('users.credentials.zeroUnlimitedHint') }})</span>
                        <div class="flex gap-1.5">
                          <input v-model.number="grantForm.traffic_quota_value" type="number" min="0" step="0.1" class="form-control min-w-0 flex-1 text-xs" />
                          <AppSelect
                            v-model="grantForm.traffic_quota_unit"
                            :options="trafficUnitOptions"
                            size="compact"
                            :aria-label="t('users.credentials.trafficQuota')"
                            class="w-[72px] shrink-0"
                          />
                        </div>
                      </div>
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.trafficUsed') }}</span>
                        <div class="flex gap-1.5">
                          <input v-model.number="grantForm.traffic_used_value" type="number" min="0" step="0.1" class="form-control min-w-0 flex-1 text-xs" />
                          <AppSelect
                            v-model="grantForm.traffic_used_unit"
                            :options="trafficUnitOptions"
                            size="compact"
                            :aria-label="t('users.credentials.trafficUsed')"
                            class="w-[72px] shrink-0"
                          />
                          <button type="button" class="btn btn-secondary btn-sm shrink-0" :disabled="savingGrant" @click="resetGrantTraffic(g)">
                            {{ t('users.credentials.resetUsed') }}
                          </button>
                        </div>
                      </div>
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.speedLimit') }}</span>
                        <input v-model.number="grantForm.speed_limit_mbps" type="number" min="0" class="form-control text-xs" />
                      </div>
                      <div class="flex min-w-0 flex-col gap-1.5">
                        <span class="text-muted">{{ t('users.credentials.clientLimit') }}</span>
                        <input v-model.number="grantForm.client_limit" type="number" min="0" class="form-control text-xs" />
                      </div>
                    </div>
                  </div>

                  <div class="flex flex-wrap items-center justify-between gap-2">
                    <button
                      type="button"
                      class="btn btn-danger btn-sm"
                      :disabled="savingGrant"
                      @click="requestDeleteGrant(g, $event)"
                    >
                      {{ t('users.credentials.deleteInstance') }}
                    </button>
                    <div class="flex gap-2">
                      <button type="button" class="btn btn-secondary" :disabled="savingGrant" @click="cancelGrantEdit">
                        {{ t('common.cancel') }}
                      </button>
                      <button type="button" class="btn btn-primary" :disabled="savingGrant" @click="saveGrantEdit(g)">
                        {{ savingGrant ? t('common.loading') : t('users.credentials.saveAccessPoint') }}
                      </button>
                    </div>
                  </div>
                </div>
              </article>
            </div>
            <p v-else class="mt-2 text-xs text-muted">{{ t('users.credentials.noAccessPoints') }}</p>
          </section>

          <!-- 待绑定凭证：已无任何接入点引用的孤立凭证单独成区 -->
          <section v-if="orphanCredentials.length">
            <div class="flex flex-wrap items-center gap-2">
              <h3 class="text-sm font-semibold text-main">{{ t('users.credentials.orphanSectionTitle') }}</h3>
              <span class="whitespace-nowrap rounded-full border border-amber/40 bg-amber/10 px-2 py-0.5 text-[11px] font-medium text-amber">
                {{ t('users.credentials.orphanCount', { count: orphanCredentials.length }) }}
              </span>
            </div>
            <div class="mt-2 flex flex-col gap-2">
              <article
                v-for="c in orphanCredentials"
                :id="`credential-${c.id}`"
                :key="c.id"
                class="rounded-xl border border-glass bg-soft/30 px-3.5 py-3"
                :class="highlightedCredentialId === c.id ? 'bg-primary/5 ring-1 ring-primary' : ''"
              >
                <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1.5">
                  <button
                    v-if="c.uuid_value"
                    type="button"
                    class="inline-flex max-w-full items-center gap-1.5 whitespace-nowrap rounded-md border border-glass bg-input px-2 py-0.5 font-mono text-[11px] text-main transition-colors hover:border-primary/40 hover:text-primary"
                    :title="c.uuid_value"
                    @click="copyValue(c.uuid_value, 'UUID')"
                  >
                    <span class="truncate">{{ shortMaterial(credentialMaterial(c)) }}</span>
                  </button>
                  <span
                    v-else
                    class="inline-flex max-w-full items-center whitespace-nowrap rounded-md border border-glass bg-input px-2 py-0.5 font-mono text-[11px] text-main"
                  >
                    <span class="truncate">{{ shortMaterial(credentialMaterial(c)) }}</span>
                  </span>
                  <span class="whitespace-nowrap rounded border border-accent-cyan/30 bg-accent-cyan/15 px-1.5 py-px font-mono text-[10px] font-medium uppercase text-accent-cyan">{{ c.scheme }}</span>
                  <span class="whitespace-nowrap rounded-full border border-amber/40 bg-amber/10 px-2 py-0.5 text-[11px] font-medium text-amber">{{ t('users.credentials.orphanBadge') }}</span>
                  <span class="text-xs text-muted">{{ t('users.credentials.notBoundYet') }}</span>
                  <span class="flex-1"></span>
                  <button
                    type="button"
                    class="inline-flex h-8 items-center rounded-lg border border-primary/50 bg-primary/10 px-3 text-[13px] font-medium text-primary transition-colors hover:bg-primary/20"
                    @click="startCreateAccessPoint(c)"
                  >
                    {{ t('users.credentials.addInstance') }}
                  </button>
                  <button type="button" class="btn btn-secondary btn-sm" @click="focusCredentialMaterial(c)">
                    {{ t('users.credentials.edit') }}
                  </button>
                  <button
                    type="button"
                    class="btn btn-danger btn-sm"
                    :disabled="deletingCredentialId === c.id"
                    @click="requestDeleteCredential(c, $event)"
                  >
                    {{ t('users.credentials.deleteCredential') }}
                  </button>
                </div>

                <!-- 孤立凭证的残留部署明细 -->
                <div v-if="unmatchedDeployments(c).length" class="mt-2 flex flex-col gap-0.5 border-t border-glass pt-2">
                  <div
                    v-for="d in unmatchedDeployments(c)"
                    :key="`${d.credentialId}:${d.endpointId}:${d.agentNodeId}`"
                    class="flex flex-wrap items-center gap-x-2 text-[11px] text-muted"
                  >
                    <span class="font-mono">{{ d.endpointTag || ('#' + d.endpointId) }}</span>
                    <span>{{ d.agentName || d.agentNodeId }}</span>
                    <span>desired={{ d.desiredState }}</span>
                    <span>applied={{ d.appliedState }}</span>
                    <span :class="d.agentOnline ? 'text-emerald' : ''">{{ d.agentState }}</span>
                    <span v-if="d.lastSyncAt" class="opacity-70">{{ d.lastSyncAt }}</span>
                    <span v-if="d.lastError" class="max-w-[260px] truncate text-rose" :title="d.lastError">{{ d.lastError }}</span>
                  </div>
                </div>
                <p v-else-if="!c.deployments?.length" class="mt-1.5 text-[11px] text-amber">
                  {{ t('users.credentials.noGrantDeploy') }}
                </p>
              </article>
            </div>
          </section>
        </div>
      </div>
    </div>
  </div>
</template>
