import type { SessionMapNode } from './types'

export const LAYOUT_COLUMN_WIDTH = 340
export const LAYOUT_ROW_HEIGHT = 180
export const LAYOUT_ORIGIN_X = 80
export const LAYOUT_ORIGIN_Y = 80

function depthOf(nodes: Map<string, SessionMapNode>): Map<string, number> {
  const depth = new Map<string, number>()
  const visiting = new Set<string>()

  const visit = (id: string): number => {
    const known = depth.get(id)
    if (known !== undefined) return known
    if (visiting.has(id)) return 0
    const parent = nodes.get(id)?.parent_node_id
    if (!parent || !nodes.has(parent)) {
      depth.set(id, 0)
      return 0
    }
    visiting.add(id)
    const d = visit(parent) + 1
    visiting.delete(id)
    depth.set(id, d)
    return d
  }

  for (const id of nodes.keys()) visit(id)
  return depth
}

export function layoutNodes(nodes: readonly SessionMapNode[]): SessionMapNode[] {
  const byId = new Map(nodes.map(n => [n.id, n]))
  const depth = depthOf(byId)
  const laneCursor = new Map<number, number>()

  return nodes.map(node => {
    const column = depth.get(node.id) ?? 0
    const row = laneCursor.get(column) ?? 0
    laneCursor.set(column, row + 1)
    return {
      ...node,
      x: LAYOUT_ORIGIN_X + column * LAYOUT_COLUMN_WIDTH,
      y: LAYOUT_ORIGIN_Y + row * LAYOUT_ROW_HEIGHT,
    }
  })
}
