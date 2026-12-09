import type { SessionMapNode } from './types'

export interface MapSessionMeta {
  id: string
  title?: string
  alias?: string
  tag?: string
  pinned?: boolean
  parent_session_id?: string
  parent_title?: string
  branch_from_seq?: number
}

export interface MapCard {
  id: string
  sessionId: string
  title: string
  alias: string
  tag: string
  color: string
  branchFromSeq: number
  parentTitle: string
  childCount: number
  descendantCount: number
  collapsed: boolean
  running: boolean
  hasSession: boolean
  x: number
  y: number
  pinned: boolean
}

export interface MapEdge {
  id: string
  source: string
  target: string
  kind: string
}

export interface MapGraph {
  cards: MapCard[]
  edges: MapEdge[]
}

export interface BuildMapGraphOptions {
  sessions?: Map<string, MapSessionMeta>
  collapsed?: ReadonlySet<string>
  running?: ReadonlySet<string>
  visibleOnly?: ReadonlySet<string>
}

function collectChildren(nodes: SessionMapNode[]): Map<string, string[]> {
  const ids = new Set(nodes.map(n => n.id))
  const children = new Map<string, string[]>()
  for (const node of nodes) {
    const parent = node.parent_node_id
    if (!parent || parent === node.id || !ids.has(parent)) continue
    const list = children.get(parent)
    if (list) list.push(node.id)
    else children.set(parent, [node.id])
  }
  return children
}

function countDescendants(children: Map<string, string[]>, nodes: SessionMapNode[]): Map<string, number> {
  const counts = new Map<string, number>()
  const inStack = new Set<string>()
  const visit = (id: string): number => {
    const known = counts.get(id)
    if (known !== undefined) return known
    if (inStack.has(id)) return 0
    inStack.add(id)
    let total = 0
    for (const child of children.get(id) ?? []) total += 1 + visit(child)
    inStack.delete(id)
    counts.set(id, total)
    return total
  }
  for (const node of nodes) visit(node.id)
  return counts
}

function hiddenByCollapse(children: Map<string, string[]>, collapsed: ReadonlySet<string>): Set<string> {
  const hidden = new Set<string>()
  const walk = (id: string, seen: Set<string>) => {
    for (const child of children.get(id) ?? []) {
      if (seen.has(child)) continue
      seen.add(child)
      hidden.add(child)
      walk(child, seen)
    }
  }
  for (const root of collapsed) walk(root, new Set([root]))
  for (const root of collapsed) hidden.delete(root)
  return hidden
}

export function buildMapGraph(nodes: SessionMapNode[], options: BuildMapGraphOptions = {}): MapGraph {
  const { sessions, collapsed, running, visibleOnly } = options
  const children = collectChildren(nodes)
  const collapseRoots = collapsed ?? new Set<string>()
  const hidden = hiddenByCollapse(children, collapseRoots)
  const descendants = countDescendants(children, nodes)

  const cards: MapCard[] = []
  for (const node of nodes) {
    if (node.hidden) continue
    if (hidden.has(node.id)) continue
    if (visibleOnly && !visibleOnly.has(node.id)) continue

    const meta = node.session_id ? sessions?.get(node.session_id) : undefined
    const alias = (meta?.alias ?? '').trim()
    const sessionTitle = (meta?.title ?? '').trim()
    const nodeTitle = (node.title ?? '').trim()

    cards.push({
      id: node.id,
      sessionId: node.session_id ?? '',
      title: alias || nodeTitle || sessionTitle || (node.session_id ?? ''),
      alias,
      tag: (meta?.tag ?? '').trim(),
      color: (node.color ?? '').trim(),
      branchFromSeq: node.branch_from_seq ?? meta?.branch_from_seq ?? 0,
      parentTitle: (meta?.parent_title ?? '').trim(),
      childCount: (children.get(node.id) ?? []).length,
      descendantCount: descendants.get(node.id) ?? 0,
      collapsed: collapseRoots.has(node.id),
      running: !!node.session_id && !!running?.has(node.session_id),
      hasSession: !!node.session_id,
      x: Number.isFinite(node.x) ? node.x : 0,
      y: Number.isFinite(node.y) ? node.y : 0,
      pinned: !!node.pinned,
    })
  }

  const visible = new Set(cards.map(c => c.id))
  const edges: MapEdge[] = []
  for (const node of nodes) {
    const parent = node.parent_node_id
    if (!parent || !visible.has(parent) || !visible.has(node.id)) continue
    const kind = (node.edge_kind ?? '').trim() || 'manual'
    edges.push({ id: `${parent}->${node.id}`, source: parent, target: node.id, kind })
  }

  return { cards, edges }
}

export function findCardBySession(cards: MapCard[], sessionId: string): MapCard | null {
  if (!sessionId) return null
  return cards.find(c => c.sessionId === sessionId) ?? null
}

export function ancestorsToExpand(nodes: SessionMapNode[], targetNodeId: string): string[] {
  if (!targetNodeId) return []
  const byId = new Map(nodes.map(n => [n.id, n]))
  const out: string[] = []
  const seen = new Set<string>([targetNodeId])
  let current = byId.get(targetNodeId)?.parent_node_id ?? ''
  while (current && !seen.has(current)) {
    seen.add(current)
    out.push(current)
    current = byId.get(current)?.parent_node_id ?? ''
  }
  return out
}
