import { computed, onBeforeUnmount, ref } from 'vue'
import { narrowSidebarQuery } from './layoutBreakpoints'

export interface PanelCollapseOptions {
  storageKey: string
  defaultOpen: () => boolean
  narrowQuery?: string
}

function readStored(key: string): boolean | null {
  try {
    const raw = globalThis.localStorage?.getItem(key)
    if (raw === '1') return true
    if (raw === '0') return false
  } catch {
  }
  return null
}

function writeStored(key: string, value: boolean): void {
  try {
    globalThis.localStorage?.setItem(key, value ? '1' : '0')
  } catch {
  }
}

export function usePanelCollapse(options: PanelCollapseOptions) {
  const query = options.narrowQuery ?? narrowSidebarQuery()
  const stored = readStored(options.storageKey)

  let media: MediaQueryList | null = null
  if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    media = window.matchMedia(query)
  }
  const isNarrow = ref(media?.matches ?? false)
  let wideOpen = stored ?? options.defaultOpen()
  const state = ref(isNarrow.value ? false : wideOpen)

  function persist(value: boolean): void {
    wideOpen = value
    writeStored(options.storageKey, value)
  }

  const open = computed<boolean>({
    get: () => state.value,
    set: value => {
      state.value = value
      persist(value)
    },
  })

  function onMediaChange(event: MediaQueryListEvent): void {
    isNarrow.value = event.matches
    if (event.matches) {
      state.value = false
    } else {
      state.value = wideOpen
    }
  }

  if (media) {
    if (typeof media.addEventListener === 'function') {
      media.addEventListener('change', onMediaChange)
    } else {
      ;(media as MediaQueryList & { addListener?: (cb: (e: MediaQueryListEvent) => void) => void })
        .addListener?.(onMediaChange)
    }
  }

  function setOpen(value: boolean): void {
    open.value = value
  }

  function toggle(): void {
    open.value = !open.value
  }

  onBeforeUnmount(() => {
    if (!media) return
    if (typeof media.removeEventListener === 'function') {
      media.removeEventListener('change', onMediaChange)
    } else {
      ;(media as MediaQueryList & { removeListener?: (cb: (e: MediaQueryListEvent) => void) => void })
        .removeListener?.(onMediaChange)
    }
  })

  return { open, isNarrow, setOpen, toggle }
}
