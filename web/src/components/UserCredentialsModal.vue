<script setup lang="ts">
// 用户全量凭证弹窗：legacy endpoint + 正表 credentials/grants 一起看，
// 商城原生 credential 可直接换 UUID（已部署的会自动下发），
// legacy 映射的后端 409，指回用户页改。
import { inject, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { CredentialOverview, Node, User } from '../types'
import { ToastKey } from '../injectionKeys'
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

type CredentialView = CredentialOverview & { id: string; uuid_value?: string | null }

const loading = ref(false)
const loadError = ref('')
const credentials = ref<CredentialView[]>([])
const editingId = ref<string | null>(null)
const saving = ref(false)
const form = ref({ uuid_value: '', username: '', password: '' })

function nodeName(id: number) {
  const n = props.nodes.find((x) => x.id === id)
  return n?.node_name || n?.tag || `#${id}`
}

function nodeProtocol(id: number) {
  return props.nodes.find((x) => x.id === id)?.protocol || ''
}

function grantsOf(c: CredentialView) {
  return c.grants || []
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
  editingId.value = c.id
  form.value = { uuid_value: c.uuid_value || '', username: c.username || '', password: '' }
}

function cancelEdit() {
  editingId.value = null
  form.value = { uuid_value: '', username: '', password: '' }
}

async function saveEdit(c: CredentialView) {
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
    const msg = (e as Error).message
    toast?.(msg, 'error')
  } finally {
    saving.value = false
  }
}

watch(
  () => [props.open, props.user?.id],
  ([open]) => {
    if (open && props.user) {
      cancelEdit()
      void load()
    }
  },
  { immediate: true },
)
</script>

<template>
  <div v-if="open && user" class="modal-overlay active" @mousedown.self="emit('close')">
    <div class="modal max-w-[760px]">
      <div class="modal-header">
        <div class="modal-title">{{ t('users.credentials.title', { name: user.name }) }}</div>
        <button class="modal-close" @click="emit('close')">&times;</button>
      </div>
      <div class="p-5 max-h-[65vh] overflow-y-auto">
        <div v-if="loading" class="text-center text-sm py-6">{{ t('common.loading') }}</div>
        <div v-else-if="loadError" class="text-center text-sm py-6">{{ loadError }}</div>
        <div v-else-if="!credentials.length" class="text-center text-sm py-6">
          {{ t('users.credentials.empty') }}
        </div>
        <div v-else class="flex flex-col gap-3">
          <div
            v-for="c in credentials"
            :key="c.id"
            class="flex flex-col gap-2 rounded-lg border p-3"
          >
            <div class="flex items-center gap-2 text-sm flex-wrap">
              <span class="font-mono text-xs opacity-70">{{ c.id.slice(0, 8) }}</span>
              <span class="rounded px-1.5 py-0.5 text-xs">{{ c.scheme }}</span>
              <span class="rounded px-1.5 py-0.5 text-xs" :class="combinedStateClass(c.combinedState)">{{ t('users.credentials.' + c.combinedState) }}</span>
              <span class="text-xs opacity-70">desired={{ c.desiredState }}</span>
              <span class="text-xs opacity-70">applied={{ c.appliedState }}</span>
              <template v-if="c.deployments?.length">
                <span class="text-xs" :class="c.agentOnline ? 'text-[var(--accent-emerald)]' : 'text-muted'">{{ c.agentOnline ? 'agent online' : 'agent offline' }}</span>
              </template>
              <template v-else-if="c.targetAgents?.length">
                <span
                  v-for="ta in c.targetAgents"
                  :key="`${ta.endpointId}:${ta.agentNodeId}`"
                  class="text-xs"
                  :class="ta.agentOnline ? 'text-[var(--accent-emerald)]' : 'text-amber-400'"
                >agent {{ ta.agentName || ta.agentNodeId }}@{{ ta.endpointTag || ('#'+ta.endpointId) }} ({{ ta.agentState }})</span>
              </template>
              <span v-else class="text-xs text-muted">{{ t('users.credentials.noTargetAgent') }}</span>
              <span v-if="c.expiresAt" class="text-xs opacity-70">{{ c.expiresAt }}</span>
              <span class="flex-1"></span>
              <button
                v-if="editingId !== c.id"
                class="btn btn-secondary btn-sm"
                @click="startEdit(c)"
              >
                {{ t('users.credentials.edit') }}
              </button>
            </div>
            <div class="flex items-center gap-2 text-sm">
              <span class="text-xs opacity-70 w-14 shrink-0">UUID</span>
              <code
                v-if="c.uuid_value"
                class="font-mono text-xs break-all cursor-pointer"
                @click="copyValue(c.uuid_value, 'UUID')"
              >{{ c.uuid_value }}</code>
              <span v-else class="text-xs opacity-50">-</span>
            </div>
            <div class="flex items-center gap-2 text-sm">
              <span class="text-xs opacity-70 w-14 shrink-0">{{ t('users.credentials.userPass') }}</span>
              <code v-if="c.username" class="font-mono text-xs">{{ c.username }}</code>
              <span v-else class="text-xs opacity-50">-</span>
              <span class="text-xs opacity-50">{{ t('users.credentials.passHidden') }}</span>
            </div>
            <div v-if="grantsOf(c).length" class="flex flex-col gap-1 mt-1">
              <div
                v-for="g in grantsOf(c)"
                :key="g.id"
                class="flex items-center gap-2 text-xs opacity-90"
              >
                <span>{{ g.endpointTag || nodeName(g.endpointId) }}</span>
                <span v-if="nodeProtocol(g.endpointId)" class="font-mono uppercase">{{ nodeProtocol(g.endpointId) }}</span>
                <span class="rounded px-1.5 py-0.5">{{ g.status }}</span>
                <span v-if="g.expiresAt" class="opacity-70">{{ g.expiresAt }}</span>
              </div>
            </div>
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
            <div v-if="editingId === c.id" class="flex flex-col gap-2 mt-1">
              <div class="flex gap-2">
                <input
                  v-model="form.uuid_value"
                  class="form-control font-mono text-xs flex-1"
                  :placeholder="t('users.credentials.uuidPlaceholder')"
                />
                <button
                  class="btn btn-secondary btn-sm shrink-0"
                  @click="form.uuid_value = randomUUID()"
                >
                  {{ t('users.credentials.random') }}
                </button>
              </div>
              <div class="flex gap-2">
                <input
                  v-model="form.username"
                  class="form-control text-xs flex-1"
                  :placeholder="t('users.credentials.usernamePlaceholder')"
                />
                <input
                  v-model="form.password"
                  class="form-control font-mono text-xs flex-1"
                  type="password"
                  autocomplete="new-password"
                  :placeholder="t('users.credentials.passwordPlaceholder')"
                />
                <button
                  class="btn btn-secondary btn-sm shrink-0"
                  @click="form.password = randomPassword()"
                >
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
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
