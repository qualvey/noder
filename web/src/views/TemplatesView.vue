<script setup lang="ts">
import { computed, inject, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { Template } from '../types'
import { ToastKey } from '../injectionKeys'
import TemplateBranchModal from '../components/TemplateBranchModal.vue'
import TemplateHistoryModal from '../components/TemplateHistoryModal.vue'

const { t } = useI18n()
const toast = inject(ToastKey)

const loading = ref(false)
const saving = ref(false)
const templates = ref<Template[]>([])
const selectedId = ref<number | null>(null)
const draftContent = ref('')
const remark = ref('')
const showBranchModal = ref(false)
const showHistoryModal = ref(false)

const selectedTemplate = computed(
  () => templates.value.find((item) => item.id === selectedId.value) ?? null,
)

const isDirty = computed(
  () => selectedTemplate.value !== null && draftContent.value !== selectedTemplate.value.content,
)

const isJsonFormat = computed(
  () => (selectedTemplate.value?.content_format || 'json').toLowerCase() === 'json',
)

const jsonValidation = computed(() => {
  if (!selectedTemplate.value || !isJsonFormat.value) {
    return { valid: true, error: '' }
  }
  const text = draftContent.value.trim()
  if (!text) {
    return { valid: false, error: t('templates.emptyError') }
  }
  try {
    const parsed = JSON.parse(text)
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return { valid: false, error: 'Root value must be a JSON object' }
    }
    return { valid: true, error: '' }
  } catch (e) {
    return { valid: false, error: (e as Error).message }
  }
})

async function fetchTemplates(preserveSelection = true) {
  loading.value = true
  try {
    const list = await api.templates.list()
    templates.value = list
    if (list.length === 0) {
      selectedId.value = null
      draftContent.value = ''
      return
    }
    const existing = preserveSelection ? list.find((item) => item.id === selectedId.value) : undefined
    const target = existing ?? list[0]
    selectedId.value = target.id
    draftContent.value = target.content
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}

function selectTemplate(tpl: Template) {
  if (tpl.id === selectedId.value) return
  if (isDirty.value && !window.confirm(t('templates.unsavedConfirm'))) {
    return
  }
  selectedId.value = tpl.id
  draftContent.value = tpl.content
  remark.value = ''
}

function formatJson() {
  if (!isJsonFormat.value || !jsonValidation.value.valid) return
  try {
    draftContent.value = JSON.stringify(JSON.parse(draftContent.value), null, 2)
  } catch (e) {
    toast?.((e as Error).message, 'error')
  }
}

function resetDraft() {
  if (!selectedTemplate.value) return
  draftContent.value = selectedTemplate.value.content
  remark.value = ''
}

async function saveTemplate() {
  if (!selectedTemplate.value || saving.value) return
  if (!draftContent.value.trim()) {
    toast?.(t('templates.emptyError'), 'error')
    return
  }
  if (isJsonFormat.value && !jsonValidation.value.valid) {
    toast?.(t('templates.jsonInvalid', { error: jsonValidation.value.error }), 'error')
    return
  }

  saving.value = true
  try {
    const updated = await api.templates.update(selectedTemplate.value.id, {
      content: draftContent.value,
      remark: remark.value.trim() || undefined,
    })
    applyUpdatedTemplate(updated)
    remark.value = ''
    toast?.(t('templates.saved', { version: updated.version }), 'info')
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    saving.value = false
  }
}

function applyUpdatedTemplate(updated: Template) {
  const idx = templates.value.findIndex((item) => item.id === updated.id)
  if (idx >= 0) {
    templates.value[idx] = updated
  }
  if (selectedId.value === updated.id) {
    draftContent.value = updated.content
  }
}

function handleEditorKeydown(e: KeyboardEvent) {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
    e.preventDefault()
    saveTemplate()
    return
  }
  if (e.key === 'Tab') {
    e.preventDefault()
    const el = e.target as HTMLTextAreaElement
    const start = el.selectionStart
    const end = el.selectionEnd
    draftContent.value =
      draftContent.value.slice(0, start) + '  ' + draftContent.value.slice(end)
    requestAnimationFrame(() => {
      el.selectionStart = el.selectionEnd = start + 2
    })
  }
}

function formatTime(iso: string) {
  if (!iso) return ''
  try {
    return new Date(iso).toLocaleString()
  } catch {
    return iso
  }
}

onMounted(() => {
  fetchTemplates(false)
})
</script>

<template>
  <div class="flex flex-col gap-4">
    <!-- 顶部标题与分支入口 -->
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h2 class="text-lg font-semibold">{{ t('templates.title') }}</h2>
        <p class="text-xs text-muted mt-0.5">{{ t('templates.subtitle') }}</p>
      </div>
      <div class="flex items-center gap-2">
        <button class="btn btn-secondary btn-sm" type="button" @click="fetchTemplates(true)">
          {{ t('templates.refresh') }}
        </button>
        <button class="btn btn-secondary btn-sm" type="button" @click="showBranchModal = true">
          {{ t('templates.manageBranches') }}
        </button>
      </div>
    </div>

    <div v-if="loading && templates.length === 0" class="card p-10 text-center text-sm text-muted">
      {{ t('templates.loading') }}
    </div>

    <div v-else-if="templates.length === 0" class="card p-10 text-center text-sm text-muted">
      {{ t('templates.empty') }}
    </div>

    <template v-else>
      <!-- 模板选择器 -->
      <div class="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-3">
        <button
          v-for="tpl in templates"
          :key="tpl.id"
          type="button"
          class="text-left p-3.5 rounded-xl border transition-all cursor-pointer"
          :class="
            tpl.id === selectedId
              ? 'border-primary bg-soft shadow-sm'
              : 'border-glass bg-transparent hover:bg-soft'
          "
          @click="selectTemplate(tpl)"
        >
          <div class="flex items-center justify-between gap-2">
            <span class="font-semibold text-sm flex items-center gap-1.5">
              {{ tpl.target }}
              <span
                v-if="tpl.id === selectedId && isDirty"
                class="inline-block w-2 h-2 rounded-full bg-amber-400"
                :title="t('templates.unsaved')"
              ></span>
            </span>
            <span class="font-mono text-xs px-1.5 py-0.5 rounded bg-elevated border border-glass text-muted uppercase">
              {{ tpl.content_format || 'json' }} · v{{ tpl.version }}
            </span>
          </div>
          <div class="mt-1.5 flex items-center justify-between text-xs text-muted">
            <span class="truncate">{{ tpl.name }}</span>
            <span class="shrink-0 ml-2">{{ formatTime(tpl.updated_at) }}</span>
          </div>
        </button>
      </div>

      <!-- 编辑器主卡片 -->
      <div v-if="selectedTemplate" class="card p-4 flex flex-col gap-3">
        <!-- 工具栏 -->
        <div class="flex flex-wrap items-center justify-between gap-2 pb-2 border-b border-glass">
          <div class="flex flex-wrap items-center gap-2 text-xs">
            <span class="font-mono font-semibold text-primary">
              {{ t('templates.versionLabel', { version: selectedTemplate.version }) }}
            </span>
            <span v-if="isDirty" class="px-2 py-0.5 rounded bg-amber-500/15 text-amber-400 font-medium">
              {{ t('templates.unsaved') }}
            </span>
            <span
              v-if="isJsonFormat"
              class="px-2 py-0.5 rounded font-medium"
              :class="
                jsonValidation.valid
                  ? 'bg-emerald-500/15 text-emerald-400'
                  : 'bg-rose-500/15 text-rose-400'
              "
            >
              {{
                jsonValidation.valid
                  ? t('templates.jsonValid')
                  : t('templates.jsonInvalid', { error: jsonValidation.error })
              }}
            </span>
            <span v-else class="text-muted">
              {{ t('templates.yamlHint') }}
            </span>
          </div>

          <div class="flex flex-wrap items-center gap-2">
            <button
              v-if="isJsonFormat"
              class="btn btn-secondary btn-sm"
              type="button"
              :disabled="!jsonValidation.valid"
              @click="formatJson"
            >
              {{ t('templates.formatJson') }}
            </button>
            <button
              class="btn btn-secondary btn-sm"
              type="button"
              :disabled="!isDirty"
              @click="resetDraft"
            >
              {{ t('templates.resetChanges') }}
            </button>
            <button
              class="btn btn-secondary btn-sm"
              type="button"
              @click="showHistoryModal = true"
            >
              {{ t('templates.historyBtn') }}
            </button>
          </div>
        </div>

        <!-- 文本编辑器 -->
        <textarea
          v-model="draftContent"
          spellcheck="false"
          class="w-full min-h-[58vh] p-3.5 rounded-lg border border-glass bg-soft font-mono text-xs leading-relaxed resize-y focus:outline-none focus:border-primary"
          @keydown="handleEditorKeydown"
        ></textarea>

        <!-- 底部保存栏 -->
        <div class="flex flex-wrap items-center justify-between gap-3 pt-1">
          <input
            v-model="remark"
            type="text"
            class="flex-1 min-w-[220px] px-3 py-1.5 rounded-lg border border-glass bg-soft text-xs focus:outline-none focus:border-primary"
            :placeholder="t('templates.remarkPlaceholder')"
          />
          <button
            class="btn btn-primary btn-sm"
            type="button"
            :disabled="saving || (isJsonFormat && !jsonValidation.valid)"
            @click="saveTemplate"
          >
            {{ saving ? t('templates.saving') : t('templates.saveBtn') }}
          </button>
        </div>
      </div>
    </template>

    <TemplateHistoryModal
      :open="showHistoryModal"
      :template="selectedTemplate"
      @close="showHistoryModal = false"
      @rolled-back="applyUpdatedTemplate"
    />

    <TemplateBranchModal :open="showBranchModal" @close="showBranchModal = false" />
  </div>
</template>
