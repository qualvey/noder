<script setup lang="ts">
import { ref } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  open: boolean
  adminToken: string
}>()

const emit = defineEmits<{
  (e: 'update:open', val: boolean): void
  (e: 'save', val: string): void
}>()

const { t } = useI18n()

const inputToken = ref(props.adminToken)
const showPassword = ref(false)

function saveToken() {
  emit('save', inputToken.value.trim())
  emit('update:open', false)
}
</script>

<template>
  <Teleport to="body">
    <div v-if="open" class="token-popover-mask" @mousedown.self="emit('update:open', false)">
      <div class="token-popover-card">
        <div class="token-popover-header">
          <h4>{{ t('nav.adminTokenTitle') }}</h4>
          <button type="button" class="btn-close" @click="emit('update:open', false)">✕</button>
        </div>
        <p class="token-popover-tip">{{ t('nav.adminTokenTip') }}</p>
        <div class="token-popover-input-wrap">
          <input
            :type="showPassword ? 'text' : 'password'"
            v-model="inputToken"
            class="form-control"
            :placeholder="t('nav.adminTokenPlaceholder')"
          />
          <button
            type="button"
            class="eye-toggle"
            @click="showPassword = !showPassword"
          >
            {{ showPassword ? '👁️' : '🔒' }}
          </button>
        </div>
        <div class="token-popover-footer">
          <button type="button" class="btn btn-secondary btn-sm" @click="emit('update:open', false)">
            {{ t('common.cancel') }}
          </button>
          <button type="button" class="btn btn-primary btn-sm" @click="saveToken">
            {{ t('common.save') }}
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.token-popover-mask {
  position: fixed;
  inset: 0;
  z-index: 1200;
  background: var(--overlay);
  backdrop-filter: blur(4px);
  display: flex;
  align-items: center;
  justify-content: center;
}

.token-popover-card {
  width: min(92vw, 340px);
  background: var(--bg-elevated);
  border: 1px solid var(--border-glass);
  border-radius: 12px;
  padding: 18px;
  box-shadow: var(--shadow-lg);
  animation: popIn 0.18s ease-out;
}

@keyframes popIn {
  from { opacity: 0; transform: scale(0.95); }
  to { opacity: 1; transform: scale(1); }
}

.token-popover-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 10px;
}

.token-popover-header h4 {
  font-size: 0.95rem;
  font-weight: 600;
}

.btn-close {
  background: transparent;
  border: none;
  color: var(--text-muted);
  cursor: pointer;
  font-size: 1rem;
}

.token-popover-tip {
  font-size: 0.78rem;
  color: var(--text-muted);
  margin-bottom: 12px;
  line-height: 1.4;
}

.token-popover-input-wrap {
  position: relative;
  margin-bottom: 16px;
}

.token-popover-input-wrap input {
  padding-right: 48px;
}

.eye-toggle {
  position: absolute;
  right: 2px;
  top: 50%;
  transform: translateY(-50%);
  min-width: 44px;
  min-height: 44px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: transparent;
  border: none;
  cursor: pointer;
  font-size: 0.9rem;
  border-radius: 8px;
}

.token-popover-footer {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>