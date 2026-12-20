<script setup lang="ts">
// 节点新增/编辑表单弹窗
// 自包含：表单状态 / JSON 导入 / 协议联动 / Ctrl+V 快捷提取
// 契约：props { open, editing }，emits { close, saved }
import { computed, inject, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { Node } from '../types'
import { parseNodeJson, parseVlessUrl } from '../utils'
import { TUIC_CONGESTION_CONTROLS, UTLS_FINGERPRINTS, VLESS_FLOWS, isEnumValue, normalizeTransportType } from '../constants'
import { ToastKey, type ToastType } from '../injectionKeys'
import { useStorage } from '../composables/useStorage'
import AppSelect, { type AppSelectOption } from './AppSelect.vue'

const { t } = useI18n()

const { set: storageSet, get: storageGet, remove: storageRemove } = useStorage('local')

const props = defineProps<{
  open: boolean
  editing: Node | null
}>()

const emit = defineEmits<{
  close: []
  saved: []
}>()

const toast = inject<ToastType extends never ? never : (msg: string, type?: ToastType) => void>(ToastKey)

const showJsonImport = ref(false)
const jsonInput = ref('')
const formInitialized = ref(false)
const draftKey = () => `noder.node-form.${props.editing?.id ?? 'new'}`

const form = reactive<{
  tag: string
  node_name: string
  protocol: 'tuic' | 'vless' | 'anytls'
  server_address: string
  server_port: number
  security: string
  sni: string
  transport_type: string
  path: string
  public_key: string
  short_id: string
  fingerprint: string
  flow: string
  congestion_control: string
  remark: string
  is_agentless: boolean
}>({
  tag: '',
  node_name: '',
  protocol: 'vless',
  server_address: '',
  server_port: 8443,
  security: 'reality',
  sni: '',
  transport_type: 'direct',
  path: '',
  public_key: '',
  short_id: '',
  fingerprint: 'chrome',
  flow: 'xtls-rprx-vision',
  congestion_control: 'bbr',
  remark: '',
  is_agentless: false,
})

const securityOptions: Record<string, string[]> = {
  tuic: ['tls'],
  vless: ['reality', 'tls'],
  anytls: ['tls', 'reality', 'auto', 'none'],
}

type NodeProtocol = 'tuic' | 'vless' | 'anytls'
const protocolOptions: AppSelectOption<NodeProtocol>[] = [
  { value: 'tuic', label: 'TUIC' },
  { value: 'vless', label: 'VLESS' },
  { value: 'anytls', label: 'AnyTLS' },
]
const securitySelectOptions = computed<AppSelectOption<string>[]>(() =>
  (securityOptions[form.protocol] || ['tls']).map((opt) => ({ value: opt, label: opt.toUpperCase() })),
)
const congestionOptions = computed<AppSelectOption<string>[]>(() =>
  TUIC_CONGESTION_CONTROLS.map((v) => ({ value: v, label: v })),
)
const fingerprintOptions = computed<AppSelectOption<string>[]>(() =>
  UTLS_FINGERPRINTS.map((v) => ({ value: v, label: v })),
)
const flowOptions = computed<AppSelectOption<string>[]>(() =>
  VLESS_FLOWS.map((v) => ({ value: v, label: v === '' ? t('nodes.form.noFlow') : v })),
)
const transportOptions = computed<AppSelectOption<string>[]>(() => [
  { value: 'direct', label: 'direct' },
  { value: 'ws', label: 'WebSocket (ws)' },
  { value: 'grpc', label: 'gRPC' },
  { value: 'http', label: 'HTTP' },
  { value: 'quic', label: 'QUIC' },
  { value: 'httpupgrade', label: 'HTTPUpgrade' },
  ...(form.protocol === 'vless' ? [{ value: 'xhttp', label: 'XHTTP (仅 Xray + TLS)' } as AppSelectOption<string>] : []),
])

function resetForm() {
  Object.assign(form, {
    tag: '', node_name: '', protocol: 'vless', server_address: '', server_port: 8443,
    security: 'reality', sni: '', transport_type: 'direct', path: '',
    public_key: '', short_id: '', fingerprint: 'chrome', flow: 'xtls-rprx-vision',
    congestion_control: 'bbr', remark: '', is_agentless: false,
  })
  showJsonImport.value = false
  jsonInput.value = ''
}

function closeModal(clearDraft = false) {
  if (clearDraft) storageRemove(draftKey())
  emit('close')
}

function loadForm(n: Node) {
  Object.assign(form, {
    tag: n.tag || '', node_name: n.node_name || '', protocol: n.protocol, server_address: n.server_address,
    server_port: n.server_port, security: n.security || 'tls', sni: n.sni || '',
    transport_type: normalizeTransportType(n.transport_type), path: n.path || '',
    public_key: n.public_key || '', short_id: n.short_id || '',
    // 老数据可能含契约外取值，回填时归一到白名单（后端保存时会再次拒绝非法值）
    fingerprint: isEnumValue(UTLS_FINGERPRINTS, n.fingerprint) ? n.fingerprint : 'chrome',
    flow: isEnumValue(VLESS_FLOWS, n.flow) ? n.flow : 'xtls-rprx-vision',
    congestion_control: isEnumValue(TUIC_CONGESTION_CONTROLS, n.congestion_control) ? n.congestion_control : 'bbr',
    remark: n.remark || '',
    is_agentless: !!n.is_agentless,
  })
  showJsonImport.value = false
  jsonInput.value = ''
}

// 打开弹窗时初始化表单（编辑回填 / 新增重置）
watch(
  () => props.open,
  (open) => {
    if (!open) return
    const draft = storageGet(draftKey())
    if (draft) {
      try {
        Object.assign(form, JSON.parse(draft))
        showJsonImport.value = false
        jsonInput.value = ''
      } catch {
        storageRemove(draftKey())
        if (props.editing) loadForm(props.editing)
        else resetForm()
      }
    } else if (props.editing) loadForm(props.editing)
    else resetForm()
    formInitialized.value = true
  },
)

watch(form, (value) => {
  if (props.open && formInitialized.value) storageSet(draftKey(), JSON.stringify(value))
}, { deep: true })

// 协议联动：锁定 security 选项
function onProtocolChange() {
  const opts = securityOptions[form.protocol] || ['tls']
  if (!opts.includes(form.security)) form.security = opts[0]
  if (form.protocol !== 'vless' && form.transport_type === 'xhttp') {
    form.transport_type = 'direct'
  }
}

// xhttp 是 Xray 专用传输层，只能与 TLS 搭配，不能配置 Reality。
function onTransportChange() {
  if (form.transport_type === 'xhttp') {
    form.protocol = 'vless'
    form.security = 'tls'
    form.flow = ''
  }
}

// AppSelect 选中回调：先写回表单再走联动（对应原原生 <select> 的 @change）
function onProtocolSelect(v: NodeProtocol) {
  form.protocol = v
  onProtocolChange()
}
function onTransportSelect(v: string) {
  form.transport_type = v
  onTransportChange()
}

async function saveNode() {
  const isTuic = form.protocol === 'tuic'
  const isReality = form.security === 'reality'
  const isVless = form.protocol === 'vless'
  const transportType = normalizeTransportType(form.transport_type)
  const isXhttp = transportType === 'xhttp'

  const payload: Partial<Node> = {
    tag: form.tag.trim(),
    node_name: form.node_name.trim() || null,
    protocol: form.protocol,
    server_address: form.server_address.trim(),
    server_port: Number(form.server_port),
    security: isXhttp ? 'tls' : form.security,
    sni: form.sni.trim() || null,
    transport_type: isTuic ? null : transportType,
    path: isTuic ? null : (form.path.trim() || null),
    public_key: isReality ? (form.public_key.trim() || null) : null,
    short_id: isReality ? (form.short_id.trim() || null) : null,
    fingerprint: isReality ? (form.fingerprint.trim() || null) : null,
    flow: isVless && !isXhttp ? (form.flow.trim() || null) : null,
    congestion_control: isTuic ? (form.congestion_control || 'bbr') : null,
    remark: form.remark.trim() || null,
    is_active: true,
    is_agentless: !!form.is_agentless,
  }
  try {
    if (props.editing) {
      await api.nodes.update(props.editing.id, payload)
      toast?.(t('nodes.updated'))
    } else {
      await api.nodes.create(payload)
      toast?.(t('nodes.created'))
    }
    storageRemove(draftKey())
    emit('close')
    emit('saved')
  } catch (e) {
    toast?.((e as Error).message, 'error')
  }
}

// JSON 导入：解析 outbound JSON 或 vless:// 链接填充表单
function applyJsonImport() {
  // 先尝试解析 vless:// 链接
  let obj = parseVlessUrl(jsonInput.value)
  // 再尝试解析 JSON
  if (!obj) obj = parseNodeJson(jsonInput.value)
  if (!obj) {
    toast?.(t('nodes.jsonError'), 'error')
    return
  }
  // 同时支持 Sing-box outbound 和 Xray VLESS outbound。
  const xrayStream = (obj.streamSettings as Record<string, unknown>) || {}
  const xraySettings = (obj.settings as Record<string, unknown>) || {}
  const xrayVnext = Array.isArray(xraySettings.vnext) ? (xraySettings.vnext[0] as Record<string, unknown>) || {} : {}
  const xrayUser = Array.isArray(xrayVnext.users) ? (xrayVnext.users[0] as Record<string, unknown>) || {} : {}
  const normalizedObj = Object.keys(xrayStream).length > 0
    ? {
        tag: obj.tag,
        type: obj.protocol,
        server: xrayVnext.address,
        server_port: xrayVnext.port,
        uuid: xrayUser.id,
        flow: xrayUser.flow,
        tls: xrayStream.security === 'tls'
          ? { enabled: true, server_name: (xrayStream.tlsSettings as Record<string, unknown>)?.serverName }
          : undefined,
        transport: xrayStream.network === 'xhttp'
          ? { type: 'xhttp', path: (xrayStream.xhttpSettings as Record<string, unknown>)?.path }
          : undefined,
      }
    : obj
  const normalized = normalizedObj as Record<string, unknown>
  const tls = (normalized.tls as Record<string, unknown>) || {}
  const reality = (tls.reality as Record<string, unknown>) || {}
  const utls = (tls.utls as Record<string, unknown>) || {}
  const transport = (normalized.transport as Record<string, unknown>) || {}

  form.tag = String(normalized.tag || '')
  form.node_name = String(normalized.tag || '')
  const proto = (normalized.type as string) || form.protocol
  form.protocol = proto as 'tuic' | 'vless' | 'anytls'
  form.server_address = String(normalized.server || '')
  form.server_port = Number(normalized.server_port || 8443)
  form.security = tls?.enabled ? (reality?.enabled ? 'reality' : 'tls') : 'none'
  form.sni = String(tls.server_name || '')
  form.public_key = String(reality.public_key || '')
  form.short_id = String(reality.short_id || '')
  // 导入值先过契约白名单，非法值回落默认（与后端 enum 对齐）
  const importedFp = String(utls.fingerprint ?? '')
  form.fingerprint = isEnumValue(UTLS_FINGERPRINTS, importedFp) ? importedFp : 'chrome'
  const importedFlow = normalized.flow === undefined || normalized.flow === null ? '' : String(normalized.flow)
  form.flow = isEnumValue(VLESS_FLOWS, importedFlow) ? importedFlow : 'xtls-rprx-vision'
  const importedCc = String(obj.congestion_control ?? '')
  form.congestion_control = isEnumValue(TUIC_CONGESTION_CONTROLS, importedCc) ? importedCc : 'bbr'
  form.transport_type = normalizeTransportType(transport.type)
  form.path = String(transport.path || '')
  onProtocolChange()
  onTransportChange()
  toast?.(t('nodes.jsonSuccess'))
}

// 全局 Ctrl+V 快捷提取（弹窗打开且无输入框聚焦时）
function onGlobalKeydown(e: KeyboardEvent) {
  if (!props.open) return
  const tag = (e.target as HTMLElement)?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'v') {
    navigator.clipboard.readText().then((text) => {
      jsonInput.value = text
      showJsonImport.value = true
      applyJsonImport()
    }).catch(() => {})
  }
}

onMounted(() => window.addEventListener('keydown', onGlobalKeydown))
onUnmounted(() => window.removeEventListener('keydown', onGlobalKeydown))
</script>

<template>
  <div class="modal-overlay" :class="{ active: open }" @mousedown.self="closeModal()">
    <div class="modal">
      <div class="modal-header">
        <div class="modal-title">{{ editing ? t('nodes.form.editTitle') : t('nodes.form.addTitle') }}</div>
        <button class="modal-close" @click="closeModal(true)">&times;</button>
      </div>
      <form @submit.prevent="saveNode" class="modal-form">
        <div class="form-span json-import-panel">
          <div class="json-import-header">
            <span class="json-import-title">{{ t('nodes.jsonImport') }} <span class="json-import-shortcut">{{ t('nodes.jsonShortcut') }}</span></span>
            <button type="button" class="btn btn-secondary btn-sm" @click="showJsonImport = !showJsonImport">{{ t('nodes.toggleJson') }}</button>
          </div>
          <div v-if="showJsonImport" class="json-import-body">
            <textarea v-model="jsonInput" class="form-control code-textarea" rows="4"
              :placeholder="t('nodes.jsonPlaceholder')"></textarea>
            <button type="button" class="btn btn-primary btn-sm json-apply-btn" @click="applyJsonImport">{{ t('nodes.jsonApply') }}</button>
          </div>
        </div>

        <div class="form-group">
          <label>{{ t('nodes.form.tag') }} <span class="required-mark">*</span></label>
          <input v-model="form.tag" class="form-control" :placeholder="t('nodes.form.tagPlaceholder')" required />
        </div>
        <div class="form-group">
          <label>{{ t('nodes.form.nodeName') }}</label>
          <input v-model="form.node_name" class="form-control" :placeholder="t('nodes.form.nodeNamePlaceholder')" />
        </div>
        <div class="form-group">
          <label>{{ t('nodes.form.remark') }}</label>
          <input v-model="form.remark" class="form-control" :placeholder="t('nodes.form.remarkPlaceholder')" />
        </div>
        <div class="form-group">
          <label>{{ t('nodes.form.protocol') }}</label>
          <AppSelect
            :model-value="form.protocol"
            :options="protocolOptions"
            :aria-label="t('nodes.form.protocol')"
            class="w-full"
            @update:model-value="onProtocolSelect"
          />
        </div>
        <div class="form-group">
          <label>{{ t('nodes.form.serverPort') }}</label>
          <input v-model.number="form.server_port" type="number" class="form-control" placeholder="8443" required />
        </div>
        <div class="form-group">
          <label>{{ t('nodes.form.serverAddress') }}</label>
          <input v-model="form.server_address" class="form-control" :placeholder="t('nodes.form.serverAddressPlaceholder')" required />
        </div>
        <div class="form-group">
          <label>{{ t('nodes.form.security') }}</label>
          <AppSelect
            v-model="form.security"
            :options="securitySelectOptions"
            :disabled="form.transport_type === 'xhttp'"
            :aria-label="t('nodes.form.security')"
            class="w-full"
          />
        </div>
        <div class="form-group">
          <label>{{ t('nodes.form.sni') }}</label>
          <input v-model="form.sni" class="form-control" placeholder="aws.amazon.com" :required="form.transport_type === 'xhttp'" />
        </div>

        <div v-if="form.protocol === 'tuic'" class="form-group">
          <label>{{ t('nodes.form.congestionControl') }}</label>
          <AppSelect
            v-model="form.congestion_control"
            :options="congestionOptions"
            :aria-label="t('nodes.form.congestionControl')"
            class="w-full"
          />
        </div>

        <div v-if="form.security === 'reality' && form.transport_type !== 'xhttp'" class="form-span reality-panel">
          <div class="form-group">
            <label>{{ t('nodes.form.publicKey') }} <span class="required-mark">*</span></label>
            <input v-model="form.public_key" class="form-control" placeholder="如 99BZ0JCnaSB55YEQYOCV66GhKTiK2ZGMPR3b6D_Q3wo" />
          </div>
          <div class="form-group">
            <label>{{ t('nodes.form.shortId') }} <span class="required-mark">*</span></label>
            <input v-model="form.short_id" class="form-control" placeholder="如 1a91" />
          </div>
          <div class="form-group">
            <label>{{ t('nodes.form.fingerprint') }}</label>
            <AppSelect
              v-model="form.fingerprint"
              :options="fingerprintOptions"
              :aria-label="t('nodes.form.fingerprint')"
              class="w-full"
            />
          </div>
          <div class="form-group">
            <label>{{ t('nodes.form.flow') }}</label>
            <AppSelect
              v-model="form.flow"
              :options="flowOptions"
              :aria-label="t('nodes.form.flow')"
              class="w-full"
            />
          </div>
        </div>

        <div v-if="['vless', 'anytls'].includes(form.protocol)" class="form-group">
          <label>{{ t('nodes.form.transport') }}</label>
          <AppSelect
            :model-value="form.transport_type"
            :options="transportOptions"
            :aria-label="t('nodes.form.transport')"
            class="w-full"
            @update:model-value="onTransportSelect"
          />
        </div>
        <div v-if="['vless', 'anytls'].includes(form.protocol)" class="form-group">
          <label>{{ t('nodes.form.path') }}</label>
          <input v-model="form.path" class="form-control" placeholder="/path" />
        </div>

        <div class="form-group form-span agentless-panel">
          <label class="agentless-label">
            <input v-model="form.is_agentless" type="checkbox" />
            <span>免 Agent / 手工运维（离线也放行，跳过 Agent 心跳与绑定校验）</span>
          </label>
          <div class="agentless-hint">开启后 Mall 下单即使 Agent 离线也能 <code>release</code> 成功（<code>delivered=true</code>），需自行保证落地机 Xray 配置与此节点一致</div>
        </div>

        <div class="modal-footer">
          <button type="button" class="btn btn-secondary" @click="closeModal()">{{ t('common.cancel') }}</button>
          <button type="submit" class="btn btn-primary">{{ t('nodes.form.saveNode') }}</button>
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.json-import-panel {
  margin-bottom: 14px;
  background: rgb(var(--primary-rgb) /  0.1);
  padding: 10px;
  border-radius: 8px;
  border: 1px dashed rgb(var(--primary-rgb) /  0.4);
}
.json-import-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
}
.json-import-title {
  font-size: 0.8rem;
  color: var(--primary);
  font-weight: 600;
}
.json-import-shortcut {
  font-weight: normal;
  font-size: 0.75rem;
  color: var(--text-muted);
}
.json-import-body {
  margin-top: 10px;
}
.code-textarea {
  font-family: var(--font-mono);
  font-size: 0.78rem;
}
.json-apply-btn {
  margin-top: 8px;
  width: 100%;
}
.required-mark {
  color: var(--accent-rose);
}
.agentless-panel {
  background: rgba(251, 191, 36, 0.08);
  padding: 10px;
  border-radius: 8px;
  border: 1px dashed rgba(251, 191, 36, 0.4);
}
.agentless-label {
  display: flex;
  align-items: center;
  gap: 8px;
  cursor: pointer;
  margin: 0;
}
.agentless-hint {
  font-size: 0.75rem;
  color: var(--text-muted);
  margin-top: 4px;
}
</style>
