import { computed, onScopeDispose, ref } from 'vue'

import { t } from '../../i18n'

import { createWorkspace, deleteWorkspace, getWorkspace, listWorkspaces, saveWorkspace } from './api'
import { appendNode, moveNode, removeNode, toggleNodeCollapsed, type NewNodeInput } from './useMapActions'
import type { MapViewport, SessionMapNode, WorkspaceSummary } from './types'

export const LEGACY_POSITIONS_KEY = 'chiron-map:card-positions:v3'
export const SAVE_DEBOUNCE_MS = 800

export interface Point {
  x: number
  y: number
}

export function legacyPositionsBySession(raw: string | null | undefined): Map<string, Point> {
  const out = new Map<string, Point>()
  if (!raw) return out
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return out
  }
  if (!Array.isArray(parsed)) return out

  for (const item of parsed) {
    if (!Array.isArray(item) || item.length < 2) continue
    const [cardId, position] = item as [unknown, unknown]
    if (typeof cardId !== 'string') continue
    if (!position || typeof position !== 'object') continue
    const { x, y } = position as { x?: unknown; y?: unknown }
    if (typeof x !== 'number' || typeof y !== 'number') continue
    if (!Number.isFinite(x) || !Number.isFinite(y)) continue
    const sessionId = cardId.split(':turn:')[0]
    if (!sessionId) continue
    out.set(sessionId, { x: Math.round(x), y: Math.round(y) })
  }
  return out
}

export function applyLegacyPositions(
  nodes: readonly SessionMapNode[],
  legacy: ReadonlyMap<string, Point>,
): SessionMapNode[] {
  if (legacy.size === 0) return [...nodes]
  return nodes.map(node => {
    if (node.x !== 0 || node.y !== 0) return node
    const point = node.session_id ? legacy.get(node.session_id) : undefined
    return point ? { ...node, x: point.x, y: point.y } : node
  })
}

export interface MapWorkspaceOptions {
  storage?: Pick<Storage, 'getItem'> | null
  debounceMs?: number
}

export function useSessionMapWorkspace(options: MapWorkspaceOptions = {}) {
  const storage =
    options.storage === undefined
      ? (typeof localStorage === 'undefined' ? null : localStorage)
      : options.storage
  const debounceMs = options.debounceMs ?? SAVE_DEBOUNCE_MS

  const workspaces = ref<WorkspaceSummary[]>([])
  const activeId = ref('')
  const nodes = ref<SessionMapNode[]>([])
  const viewport = ref<MapViewport>({})

  const loading = ref(false)
  const loadError = ref('')
  const saveError = ref('')
  const saving = ref(false)

  const activeWorkspace = computed(() => workspaces.value.find(w => w.id === activeId.value) ?? null)
  const activeName = computed(() => activeWorkspace.value?.name ?? '')

  let timer: ReturnType<typeof setTimeout> | null = null
  let dirty = false

  function clearTimer() {
    if (timer) {
      clearTimeout(timer)
      timer = null
    }
  }

  async function flush(): Promise<void> {
    clearTimer()
    if (!activeId.value || !dirty) return
    dirty = false
    saving.value = true
    try {
      await saveWorkspace(activeId.value, {
        name: activeName.value,
        viewport: viewport.value,
        nodes: nodes.value,
      })
      saveError.value = ''
    } catch {
      dirty = true
      saveError.value = t('chat.sessionmap.saveFailed')
    } finally {
      saving.value = false
    }
  }

  function scheduleSave() {
    dirty = true
    clearTimer()
    timer = setTimeout(() => {
      timer = null
      void flush()
    }, debounceMs)
  }

  function setNodes(next: SessionMapNode[]) {
    nodes.value = next
    scheduleSave()
  }

  function replaceNodes(next: SessionMapNode[], { persist = true } = {}) {
    nodes.value = next
    if (persist) scheduleSave()
    else dirty = false
  }

  async function select(id: string): Promise<void> {
    if (!id) return
    if (dirty) await flush()
    activeId.value = id
    loading.value = true
    loadError.value = ''
    try {
      const ws = await getWorkspace(id)
      const legacy = legacyPositionsBySession(storage?.getItem(LEGACY_POSITIONS_KEY) ?? null)
      nodes.value = applyLegacyPositions(ws.nodes, legacy)
      viewport.value = ws.viewport ?? {}
      dirty = false
    } catch {
      loadError.value = t('chat.sessionmap.serviceFailed')
      nodes.value = []
    } finally {
      loading.value = false
    }
  }

  async function load(): Promise<void> {
    loading.value = true
    loadError.value = ''
    try {
      workspaces.value = await listWorkspaces()
      if (workspaces.value.length === 0) {
        const created = await createWorkspace(t('chat.sessionmap.defaultWorkspace'))
        if (!created.id) {
          loadError.value = t('chat.sessionmap.serviceFailed')
          return
        }
        workspaces.value = [{ id: created.id, name: created.name }]
        activeId.value = created.id
        nodes.value = created.nodes
        viewport.value = created.viewport ?? {}
        dirty = false
        return
      }
      const keep = workspaces.value.some(w => w.id === activeId.value)
      await select(keep ? activeId.value : workspaces.value[0].id)
    } catch {
      loadError.value = t('chat.sessionmap.serviceFailed')
    } finally {
      loading.value = false
    }
  }

  async function createNamed(name: string): Promise<void> {
    if (dirty) await flush()
    loading.value = true
    try {
      const created = await createWorkspace(name.trim() || t('chat.sessionmap.defaultWorkspace'))
      if (!created.id) {
        loadError.value = t('chat.sessionmap.serviceFailed')
        return
      }
      workspaces.value = [...workspaces.value, { id: created.id, name: created.name }]
      activeId.value = created.id
      nodes.value = created.nodes
      viewport.value = created.viewport ?? {}
      dirty = false
      loadError.value = ''
    } catch {
      loadError.value = t('chat.sessionmap.serviceFailed')
    } finally {
      loading.value = false
    }
  }

  async function removeActive(): Promise<void> {
    const id = activeId.value
    if (!id) return
    clearTimer()
    dirty = false
    loading.value = true
    try {
      await deleteWorkspace(id)
      activeId.value = ''
      nodes.value = []
      viewport.value = {}
      workspaces.value = workspaces.value.filter(w => w.id !== id)
      await load()
    } catch {
      loadError.value = t('chat.sessionmap.serviceFailed')
    } finally {
      loading.value = false
    }
  }

  function addNode(input: NewNodeInput) {
    setNodes(appendNode(nodes.value, input))
  }

  function dropNode(nodeId: string) {
    setNodes(removeNode(nodes.value, nodeId))
  }

  function dragNode(nodeId: string, position: Point) {
    setNodes(moveNode(nodes.value, nodeId, position))
  }

  function collapseNode(nodeId: string) {
    setNodes(toggleNodeCollapsed(nodes.value, nodeId))
  }

  function setViewport(next: MapViewport) {
    viewport.value = next
    scheduleSave()
  }

  onScopeDispose(() => {
    clearTimer()
    if (dirty) void flush()
  })

  return {
    workspaces,
    activeId,
    activeName,
    nodes,
    viewport,
    loading,
    loadError,
    saveError,
    saving,
    load,
    select,
    createNamed,
    removeActive,
    flush,
    addNode,
    dropNode,
    dragNode,
    collapseNode,
    replaceNodes,
    setViewport,
  }
}
