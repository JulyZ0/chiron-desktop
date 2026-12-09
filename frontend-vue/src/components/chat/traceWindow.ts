export interface TraceSpanLike {
  span_name: string
  duration_ms?: number | null
  span_id?: string
  parent_span_id?: string
  turn_id?: string
  turn_index?: number
  status?: string
}

export const DEFAULT_VISIBLE_TURNS = 3
export const DEFAULT_PAGE_SIZE = 50

export interface TurnGroup<T extends TraceSpanLike> {
  key: string
  spans: T[]
  durationMs: number
}

export function isInProgressSpan(span: TraceSpanLike): boolean {
  const status = String(span.status ?? '').toLowerCase()
  if (status === 'running' || status === 'started' || status === 'pending' || status === 'in_progress') {
    return true
  }
  return span.duration_ms === null || span.duration_ms === undefined
}

export function groupSpansByTurn<T extends TraceSpanLike>(spans: readonly T[]): TurnGroup<T>[] {
  if (!spans.length) return []

  const groups: TurnGroup<T>[] = []
  const start = (key: string): TurnGroup<T> => {
    const group: TurnGroup<T> = { key, spans: [], durationMs: 0 }
    groups.push(group)
    return group
  }

  const hasTurnId = spans.some(s => typeof s.turn_id === 'string' && s.turn_id !== '')
  if (hasTurnId) {
    let current: TurnGroup<T> | null = null
    for (const span of spans) {
      const tid = typeof span.turn_id === 'string' ? span.turn_id : ''
      const key = tid ? `turn:${tid}` : ''
      if (!current || (key && current.key !== key)) {
        current = start(key || `turn:${groups.length}`)
      }
      current.spans.push(span)
    }
  } else {
    let current: TurnGroup<T> | null = null
    let prevIndex: number | undefined
    for (const span of spans) {
      const idx = typeof span.turn_index === 'number' && Number.isFinite(span.turn_index)
        ? span.turn_index
        : undefined
      const isTurnRoot = span.span_name === 'turn'
      const indexChanged = idx !== undefined && prevIndex !== undefined && idx !== prevIndex
      if (!current || isTurnRoot || indexChanged) {
        current = start(`turn:${groups.length}`)
      }
      if (idx !== undefined) prevIndex = idx
      current.spans.push(span)
    }
  }

  for (const group of groups) group.durationMs = sumTopLevelDurationMs(group.spans)
  return groups
}

export interface CappedTurns<T extends TraceSpanLike> {
  groups: TurnGroup<T>[]
  hiddenTurns: number
}

export function capToRecentTurns<T extends TraceSpanLike>(
  groups: readonly TurnGroup<T>[],
  maxTurns: number,
): CappedTurns<T> {
  const cap = Math.floor(maxTurns)
  if (!Number.isFinite(cap) || cap <= 0 || groups.length <= cap) {
    return { groups: [...groups], hiddenTurns: 0 }
  }
  const kept = groups.slice(groups.length - cap)
  return { groups: kept, hiddenTurns: groups.length - kept.length }
}

export function sumTopLevelDurationMs(spans: readonly TraceSpanLike[]): number {
  if (!spans.length) return 0

  const ids = new Set<string>()
  for (const span of spans) {
    if (typeof span.span_id === 'string' && span.span_id) ids.add(span.span_id)
  }
  const canResolveParent = ids.size > 0

  let total = 0
  for (const span of spans) {
    if (isInProgressSpan(span)) continue
    const parent = span.parent_span_id
    if (canResolveParent && typeof parent === 'string' && parent && ids.has(parent)) continue
    const ms = Number(span.duration_ms)
    if (!Number.isFinite(ms) || ms <= 0) continue
    total += ms
  }
  return Math.round(total)
}

export interface TailWindow<T> {
  rows: T[]
  start: number
  hiddenCount: number
  hasMore: boolean
}

export function tailWindow<T>(rows: readonly T[], pageSize: number, pages: number): TailWindow<T> {
  const size = Math.floor(pageSize)
  const pageCount = Math.max(1, Math.floor(pages) || 1)
  if (!Number.isFinite(size) || size <= 0 || rows.length <= size * pageCount) {
    return { rows: [...rows], start: 0, hiddenCount: 0, hasMore: false }
  }
  const take = size * pageCount
  const start = rows.length - take
  return { rows: rows.slice(start), start, hiddenCount: start, hasMore: start > 0 }
}
