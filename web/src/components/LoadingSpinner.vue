<script setup lang="ts">
withDefaults(defineProps<{
  size?: number
  text?: string
  inline?: boolean
  /** lime 主色环（弹窗等主操作面加载态）；默认 muted */
  accent?: boolean
}>(), {
  size: 24,
  text: '',
  inline: false,
  accent: false
})
</script>

<template>
  <div :class="[inline ? 'inline-spinner' : 'loading-container', accent ? 'spinner-accent' : '']" role="status" aria-live="polite">
    <svg class="spinner" :width="size" :height="size" xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24" aria-hidden="true">
      <circle class="spinner-track" cx="12" cy="12" r="10" stroke="currentColor" stroke-width="4"></circle>
      <path class="spinner-head" fill="currentColor" d="M4 12a8 8 0 018-8v4a4 4 0 00-4 4H4z"></path>
    </svg>
    <span v-if="text" class="loading-text">{{ text }}</span>
    <slot />
  </div>
</template>

<style scoped>
.loading-container {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 12px;
  padding: 40px 0;
  color: var(--text-muted);
  grid-column: 1 / -1;
}
.inline-spinner {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  color: var(--text-muted);
}
.spinner-accent {
  color: var(--primary);
}
</style>
