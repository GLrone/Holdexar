import { computed, ref, shallowRef, watch } from 'vue'

export interface DrawerSize {
  key: string
  width: number
}

export function usePanelWidth(drawer?: DrawerSize) {
  const key = drawer ? `holdexar-drawer-${drawer.key}-width` : 'holdexar-game-detail-sidebar-width'
  const defaultWidth = drawer?.width ?? 264
  const minWidth = drawer ? 400 : 208
  const maxWidth = drawer ? 1120 : 432
  const direction = drawer ? -1 : 1

  function readWidth() {
    try {
      const value = Number(localStorage.getItem(key))
      if (Number.isInteger(value) && value >= minWidth && value <= maxWidth) return value
    } catch { /* 本机存储不可用时沿用默认宽度 */ }
    return defaultWidth
  }

  const detailBody = shallowRef<HTMLElement | null>(null)
  const saved = ref(drawer ? defaultWidth : readWidth())
  const available = ref(maxWidth)
  const preview = ref<number>()
  const clamp = (width: number) => Math.min(available.value, Math.max(minWidth, Math.round(width)))
  const sidebarWidth = computed(() => clamp(preview.value ?? saved.value))
  let drag: { target: HTMLElement; id: number; x: number; width: number } | undefined

  function save(width?: number) {
    if (width === clamp(saved.value)) return
    saved.value = width ?? defaultWidth
    try {
      if (saved.value === defaultWidth) localStorage.removeItem(key)
      else localStorage.setItem(key, String(saved.value))
    } catch { /* 存储已满时仍可调整当前页面 */ }
  }

  function start(event: PointerEvent) {
    if (drag || !event.isPrimary || event.button !== 0) return
    const target = event.currentTarget as HTMLElement
    target.setPointerCapture(event.pointerId)
    drag = { target, id: event.pointerId, x: event.clientX, width: sidebarWidth.value }
  }

  function move(event: PointerEvent) {
    if (drag?.id === event.pointerId) preview.value = drag.width + direction * (event.clientX - drag.x)
  }

  function cancel(event?: PointerEvent) {
    if (!drag || (event && drag.id !== event.pointerId)) return
    if (drag.target.hasPointerCapture(drag.id)) drag.target.releasePointerCapture(drag.id)
    drag = undefined
    preview.value = undefined
  }

  function finish(event: PointerEvent) {
    if (!drag || drag.id !== event.pointerId) return
    move(event)
    save(sidebarWidth.value)
    cancel()
  }

  function reset() {
    cancel()
    save()
  }

  function keydown(event: KeyboardEvent) {
    if (event.key === 'Escape' && drag) {
      event.stopPropagation()
      return cancel()
    }
    if (drag || event.altKey || event.ctrlKey || event.metaKey) return
    switch (event.key) {
      case 'ArrowLeft': save(clamp(sidebarWidth.value - 16 * direction)); break
      case 'ArrowRight': save(clamp(sidebarWidth.value + 16 * direction)); break
      case 'Home': save(minWidth); break
      case 'End': save(available.value); break
      case 'Enter': reset(); break
      default: return
    }
    event.preventDefault()
  }

  watch(detailBody, (body, _, cleanup) => {
    if (!body) return
    // 各游戏卡片的走势面板在打开时才读取共享宽度。
    if (drawer) saved.value = readWidth()
    let width = 0
    const measure = () => {
      if (width === body.clientWidth) return
      cancel()
      width = body.clientWidth
      // 内嵌栏为价格区保留 480px 和间距，抽屉保留左侧操作空间。
      const limit = drawer ? Math.floor(width * 0.96) : width - 480 - 16
      available.value = Math.max(minWidth, Math.min(maxWidth, limit))
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(body)
    cleanup(() => {
      observer.disconnect()
      cancel()
    })
  })

  const grip = computed(() => ({
    role: 'separator',
    tabindex: 0,
    'aria-orientation': 'vertical' as const,
    'aria-valuemin': minWidth,
    'aria-valuemax': available.value,
    'aria-valuenow': sidebarWidth.value,
    onPointerdown: start,
    onPointermove: move,
    onPointerup: finish,
    onPointercancel: cancel,
    onLostpointercapture: cancel,
    onDblclick: reset,
    onKeydown: keydown,
  }))
  return { detailBody, sidebarWidth, grip }
}
