import { nextTick, ref } from 'vue'

export interface PopoverState {
  title: string
  x: number
  y: number
  onConfirm: () => void
}

export function clampToViewport(x: number, y: number, w: number, h: number, pad = 10) {
  const maxX = window.innerWidth - w - pad
  const maxY = window.innerHeight - h - pad
  return {
    x: Math.max(pad, Math.min(x, maxX)),
    y: Math.max(pad, Math.min(y, maxY)),
  }
}

/**
 * 鼠标位置删除确认弹窗状态。
 * 定位逻辑：优先按钮上方，顶部空间不足则翻转到下方，水平居中并 clamp 到视口。
 * nextTick 后按真实 popover 尺寸二次校正。
 */
export function usePopover() {
  const popover = ref<PopoverState | null>(null)

  function showPopover(targetEl: Element, title: string, onConfirm: () => void) {
    const el = (targetEl as HTMLElement).closest?.('button, .btn, .icon-btn') || targetEl
    const rect = el.getBoundingClientRect()
    const targetCenterX = rect.left + rect.width / 2

    const gap = 8
    const estWidth = 260
    const estHeight = 88

    // 优先上方
    let initLeft = Math.round(targetCenterX - estWidth / 2)
    let initTop = Math.round(rect.top - estHeight - gap)
    // 空间不足翻转到下方
    if (initTop < 10) {
      initTop = Math.round(rect.bottom + gap)
    }
    const clamped = clampToViewport(initLeft, initTop, estWidth, estHeight, 10)
    initLeft = clamped.x
    initTop = clamped.y

    popover.value = { title, x: initLeft, y: initTop, onConfirm }

    nextTick().then(() => {
      if (!popover.value || popover.value.title !== title) return
      const popEl = document.querySelector('.delete-confirm-popover') as HTMLElement | null
      if (!popEl) return
      const r = popEl.getBoundingClientRect()
      const c = clampToViewport(popover.value!.x, popover.value!.y, r.width, r.height, 8)
      if (c.x !== popover.value!.x || c.y !== popover.value!.y) {
        popover.value = { ...popover.value!, x: c.x, y: c.y }
      }
    })
  }

  function hidePopover() {
    popover.value = null
  }

  function confirmPopover() {
    const p = popover.value
    hidePopover()
    if (p) p.onConfirm()
  }

  return { popover, showPopover, hidePopover, confirmPopover }
}
