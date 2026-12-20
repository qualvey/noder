<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RouterLink } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { mainNavItems, type TabKey } from '../navigation'
import AppIcon from './AppIcon.vue'
import SidebarNavIcon from './SidebarNavIcon.vue'

const props = defineProps<{
  open: boolean
  activeTab: TabKey
  metrics: { nodes: number; users: number; dispatchOffline?: number }
}>()

const emit = defineEmits<{
  (e: 'update:open', val: boolean): void
}>()

const { t } = useI18n()
const dialogRef = ref<HTMLDialogElement | null>(null)
const isClosing = ref(false)

const navItems = computed(() =>
  mainNavItems.map((item) => {
    const dispatchOffline = props.metrics.dispatchOffline ?? 0
    return {
      ...item,
      badge:
        item.key === 'nodes'
          ? props.metrics.nodes
          : item.key === 'users'
            ? props.metrics.users
            : item.key === 'pending' && dispatchOffline > 0
              ? dispatchOffline
              : undefined,
      badgeDanger: item.key === 'pending' && dispatchOffline > 0,
    }
  }),
)

function closeDrawer() {
  emit('update:open', false)
}

function handleBackdropClick(e: MouseEvent) {
  if (e.target === dialogRef.value) {
    closeDrawer()
  }
}

watch(
  () => props.open,
  (isOpen) => {
    const dialog = dialogRef.value
    if (!dialog) return
    if (isOpen) {
      isClosing.value = false
      if (!dialog.open) {
        dialog.showModal()
      }
    } else if (dialog.open) {
      isClosing.value = true
      window.setTimeout(() => {
        if (!props.open && dialog.open) {
          dialog.close()
        }
        isClosing.value = false
      }, 220)
    }
  },
)
</script>

<template>
  <dialog
    id="mobile-nav-drawer"
    ref="dialogRef"
    :aria-label="t('nav.nodes')"
    class="mobile-drawer-dialog fixed inset-0 m-0 h-dvh max-h-none w-screen max-w-none border-0 bg-transparent p-0 text-[var(--text-main)] md:hidden"
    :class="{ 'is-closing': isClosing }"
    @click="handleBackdropClick"
    @cancel.prevent="closeDrawer"
  >
    <aside
      class="mobile-drawer-sheet flex h-svh w-[min(20rem,82vw)] flex-col border-r border-glass bg-elevated shadow-lg"
      style="padding-top: env(safe-area-inset-top, 0px); padding-bottom: env(safe-area-inset-bottom, 0px)"
    >
      <div class="flex items-center justify-between border-b border-glass px-4 py-3">
        <div class="flex items-center gap-2.5">
          <div class="flex h-8 w-8 items-center justify-center rounded-lg bg-[var(--bg-elevated)] border border-[var(--border-glass)] text-[var(--primary)] shadow-[0_0_10px_rgba(163,230,53,0.35)]">
            <AppIcon name="bolt" :size="15" />
          </div>
          <div class="flex items-center gap-2">
            <span class="text-sm font-bold tracking-tight text-[var(--text-main)]">Sing-Box Sub</span>
            <span class="h-1.5 w-1.5 rounded-full bg-[var(--accent-emerald)] shadow-[0_0_6px_var(--accent-emerald)]" :title="t('nav.systemOnline')"></span>
          </div>
        </div>
        <button
          type="button"
          autofocus
          class="flex h-11 w-11 items-center justify-center rounded-lg border border-transparent bg-transparent text-muted transition-colors hover:border-glass hover:bg-soft hover:text-[var(--text-main)]"
          :aria-label="t('common.close')"
          @click="closeDrawer"
        >
          <svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
            <line x1="18" y1="6" x2="6" y2="18" />
            <line x1="6" y1="6" x2="18" y2="18" />
          </svg>
        </button>
      </div>

      <nav class="flex-1 overflow-y-auto px-3 py-3" :aria-label="t('nav.nodes')">
        <ul class="flex flex-col gap-1">
          <li v-for="item in navItems" :key="item.key">
            <RouterLink
              :to="item.to"
              class="flex min-h-[44px] items-center justify-between gap-3 rounded-xl px-3 py-2 text-sm font-medium no-underline transition-colors"
              :class="
                activeTab === item.key
                  ? 'bg-primary/15 text-primary font-semibold border border-primary/25'
                  : 'text-muted hover:bg-soft hover:text-[var(--text-main)] border border-transparent'
              "
              @click="closeDrawer"
            >
              <span class="flex items-center gap-3 min-w-0">
                <span class="flex h-5 w-5 shrink-0 items-center justify-center [&_.nav-svg]:h-[18px] [&_.nav-svg]:w-[18px]">
                  <SidebarNavIcon :name="item.icon" />
                </span>
                <span class="truncate">{{ t(item.labelKey) }}</span>
              </span>
              <span
                v-if="item.badge !== undefined"
                class="shrink-0 rounded-full px-2 py-0.5 font-mono text-xs font-semibold"
                :class="
                  item.badgeDanger
                    ? 'bg-rose/20 text-rose border border-rose/30'
                    : activeTab === item.key
                      ? 'bg-primary text-white'
                      : 'bg-soft text-muted border border-glass'
                "
              >
                {{ item.badge }}
              </span>
            </RouterLink>
          </li>
        </ul>
      </nav>
    </aside>
  </dialog>
</template>
