<script setup lang="ts">
// 用户新增/编辑表单弹窗：只管用户基础信息（姓名/备注/Token/config_override）。
// 凭证与端点绑定统一收口到 UserCredentialsModal（列表行钥匙按钮）：
// 编辑的端点卡片与专属 UUID/密码字段已随领域模型收口删除——后端用户写接口
// 已不再接受 endpoints/uuid/password/node_ids（读投影仍在，但不可写）。
// 契约：props { open, editing, nodes }，emits { close, saved }
import { inject, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { Node, User } from '../types'
import { randomUUID } from '../utils'
import { ToastKey, type ToastType } from '../injectionKeys'
import { useStorage } from '../composables/useStorage'
import UserFormCredentialInput from './UserFormCredentialInput.vue'

const { t } = useI18n()
const { set: storageSet, get: storageGet, remove: storageRemove } = useStorage('local')

// nodes prop 仅为与 UsersView 的既有契约保留（本弹窗不再需要节点列表）。
const props = defineProps<{
  open: boolean
  editing: User | null
  nodes: Node[]
}>()

const emit = defineEmits<{
  close: []
  saved: []
}>()

const toast = inject<ToastType extends never ? never : (msg: string, type?: ToastType) => void>(ToastKey)

const formInitialized = ref(false)
const draftKey = () => `noder.user-form.${props.editing?.id ?? 'new'}`

const form = reactive({
  name: '',
  remark: '',
  token: '',
  config_override: '',
})

function resetForm() {
  Object.assign(form, {
    name: '',
    remark: '',
    token: '',
    config_override: '',
  })
}

function loadForm(u: User) {
  Object.assign(form, {
    name: u.name,
    remark: u.remark || '',
    token: u.token,
    config_override: u.config_override || '',
  })
}

// 从草稿恢复，严格只取基础字段：旧草稿里可能残留已废弃的 endpoints/uuid/password，
// 一律丢弃（这些数据现在只存在于授权投影，写入面在凭证弹窗）。
function loadDraft(raw: string) {
  const parsed = JSON.parse(raw) as Record<string, unknown>
  Object.assign(form, {
    name: typeof parsed.name === 'string' ? parsed.name : '',
    remark: typeof parsed.remark === 'string' ? parsed.remark : '',
    token: typeof parsed.token === 'string' ? parsed.token : '',
    config_override: typeof parsed.config_override === 'string' ? parsed.config_override : '',
  })
}

// 打开弹窗时初始化表单（编辑回填 / 新增重置 / 草稿恢复）
watch(
  () => props.open,
  async (open) => {
    if (!open) return
    const draft = storageGet(draftKey())
    if (draft) {
      try {
        loadDraft(draft)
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

function closeModal(clearDraft = false) {
  if (clearDraft) storageRemove(draftKey())
  emit('close')
}

async function saveUser() {
  const payload = {
    name: form.name.trim(),
    remark: form.remark.trim() || null,
    config_override: form.config_override.trim() || null,
    token: form.token || undefined,
  }
  try {
    if (props.editing) {
      await api.users.update(props.editing.id, payload)
      toast?.(t('users.updated'))
    } else {
      await api.users.create(payload)
      toast?.(t('users.created'))
    }
    storageRemove(draftKey())
    emit('close')
    emit('saved')
  } catch (e) {
    toast?.((e as Error).message, 'error')
  }
}
</script>

<template>
  <div class="modal-overlay" :class="{ active: open }" @mousedown.self="closeModal()">
    <div class="modal modal-lg">
      <div class="modal-header">
        <div class="modal-title">{{ editing ? t('users.form.editTitle') : t('users.form.addTitle') }}</div>
        <button class="modal-close" @click="closeModal(true)">&times;</button>
      </div>
      <form class="modal-form" @submit.prevent="saveUser">
        <div class="form-group">
          <label>{{ t('users.form.name') }}</label>
          <input v-model="form.name" class="form-control" :placeholder="t('users.form.namePlaceholder')" required />
        </div>
        <div class="form-group">
          <label>{{ t('users.form.remark') }}</label>
          <input v-model="form.remark" class="form-control" :placeholder="t('users.form.remarkPlaceholder')" />
        </div>
        <UserFormCredentialInput
          :label="t('users.form.token')"
          v-model="form.token"
          :placeholder="t('users.form.tokenPlaceholder')"
          :random-label="t('users.form.randomGenerate')"
          @random="form.token = randomUUID()"
        />
        <div class="form-group form-span">
          <label>{{ t('users.form.configOverride') }}</label>
          <textarea
            v-model="form.config_override"
            class="form-control code-textarea"
            rows="3"
            :placeholder="t('users.form.configOverridePlaceholder')"
          ></textarea>
          <div class="field-tip">{{ t('users.form.configOverrideTip') }}</div>
          <div class="field-tip">{{ t('users.form.credentialsHint') }}</div>
        </div>

        <div class="modal-footer">
          <button type="button" class="btn btn-secondary" @click="closeModal()">{{ t('common.cancel') }}</button>
          <button type="submit" class="btn btn-primary">{{ t('users.form.saveUser') }}</button>
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.modal.modal-lg {
  max-width: 780px;
}
.code-textarea {
  font-family: var(--font-mono);
  font-size: 0.78rem;
}
.field-tip {
  font-size: 0.72rem;
  color: var(--text-muted);
  margin-top: 4px;
}
</style>
