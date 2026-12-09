import { computed, onUnmounted, ref } from 'vue'
import { CHAT_DOCK_MIN_WIDTH, CHAT_DOCK_MAX_RATIO, clampDockWidth } from './chatLayout'

const DEAD_ZONE_PX = 4
const MIN_WIDTH = CHAT_DOCK_MIN_WIDTH
const MAX_RATIO = CHAT_DOCK_MAX_RATIO

export interface SplitWidthOptions {
  storageKey: string
  handleSide: () => 'left' | 'right'
}

export function useSplitWidth(opts: SplitWidthOptions) {
  function readWidth(): number | null {
    try {
      const raw = localStorage.getItem(opts.storageKey)
      if (!raw) return null
      const n = Number.parseInt(raw, 10)
      return Number.isFinite(n) && n > 0 ? n : null
    } catch {
      return null
    }
  }

  const paneRef = ref<HTMLElement | null>(null)
  const paneWidth = ref<number | null>(readWidth())
  const resizing = ref(false)

  function clampWidth(px: number): number {
    return clampDockWidth({
      next: px,
      pane: paneRef.value,
      minWidth: MIN_WIDTH,
      maxRatio: MAX_RATIO,
    })
  }

  function persistWidth() {
    if (paneWidth.value === null) return
    try {
      localStorage.setItem(opts.storageKey, String(paneWidth.value))
    } catch {
    }
  }

  let startX = 0
  let startWidth = 0
  let pressing = false
  let widthBeforeDrag: number | null = null

  function onResizeEscape(e: KeyboardEvent) {
    if (e.key !== 'Escape') return
    e.preventDefault()
    e.stopPropagation()
    cancelResize()
  }

  function cancelResize() {
    resizing.value = false
    pressing = false
    window.removeEventListener('keydown', onResizeEscape, true)
    paneWidth.value = widthBeforeDrag
  }

  function onResizeStart(e: PointerEvent) {
    const el = paneRef.value
    if (!el) return
    pressing = true
    resizing.value = false
    startX = e.clientX
    startWidth = el.getBoundingClientRect().width
    widthBeforeDrag = paneWidth.value
    ;(e.currentTarget as HTMLElement).setPointerCapture?.(e.pointerId)
    e.preventDefault()
  }

  function onResizeMove(e: PointerEvent) {
    if (!pressing && !resizing.value) return
    if (!resizing.value) {
      if (Math.abs(e.clientX - startX) < DEAD_ZONE_PX) return
      resizing.value = true
      window.addEventListener('keydown', onResizeEscape, true)
    }
    const delta = opts.handleSide() === 'left' ? startX - e.clientX : e.clientX - startX
    paneWidth.value = clampWidth(startWidth + delta)
  }

  function onResizeEnd(e: PointerEvent) {
    pressing = false
    if (!resizing.value) {
      ;(e.currentTarget as HTMLElement).releasePointerCapture?.(e.pointerId)
      return
    }
    resizing.value = false
    window.removeEventListener('keydown', onResizeEscape, true)
    ;(e.currentTarget as HTMLElement).releasePointerCapture?.(e.pointerId)
    persistWidth()
  }

  function onResizeKey(e: KeyboardEvent) {
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
    e.preventDefault()
    const base = paneWidth.value ?? paneRef.value?.getBoundingClientRect().width ?? MIN_WIDTH
    const step = opts.handleSide() === 'left' ? -16 : 16
    const next = clampWidth(base + (e.key === 'ArrowLeft' ? -step : step))
    paneWidth.value = next
    persistWidth()
  }

  function resetWidth() {
    paneWidth.value = null
    resizing.value = false
    window.removeEventListener('keydown', onResizeEscape, true)
    try {
      localStorage.removeItem(opts.storageKey)
    } catch {
    }
  }

  const paneStyle = computed(() =>
    paneWidth.value ? { width: `${paneWidth.value}px`, flex: '0 0 auto' } : {},
  )

  onUnmounted(() => window.removeEventListener('keydown', onResizeEscape, true))

  return {
    paneRef,
    paneWidth,
    resizing,
    paneStyle,
    onResizeStart,
    onResizeMove,
    onResizeEnd,
    onResizeKey,
    resetWidth,
  }
}
