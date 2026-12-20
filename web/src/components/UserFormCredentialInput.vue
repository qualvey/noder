<script setup lang="ts">
// 仅服务用户表单的订阅/下载 Token（控制面准入），与节点凭证材料
// （UserCredentialsModal 中的 Credential uuid/username/password）无关。
// 组件名含 Credential 仅为历史契约保留，不再改名。
defineProps<{
  label: string
  modelValue: string
  placeholder?: string
  randomLabel: string
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', val: string): void
  (e: 'random'): void
}>()
</script>

<template>
  <div class="form-group credential-group">
    <label>{{ label }}</label>
    <div class="credential-row">
      <input
        :value="modelValue"
        class="form-control"
        :placeholder="placeholder"
        @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
      />
      <button type="button" class="btn btn-secondary btn-sm shrink-0 whitespace-nowrap" @click="emit('random')">{{ randomLabel }}</button>
    </div>
  </div>
</template>

<style scoped>
.form-group {
  margin-bottom: 16px;
}

.credential-group {
  grid-column: 1 / -1;
}

.form-group label {
  display: block;
  margin-bottom: 6px;
  font-size: 0.85rem;
  color: var(--text-main);
  font-weight: 500;
}

.credential-row {
  display: flex;
  gap: 8px;
}

.credential-row .form-control {
  flex: 1;
  min-width: 0;
}
</style>