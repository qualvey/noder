<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import AppIcon from './AppIcon.vue'

defineProps<{
  theme: 'light' | 'dark'
  drawerOpen?: boolean
}>()

const emit = defineEmits<{
  (e: 'open-menu'): void
  (e: 'toggle-locale'): void
  (e: 'toggle-theme'): void
  (e: 'open-token'): void
}>()

const { t } = useI18n()
</script>

<template>
  <header
    class="mobile-topbar sticky top-0 z-100 flex min-h-[50px] items-center border-b border-glass bg-[var(--bg-header)] px-3 backdrop-blur-md md:hidden"
    style="padding-top: env(safe-area-inset-top, 0px)"
  >
    <div class="flex w-full items-center justify-between gap-2 py-0.5">
      <div class="flex min-w-0 items-center gap-2">
        <button
          type="button"
          class="flex h-11 w-11 shrink-0 items-center justify-center rounded-lg border border-glass bg-soft text-[var(--text-main)] transition-colors hover:border-primary hover:bg-hover"
          aria-controls="mobile-nav-drawer"
          :aria-expanded="drawerOpen ? 'true' : 'false'"
          aria-label="Menu"
          @click="emit('open-menu')"
        >
          <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <line x1="3" y1="6" x2="21" y2="6" />
            <line x1="3" y1="12" x2="21" y2="12" />
            <line x1="3" y1="18" x2="21" y2="18" />
          </svg>
        </button>
        <div class="flex h-7 w-7 shrink-0 items-center justify-center rounded-lg bg-[var(--bg-elevated)] border border-[var(--border-glass)] text-[var(--primary)] shadow-[0_0_10px_rgba(163,230,53,0.35)]">
          <AppIcon name="bolt" :size="14" />
        </div>
        <div class="truncate text-[0.95rem] font-bold tracking-tight text-[var(--text-main)]">Sing-Box Sub</div>
        <span class="h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--accent-emerald)] shadow-[0_0_6px_var(--accent-emerald)]" :title="t('nav.systemOnline')"></span>
      </div>

      <div class="flex shrink-0 items-center gap-1.5">
        <button
          type="button"
          class="flex h-11 w-11 items-center justify-center rounded-lg border border-glass bg-soft text-[var(--text-main)] transition-colors hover:border-primary hover:bg-hover"
          :title="t('nav.switchLang')"
          aria-label="switch language"
          @click="emit('toggle-locale')"
        >
          <AppIcon name="globe" :size="14" />
        </button>
        <button
          type="button"
          class="flex h-11 w-11 items-center justify-center rounded-lg border border-glass bg-soft text-[var(--text-main)] transition-colors hover:border-primary hover:bg-hover"
          :title="theme === 'light' ? t('nav.themeDark') : t('nav.themeLight')"
          :aria-label="theme === 'light' ? t('nav.themeDark') : t('nav.themeLight')"
          @click="emit('toggle-theme')"
        >
          <AppIcon :name="theme === 'light' ? 'sun' : 'moon'" :size="14" />
        </button>
        <button
          type="button"
          class="flex h-11 w-11 items-center justify-center rounded-lg border border-glass bg-soft text-[var(--text-main)] transition-colors hover:border-primary hover:bg-hover"
          :title="t('nav.adminToken')"
          aria-label="admin token"
          @click="emit('open-token')"
        >
          <AppIcon name="key" :size="14" />
        </button>
      </div>
    </div>
  </header>
</template>
