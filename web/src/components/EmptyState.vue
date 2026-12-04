<script setup lang="ts">
import AppIcon from './AppIcon.vue'

withDefaults(defineProps<{
  icon?: string
  title: string
  description?: string
  actionLabel?: string
}>(), {
  icon: 'search',
  description: '',
  actionLabel: ''
})

defineEmits<{
  (e: 'action'): void
}>()
</script>

<template>
  <div class="empty-state">
    <div class="empty-icon">
      <AppIcon :name="icon" :size="28" />
    </div>
    <div class="empty-title">{{ title }}</div>
    <div v-if="description" class="empty-desc">{{ description }}</div>
    <button v-if="actionLabel" class="btn btn-secondary btn-sm mt-3" @click="$emit('action')">{{ actionLabel }}</button>
    <slot />
  </div>
</template>

<style scoped>
.empty-state {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 40px 20px;
  color: var(--text-muted);
  text-align: center;
  grid-column: 1 / -1;
}
.empty-icon {
  width: 44px;
  height: 44px;
  border-radius: var(--radius-md);
  background: var(--bg-soft);
  border: 1px solid var(--border-glass);
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-dim);
}
.empty-title {
  font-size: 0.95rem;
  font-weight: 600;
  color: var(--text-main);
  margin-top: 4px;
}
.empty-desc {
  font-size: 0.85rem;
  color: var(--text-muted);
  max-width: 360px;
}
</style>
