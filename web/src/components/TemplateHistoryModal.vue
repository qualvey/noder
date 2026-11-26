<script setup lang="ts">
import { inject, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { Template, TemplateHistory } from '../types'
import { PopoverKey, ToastKey } from '../injectionKeys'

const { t } = useI18n()
const toast = inject(ToastKey)
const popover = inject(PopoverKey)

const props = defineProps<{
  open: boolean
  template: Template | null
}>()

const emit = defineEmits<{
  close: []
  rolledBack: [updated: Template]
}>()

const loading = ref(false)
const rollingBack = ref(false)
const histories = ref<TemplateHistory[]>([])
const selectedHistory = ref<TemplateHistory | null>(null)

async function fetchHistory() {
  if (!props.template) return
  loading.value = true
  selectedHistory.value = null
  try {
    histories.value = await api.templates.history(props.template.id)
    if (histories.value.length > 0) {
      selectedHistory.value = histories.value[0]
    }
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}

function handleRollback(item: TemplateHistory, el: Element) {
  if (!props.template || rollingBack.value) return
  const tplId = props.template.id
  popover?.show(el, t('templates.rollbackConfirm', { version: item.version }), async () => {
    rollingBack.value = true
    try {
      const updated = await api.templates.rollback(tplId, item.version)
      toast?.(t('templates.rolledBack', { version: item.version, current: updated.version }), 'info')
      emit('rolledBack', updated)
      emit('close')
    } catch (e) {
      toast?.((e as Error).message, 'error')
    } finally {
      rollingBack.value = false
    }
  })
}

function formatTime(iso: string) {
  if (!iso) return ''
  try {
    return new Date(iso).toLocaleString()
  } catch {
    return iso
  }
}

function onOverlayMouseDown(e: MouseEvent) {
  if ((e.target as HTMLElement).classList.contains('modal-overlay')) {
    emit('close')
  }
}

watch(
  () => [props.open, props.template?.id] as const,
  ([isOpen]) => {
    if (isOpen && props.template) {
      fetchHistory()
    }
  },
)
</script>

<template>
  <Teleport to="body">
    <div v-if="open && template" class="modal-overlay" @mousedown="onOverlayMouseDown">
      <div class="modal max-w-4xl w-[92vw]">
        <div class="modal-header">
          <h3 class="text-base font-semibold">
            {{ t('templates.historyTitle', { name: template.name }) }}
          </h3>
          <button class="modal-close" type="button" @click="emit('close')">&times;</button>
        </div>

        <div class="modal-body">
          <div v-if="loading" class="py-10 text-center text-sm text-muted">
            {{ t('templates.historyLoading') }}
          </div>

          <div v-else-if="histories.length === 0" class="py-10 text-center text-sm text-muted">
            {{ t('templates.historyEmpty') }}
          </div>

          <div v-else class="grid grid-cols-1 md:grid-cols-12 gap-4">
            <!-- 版本列表 -->
            <div class="md:col-span-5 flex flex-col gap-2 max-h-[55vh] overflow-y-auto pr-1">
              <button
                v-for="item in histories"
                :key="item.id"
                type="button"
                class="text-left p-3 rounded-lg border transition-colors cursor-pointer"
                :class="
                  selectedHistory?.id === item.id
                    ? 'border-primary bg-soft'
                    : 'border-glass bg-transparent hover:bg-soft'
                "
                @click="selectedHistory = item"
              >
                <div class="flex items-center justify-between gap-2">
                  <span class="font-mono text-xs font-semibold text-primary">v{{ item.version }}</span>
                  <span class="text-xs text-muted">{{ formatTime(item.created_at) }}</span>
                </div>
                <p class="mt-1 text-xs text-muted truncate">
                  {{ item.remark || '—' }}
                </p>
              </button>
            </div>

            <!-- 内容预览 -->
            <div class="md:col-span-7 flex flex-col gap-2">
              <div v-if="selectedHistory" class="flex items-center justify-between gap-2">
                <span class="text-xs font-medium text-muted">
                  {{ t('templates.previewTitle', { version: selectedHistory.version }) }}
                </span>
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  :disabled="rollingBack"
                  @click="handleRollback(selectedHistory, $event.currentTarget as Element)"
                >
                  {{ t('templates.rollbackBtn') }}
                </button>
              </div>
              <pre
                v-if="selectedHistory"
                class="w-full h-[50vh] overflow-auto p-3 rounded-lg border border-glass bg-soft font-mono text-xs leading-relaxed whitespace-pre"
              >{{ selectedHistory.content }}</pre>
            </div>
          </div>
        </div>

        <div class="modal-footer">
          <button class="btn btn-secondary btn-sm" type="button" @click="emit('close')">
            {{ t('common.close') }}
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>
