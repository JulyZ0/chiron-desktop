export interface Selectable {
  id: string
}

export interface SelectionState {
  readonly selected: ReadonlySet<string>
  readonly anchorId: string | null
}

export type ClickModifier = 'none' | 'ctrl' | 'shift' | 'shift-ctrl'

export const EMPTY_SELECTION: SelectionState = {
  selected: new Set<string>(),
  anchorId: null,
}

export function modifierOf(event: {
  ctrlKey?: boolean
  shiftKey?: boolean
  metaKey?: boolean
}): ClickModifier {
  const additive = !!(event.ctrlKey || event.metaKey)
  if (event.shiftKey) return additive ? 'shift-ctrl' : 'shift'
  return additive ? 'ctrl' : 'none'
}

function next(ids: Iterable<string>, anchorId: string | null): SelectionState {
  return { selected: new Set(ids), anchorId }
}

export function clickSelect(
  items: readonly Selectable[],
  state: SelectionState,
  id: string,
  modifier: ClickModifier = 'none',
): SelectionState {
  if (modifier === 'none') {
    return next([id], id)
  }

  if (modifier === 'ctrl') {
    const selected = new Set(state.selected)
    if (selected.has(id)) selected.delete(id)
    else selected.add(id)
    return next(selected, id)
  }

  const anchorIndex = state.anchorId ? indexOf(items, state.anchorId) : -1
  const targetIndex = indexOf(items, id)
  if (anchorIndex < 0 || targetIndex < 0) {
    return modifier === 'shift-ctrl'
      ? next([...state.selected, id], id)
      : next([id], id)
  }

  const [from, to] = anchorIndex <= targetIndex
    ? [anchorIndex, targetIndex]
    : [targetIndex, anchorIndex]
  const range: string[] = []
  for (let i = from; i <= to; i += 1) {
    const item = items[i]
    if (item) range.push(item.id)
  }

  if (modifier === 'shift-ctrl') {
    return next([...state.selected, ...range], state.anchorId)
  }
  return next(range, state.anchorId)
}

function indexOf(items: readonly Selectable[], id: string): number {
  for (let i = 0; i < items.length; i += 1) {
    if (items[i]?.id === id) return i
  }
  return -1
}

export interface Rect {
  left: number
  top: number
  right: number
  bottom: number
}

export interface ItemRect extends Rect {
  id: string
}

export function normalizeRect(
  start: { x: number; y: number },
  end: { x: number; y: number },
): Rect {
  return {
    left: Math.min(start.x, end.x),
    top: Math.min(start.y, end.y),
    right: Math.max(start.x, end.x),
    bottom: Math.max(start.y, end.y),
  }
}

export function containsRect(outer: Rect, inner: Rect): boolean {
  return (
    inner.left >= outer.left &&
    inner.right <= outer.right &&
    inner.top >= outer.top &&
    inner.bottom <= outer.bottom
  )
}

export function marqueeSelect(
  itemRects: readonly ItemRect[],
  rect: Rect,
  state: SelectionState,
  additive = false,
): SelectionState {
  const hits: string[] = []
  for (const item of itemRects) {
    if (containsRect(rect, item)) hits.push(item.id)
  }
  if (additive) {
    return next([...state.selected, ...hits], state.anchorId)
  }
  return next(hits, hits.length > 0 ? (hits[0] ?? null) : null)
}

export function selectAll(items: readonly Selectable[], state: SelectionState): SelectionState {
  const ids = items.map((i) => i.id)
  return next(ids, state.anchorId ?? (ids[0] ?? null))
}

export function clearSelection(): SelectionState {
  return next([], null)
}

export function invertSelection(
  items: readonly Selectable[],
  state: SelectionState,
): SelectionState {
  const nextIds: string[] = []
  for (const item of items) {
    if (!state.selected.has(item.id)) nextIds.push(item.id)
  }
  return next(nextIds, state.anchorId)
}

export function pruneSelection(
  items: readonly Selectable[],
  state: SelectionState,
): SelectionState {
  const alive = new Set(items.map((i) => i.id))
  const kept: string[] = []
  for (const id of state.selected) {
    if (alive.has(id)) kept.push(id)
  }
  const anchorAlive = state.anchorId !== null && alive.has(state.anchorId)

  if (kept.length === state.selected.size && (anchorAlive || state.anchorId === null)) {
    return state
  }
  return next(kept, anchorAlive ? state.anchorId : null)
}

export function selectedItems<T extends Selectable>(
  items: readonly T[],
  state: SelectionState,
): T[] {
  return items.filter((i) => state.selected.has(i.id))
}

export function onlyFolders<T extends Selectable & { type?: string }>(
  items: readonly T[],
  state: SelectionState,
): boolean {
  const picked = selectedItems(items, state)
  return picked.length > 0 && picked.every((i) => i.type === 'folder')
}
