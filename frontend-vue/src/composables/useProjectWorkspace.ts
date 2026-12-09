import { reactive } from 'vue'

export interface ProjectWorkspaceState {
  open: string[]
  active: string
  sessions: Record<string, string>
  workbench: Record<string, boolean>
  pinned: string[]
}

const STORAGE_PREFIX = 'chiron.project-workspace.v1'

const state = reactive<ProjectWorkspaceState>({
  open: [],
  active: '',
  sessions: {},
  workbench: {},
  pinned: [],
})

let storageKey = STORAGE_PREFIX

function persist(): void {
  try {
    localStorage.setItem(storageKey, JSON.stringify(state))
  } catch {
  }
}

function resetInPlace(next: Partial<ProjectWorkspaceState> = {}): void {
  state.open = Array.isArray(next.open) ? next.open.filter(Boolean) : []
  state.active = typeof next.active === 'string' && state.open.includes(next.active) ? next.active : ''
  state.sessions = next.sessions && typeof next.sessions === 'object' ? { ...next.sessions } : {}
  state.workbench = next.workbench && typeof next.workbench === 'object' ? { ...next.workbench } : {}
  state.pinned = Array.isArray(next.pinned) ? next.pinned.filter(Boolean) : []
}

export function loadProjectWorkspace(userId: string): void {
  const nextKey = userId ? `${STORAGE_PREFIX}:${userId}` : STORAGE_PREFIX
  if (nextKey === storageKey) return
  storageKey = nextKey
  let parsed: Partial<ProjectWorkspaceState> = {}
  try {
    const raw = localStorage.getItem(storageKey)
    parsed = raw ? (JSON.parse(raw) as Partial<ProjectWorkspaceState>) : {}
  } catch {
    parsed = {}
  }
  resetInPlace(parsed)
}

export function resetProjectWorkspace(): void {
  resetInPlace()
  persist()
}

export function pruneProjectWorkspace(knownProjectIds: Iterable<string>): void {
  const known = new Set(knownProjectIds)
  const open = state.open.filter(id => known.has(id))
  const sessions: Record<string, string> = {}
  for (const [pid, sid] of Object.entries(state.sessions)) {
    if (known.has(pid)) sessions[pid] = sid
  }
  const workbench: Record<string, boolean> = {}
  for (const [pid, openState] of Object.entries(state.workbench)) {
    if (known.has(pid)) workbench[pid] = openState
  }
  const pinned = state.pinned.filter(id => known.has(id) && open.includes(id))
  const active = open.includes(state.active) ? state.active : (open[open.length - 1] || '')
  resetInPlace({ open, active, sessions, workbench, pinned })
  persist()
}

export function ensureProjectTab(projectId: string): void {
  if (!projectId) return
  if (!state.open.includes(projectId)) {
    state.open.push(projectId)
    persist()
  }
}

export function activateProjectTab(projectId: string): void {
  if (!projectId) return
  ensureProjectTab(projectId)
  if (state.active !== projectId) {
    state.active = projectId
    persist()
  }
}

export function closeProjectTab(projectId: string): string {
  const index = state.open.indexOf(projectId)
  if (index < 0) return state.active
  state.open.splice(index, 1)
  state.pinned = state.pinned.filter(id => id !== projectId)
  delete state.sessions[projectId]
  delete state.workbench[projectId]
  if (state.active === projectId) {
    state.active = state.open[index] || state.open[index - 1] || ''
  }
  persist()
  return state.active
}

export function rememberProjectSession(projectId: string, sessionId: string): void {
  if (!projectId || !sessionId) return
  let changed = false
  for (const pid of Object.keys(state.sessions)) {
    if (pid !== projectId && state.sessions[pid] === sessionId) {
      delete state.sessions[pid]
      changed = true
    }
  }
  if (state.sessions[projectId] === sessionId && !changed) return
  state.sessions[projectId] = sessionId
  persist()
}

export function forgetProjectSession(sessionId: string): void {
  if (!sessionId) return
  let changed = false
  for (const pid of Object.keys(state.sessions)) {
    if (state.sessions[pid] === sessionId) {
      delete state.sessions[pid]
      changed = true
    }
  }
  if (changed) persist()
}

export function deactivateProjectTab(): void {
  if (state.active === '') return
  state.active = ''
  persist()
}

export function lastProjectSession(projectId: string): string {
  return state.sessions[projectId] || ''
}

export function toggleProjectPinned(projectId: string): boolean {
  if (!projectId) return false
  const at = state.pinned.indexOf(projectId)
  if (at >= 0) {
    state.pinned.splice(at, 1)
    persist()
    return false
  }
  if (!state.open.includes(projectId)) return false
  state.pinned.push(projectId)
  const openAt = state.open.indexOf(projectId)
  if (openAt > 0) {
    state.open.splice(openAt, 1)
    state.open.unshift(projectId)
  }
  persist()
  return true
}

export function isProjectPinned(projectId: string): boolean {
  return state.pinned.includes(projectId)
}

export function moveProjectTab(sourceId: string, targetId: string): void {
  if (!sourceId || !targetId || sourceId === targetId) return
  const from = state.open.indexOf(sourceId)
  const to = state.open.indexOf(targetId)
  if (from < 0 || to < 0) return
  state.open.splice(from, 1)
  state.open.splice(to, 0, sourceId)
  persist()
}

export function closeOtherProjectTabs(keepId: string): string {
  if (!state.open.includes(keepId)) return state.active
  state.open = [keepId]
  state.active = keepId
  state.pinned = state.pinned.filter(id => id === keepId)
  for (const pid of Object.keys(state.sessions)) if (pid !== keepId) delete state.sessions[pid]
  for (const pid of Object.keys(state.workbench)) if (pid !== keepId) delete state.workbench[pid]
  persist()
  return keepId
}

export function setProjectWorkbench(projectId: string, open: boolean): void {
  if (!projectId) return
  if (state.workbench[projectId] === open) return
  state.workbench[projectId] = open
  persist()
}

export function projectWorkbenchOpen(projectId: string): boolean {
  return state.workbench[projectId] === true
}

export function hasProjectWorkbench(projectId: string): boolean {
  return Object.prototype.hasOwnProperty.call(state.workbench, projectId)
}

export function useProjectWorkspace(): ProjectWorkspaceState {
  return state
}

export function __resetProjectWorkspaceForTests(): void {
  storageKey = STORAGE_PREFIX
  resetInPlace()
}
