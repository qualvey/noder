<script lang="ts">
export type AppSelectBadgeTone = 'cyan' | 'amber' | 'rose' | 'muted' | 'primary'

export interface AppSelectOption<V extends string | number = string | number> {
  value: V
  label: string
  /** 左侧小图标（走 AppIcon 具名 SVG） */
  icon?: string
  /** 标签右侧小徽章（如协议徽章） */
  badge?: string
  badgeTone?: AppSelectBadgeTone
  /** 行右侧原因徽章（如协议不匹配） */
  trailingBadge?: string
  trailingBadgeTone?: AppSelectBadgeTone
  /** 行右侧图标（如商城锁定锁） */
  trailingIcon?: string
  /** 第二行 muted 副文案 */
  sublabel?: string
  /** 标签用等宽字体（URL/账号类材料） */
  monoLabel?: boolean
  disabled?: boolean
}
</script>

<script setup lang="ts" generic="V extends string | number">
// 共用自定义下拉（替代原生 <select>）：
// - 触发器 Elevated 底 + 发丝边 + 10px 圆角，聚焦/展开为 lime 环/边；明暗主题全走 styles.css token。
// - 菜单 Teleport 到 body 的 fixed 浮层（向上翻转 + 视口收拢），避免被弹窗 overflow 裁断。
// - 键盘：↑↓/Home/End 移动活动项，Enter/Space 选中关闭，Esc 关闭回焦，Tab 关闭；role=listbox/option。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import AppIcon from './AppIcon.vue'

const props = withDefaults(defineProps<{
  modelValue?: V | null
  options: AppSelectOption<V>[]
  placeholder?: string
  disabled?: boolean
  size?: 'default' | 'compact'
  /** 触发器内 muted 前缀文案（如排序场景的「排序」） */
  prefix?: string
  /** 覆盖触发器左侧图标；默认取选中项 icon */
  triggerIcon?: string
  ariaLabel?: string
  /** 菜单最小宽度（css 长度字符串或 px 数值）；默认不小于触发器 */
  menuMinWidth?: string | number
  menuAlign?: 'left' | 'right'
}>(), {
  modelValue: null,
  placeholder: '',
  disabled: false,
  size: 'default',
  prefix: '',
  triggerIcon: '',
  ariaLabel: '',
  menuMinWidth: 0,
  menuAlign: 'left',
})

const emit = defineEmits<{
  (e: 'update:modelValue', value: V): void
}>()

// useId 可能含冒号，清洗后用于 HTML id / aria-activedescendant
const uid = useId().replace(/[^a-zA-Z0-9_-]/g, '')

const open = ref(false)
const activeIndex = ref(-1)
const placed = ref(false)
const rootRef = ref<HTMLElement | null>(null)
const triggerRef = ref<HTMLButtonElement | null>(null)
const menuRef = ref<HTMLElement | null>(null)
const menuStyle = ref<{ left: string; top: string; width: string }>({ left: '0px', top: '0px', width: '0px' })
let suppressNextClick = false

const menuId = `${uid}-menu`
function optionId(index: number) {
  return `${uid}-option-${index}`
}

const selectedOption = computed<AppSelectOption<V> | undefined>(() =>
  props.options.find((o) => o.value === props.modelValue),
)
const selectedIndex = computed(() =>
  props.options.findIndex((o) => o.value === props.modelValue),
)
const triggerIconName = computed(() => props.triggerIcon || selectedOption.value?.icon || '')

const BADGE_TONES: Record<AppSelectBadgeTone, string> = {
  cyan: 'border-accent-cyan/30 bg-accent-cyan/15 text-accent-cyan',
  amber: 'border-amber/30 bg-amber/15 text-amber',
  rose: 'border-rose/30 bg-rose/15 text-rose',
  primary: 'border-primary/30 bg-primary/15 text-primary',
  muted: 'border-glass bg-soft text-muted',
}
function badgeClass(tone?: AppSelectBadgeTone) {
  return `inline-flex shrink-0 items-center whitespace-nowrap rounded border px-1.5 py-px font-mono text-[10px] font-medium uppercase tracking-wide ${BADGE_TONES[tone ?? 'muted']}`
}

const triggerClasses = computed(() => [
  props.size === 'compact' ? 'h-8 px-2.5 text-xs' : 'h-9 px-3 text-[13px]',
  'flex w-full items-center gap-2 rounded-[10px] border bg-elevated text-main outline-none transition-colors',
  open.value
    ? 'border-primary/60'
    : 'border-glass hover:border-primary/35 hover:bg-hover-weak',
  'focus-visible:border-primary/60 focus-visible:ring-2 focus-visible:ring-primary/25',
  props.disabled ? 'cursor-not-allowed opacity-50' : 'cursor-pointer',
])

function optionClasses(opt: AppSelectOption<V>, index: number) {
  const selected = opt.value === props.modelValue
  const active = open.value && index === activeIndex.value
  return [
    'flex w-full items-center gap-2 rounded-md px-2 text-left text-[13px] text-main outline-none transition-colors',
    opt.sublabel ? 'py-1.5' : props.size === 'compact' ? 'h-8' : 'h-9',
    selected ? (active ? 'bg-primary/20' : 'bg-primary/15') : active ? 'bg-hover' : '',
    opt.disabled ? 'cursor-not-allowed' : 'cursor-pointer',
  ]
}

function firstEnabledIndex() {
  return props.options.findIndex((o) => !o.disabled)
}
function lastEnabledIndex() {
  for (let i = props.options.length - 1; i >= 0; i--) {
    if (!props.options[i].disabled) return i
  }
  return -1
}
function moveActive(dir: 1 | -1) {
  const len = props.options.length
  if (!len) return
  let idx = activeIndex.value
  for (let step = 0; step < len; step++) {
    idx = (idx + dir + len) % len
    if (!props.options[idx].disabled) break
  }
  if (idx >= 0 && !props.options[idx].disabled) {
    activeIndex.value = idx
    void nextTick(scrollActiveIntoView)
  }
}

function parseMenuMinWidth() {
  const v = props.menuMinWidth
  if (!v) return 0
  if (typeof v === 'number') return v
  const n = parseFloat(v)
  return Number.isFinite(n) ? n : 0
}

function clampMenuLeft(left: number, width: number) {
  return Math.max(8, Math.min(left, window.innerWidth - width - 8))
}

function placeMenu() {
  const trigger = triggerRef.value
  const menu = menuRef.value
  if (!trigger || !menu) return
  const rect = trigger.getBoundingClientRect()
  const width = Math.min(
    window.innerWidth - 16,
    Math.max(rect.width, parseMenuMinWidth()),
  )
  const left = clampMenuLeft(
    props.menuAlign === 'right' ? rect.right - width : rect.left,
    width,
  )
  const height = menu.offsetHeight
  let top = rect.bottom + 6
  if (top + height > window.innerHeight - 8) {
    const above = rect.top - height - 6
    top = above >= 8 ? above : Math.max(8, window.innerHeight - height - 8)
  }
  menuStyle.value = { left: `${left}px`, top: `${top}px`, width: `${width}px` }
  placed.value = true
}

function scrollActiveIntoView() {
  const menu = menuRef.value
  if (!menu || activeIndex.value < 0) return
  const el = menu.querySelector<HTMLElement>(`#${optionId(activeIndex.value)}`)
  if (!el) return
  if (el.offsetTop < menu.scrollTop) {
    menu.scrollTop = el.offsetTop - 4
  } else if (el.offsetTop + el.offsetHeight > menu.scrollTop + menu.clientHeight) {
    menu.scrollTop = el.offsetTop + el.offsetHeight - menu.clientHeight + 4
  }
}

async function openMenu() {
  if (props.disabled || !props.options.length) return
  const trigger = triggerRef.value
  if (trigger) {
    const rect = trigger.getBoundingClientRect()
    const width = Math.min(window.innerWidth - 16, Math.max(rect.width, parseMenuMinWidth()))
    const left = clampMenuLeft(props.menuAlign === 'right' ? rect.right - width : rect.left, width)
    menuStyle.value = { left: `${left}px`, top: `${rect.bottom + 6}px`, width: `${width}px` }
  }
  activeIndex.value = selectedIndex.value >= 0 ? selectedIndex.value : firstEnabledIndex()
  placed.value = false
  open.value = true
  await nextTick()
  placeMenu()
  scrollActiveIntoView()
}

function closeMenu() {
  open.value = false
  placed.value = false
}

function focusTrigger() {
  triggerRef.value?.focus()
}

function selectOption(index: number) {
  const opt = props.options[index]
  if (!opt || opt.disabled) return
  emit('update:modelValue', opt.value)
  closeMenu()
  focusTrigger()
}

function onTriggerClick() {
  if (suppressNextClick) {
    suppressNextClick = false
    return
  }
  if (props.disabled) return
  if (open.value) closeMenu()
  else void openMenu()
}

function onKeyUp(e: KeyboardEvent) {
  // 键盘 Enter/Space 的原生 click 紧随其后到达；统一以 0ms 定时在 click 处理完后清抑制标记
  if (e.key === 'Enter' || e.key === ' ') {
    window.setTimeout(() => {
      suppressNextClick = false
    }, 0)
  }
}

function onTriggerKeydown(e: KeyboardEvent) {
  if (props.disabled) return
  const key = e.key
  if (key === 'ArrowDown' || key === 'ArrowUp') {
    e.preventDefault()
    if (!open.value) void openMenu()
    else moveActive(key === 'ArrowDown' ? 1 : -1)
  } else if (key === 'Home' && open.value) {
    e.preventDefault()
    const idx = firstEnabledIndex()
    if (idx >= 0) {
      activeIndex.value = idx
      void nextTick(scrollActiveIntoView)
    }
  } else if (key === 'End' && open.value) {
    e.preventDefault()
    const idx = lastEnabledIndex()
    if (idx >= 0) {
      activeIndex.value = idx
      void nextTick(scrollActiveIntoView)
    }
  } else if (key === 'Escape' && open.value) {
    e.preventDefault()
    closeMenu()
    focusTrigger()
  } else if (key === 'Tab' && open.value) {
    closeMenu()
  } else if ((key === 'Enter' || key === ' ') && open.value) {
    // 拦截原生按钮激活（其 click 会紧随到达，由 suppressNextClick 吞掉）
    e.preventDefault()
    suppressNextClick = true
    if (activeIndex.value >= 0) selectOption(activeIndex.value)
  }
  // 关闭态 Enter/Space：不拦截，走原生 click 触发开关（见 onTriggerClick）
}

function onOptionClick(index: number) {
  selectOption(index)
}

function onOptionHover(index: number) {
  if (!props.options[index]?.disabled) activeIndex.value = index
}

function onDocPointerDown(e: PointerEvent) {
  if (!open.value) return
  const target = e.target as Node
  if (rootRef.value?.contains(target) || menuRef.value?.contains(target)) return
  closeMenu()
}

function onDocScroll(e: Event) {
  if (!open.value) return
  const target = e.target as Node
  if (target === document) {
    closeMenu()
    return
  }
  if (menuRef.value?.contains(target)) return
  closeMenu()
}

function onResize() {
  if (open.value) closeMenu()
}

onMounted(() => {
  document.addEventListener('pointerdown', onDocPointerDown, true)
  document.addEventListener('scroll', onDocScroll, true)
  window.addEventListener('resize', onResize)
})

onBeforeUnmount(() => {
  document.removeEventListener('pointerdown', onDocPointerDown, true)
  document.removeEventListener('scroll', onDocScroll, true)
  window.removeEventListener('resize', onResize)
  closeMenu()
})

watch(
  () => props.disabled,
  (disabled) => {
    if (disabled) closeMenu()
  },
)

watch(
  () => props.options.length,
  (len) => {
    if (open.value && activeIndex.value >= len) {
      activeIndex.value = selectedIndex.value >= 0 ? selectedIndex.value : firstEnabledIndex()
      void nextTick(scrollActiveIntoView)
    }
  },
)
</script>

<template>
  <div ref="rootRef" class="relative inline-flex max-w-full">
    <button
      ref="triggerRef"
      type="button"
      :class="triggerClasses"
      :disabled="disabled"
      aria-haspopup="listbox"
      :aria-expanded="open"
      :aria-controls="menuId"
      :aria-activedescendant="open && activeIndex >= 0 ? optionId(activeIndex) : undefined"
      :aria-label="ariaLabel || placeholder || undefined"
      @click="onTriggerClick"
      @keydown="onTriggerKeydown"
      @keyup="onKeyUp"
    >
      <AppIcon
        v-if="triggerIconName"
        :name="triggerIconName"
        :size="14"
        class="shrink-0 text-muted"
      />
      <span v-if="prefix" class="shrink-0 whitespace-nowrap text-muted">{{ prefix }}</span>
      <span
        v-if="selectedOption"
        class="min-w-0 truncate"
        :class="[
          selectedOption.monoLabel ? 'font-mono text-xs' : '',
          'font-medium',
        ]"
      >{{ selectedOption.label }}</span>
      <span v-else class="min-w-0 truncate text-muted">{{ placeholder }}</span>
      <span v-if="selectedOption?.badge" :class="badgeClass(selectedOption.badgeTone)">{{ selectedOption.badge }}</span>
      <AppIcon
        name="chevron-down"
        :size="14"
        class="ml-auto shrink-0 text-muted transition-transform duration-150"
        :class="open ? 'rotate-180' : ''"
      />
    </button>

    <Teleport to="body">
      <div
        v-if="open"
        :id="menuId"
        ref="menuRef"
        role="listbox"
        :aria-label="ariaLabel || placeholder || undefined"
        class="app-select-menu fixed z-[1200] max-h-[min(336px,calc(100dvh-16px))] overflow-y-auto overscroll-contain rounded-[10px] border border-glass bg-elevated p-1 shadow-lg"
        :style="{ ...menuStyle, visibility: placed ? 'visible' : 'hidden' }"
      >
        <button
          v-for="(opt, index) in options"
          :id="optionId(index)"
          :key="String(opt.value)"
          type="button"
          tabindex="-1"
          role="option"
          :aria-selected="opt.value === modelValue"
          :aria-disabled="!!opt.disabled"
          :class="optionClasses(opt, index)"
          @click="onOptionClick(index)"
          @mouseenter="onOptionHover(index)"
        >
          <AppIcon
            v-if="opt.icon"
            :name="opt.icon"
            :size="14"
            class="shrink-0"
            :class="opt.value === modelValue ? 'text-primary' : 'text-muted'"
          />
          <span class="min-w-0 flex-1" :class="opt.disabled ? 'opacity-60 saturate-50' : ''">
            <span class="flex items-center gap-2">
              <span
                class="min-w-0 truncate"
                :class="[
                  opt.monoLabel ? 'font-mono text-xs' : '',
                  opt.value === modelValue ? 'font-medium' : '',
                ]"
              >{{ opt.label }}</span>
              <span v-if="opt.badge" :class="badgeClass(opt.badgeTone)">{{ opt.badge }}</span>
            </span>
            <span v-if="opt.sublabel" class="mt-0.5 block truncate text-[11px] leading-tight text-muted">{{ opt.sublabel }}</span>
          </span>
          <span v-if="opt.trailingBadge" :class="badgeClass(opt.trailingBadgeTone ?? 'amber')">{{ opt.trailingBadge }}</span>
          <AppIcon v-if="opt.trailingIcon" :name="opt.trailingIcon" :size="14" class="shrink-0 text-muted" />
          <AppIcon v-if="opt.value === modelValue" name="check" :size="14" class="shrink-0 text-primary" />
        </button>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
/* 打开动效允许保留自定义关键帧（AGENTS.md 步骤 4 例外） */
.app-select-menu {
  animation: app-select-in 120ms ease-out;
  transform-origin: top center;
}
@keyframes app-select-in {
  from {
    opacity: 0;
    transform: translateY(4px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}
@media (prefers-reduced-motion: reduce) {
  .app-select-menu {
    animation: none;
  }
}
</style>
