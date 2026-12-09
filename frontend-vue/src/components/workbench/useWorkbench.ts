import { ref } from 'vue'
import { workbenchWideQuery } from '../../composables/layoutBreakpoints'

const STORAGE_KEY = 'chiron:workbench:open'

export const WORKBENCH_WIDTH_KEY = 'chiron:workbench-width:v1'

function readStored(): boolean {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (raw === '1') return true
    if (raw === '0') return false
  } catch {
  }
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return false
  try {
    return window.matchMedia(workbenchWideQuery()).matches
  } catch {
    return false
  }
}

export const workbenchOpen = ref<boolean>(readStored())

export interface RevealRequest {
  path: string
  seq: number
}

export const revealRequest = ref<RevealRequest | null>(null)
let revealSeq = 0

export function revealInWorkbench(path: string): void {
  const rel = String(path || '').trim().replace(/\\/g, '/').replace(/^\.\//, '')
  if (!rel) return
  revealSeq += 1
  revealRequest.value = { path: rel, seq: revealSeq }
  setWorkbenchOpen(true)
}

export function setWorkbenchOpen(next: boolean): void {
  workbenchOpen.value = next
  try {
    localStorage.setItem(STORAGE_KEY, next ? '1' : '0')
  } catch {
  }
}

export function toggleWorkbench(): void {
  setWorkbenchOpen(!workbenchOpen.value)
}
