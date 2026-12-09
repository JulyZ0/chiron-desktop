import { ref } from 'vue'

const STORAGE_KEY = 'chiron:subagent-dock:open'

export const SUBAGENT_DOCK_WIDTH_KEY = 'chiron:subagent-dock-width:v1'

function readStored(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === '1'
  } catch {
    return false
  }
}

export const subagentDockOpen = ref<boolean>(readStored())

export function setSubagentDockOpen(next: boolean): void {
  subagentDockOpen.value = next
  try {
    localStorage.setItem(STORAGE_KEY, next ? '1' : '0')
  } catch {
  }
}

export function toggleSubagentDock(): void {
  setSubagentDockOpen(!subagentDockOpen.value)
}

export interface SubAgentFocusRequest {
  runId: string
  seq: number
}

export const subagentFocusRequest = ref<SubAgentFocusRequest | null>(null)
let focusSeq = 0

export function openSubagentDock(runId?: string): void {
  setSubagentDockOpen(true)
  const id = String(runId || '').trim()
  if (!id) return
  focusSeq += 1
  subagentFocusRequest.value = { runId: id, seq: focusSeq }
}
