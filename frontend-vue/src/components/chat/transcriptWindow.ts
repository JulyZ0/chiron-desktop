export interface RowExtent {
  key: string
  size: number
}

export interface WindowGeometry {
  offsets: number[]
  total: number
}

export interface WindowRange {
  start: number
  end: number
  tailStart: number
  tailEnd: number
}

export interface RenderSegment {
  start: number
  end: number
}

export interface WindowOptions {
  overscanPx?: number
  residentTail?: number
  residentTailStart?: number
  residentMaxRows?: number
}

export function estimateRowSize(kind: string): number {
  switch (kind) {
    case 'date_divider':
      return 36
    case 'turn_stats':
      return 28
    case 'turn_header':
    case 'tool_group_header':
      return 32
    case 'tool_call':
      return 56
    case 'tool_result':
      return 72
    case 'reasoning':
      return 80
    default:
      return 96
  }
}

export function applyMeasurements(
  rows: readonly { key: string; kind: string }[],
  sizes: ReadonlyMap<string, number>,
): RowExtent[] {
  return rows.map(r => {
    const measured = sizes.get(r.key)
    return { key: r.key, size: measured ?? estimateRowSize(r.kind) }
  })
}

export function buildGeometry(rows: readonly RowExtent[]): WindowGeometry {
  const offsets = new Array<number>(rows.length + 1)
  let y = 0
  for (let i = 0; i < rows.length; i++) {
    offsets[i] = y
    y += Math.max(0, rows[i].size)
  }
  offsets[rows.length] = y
  return { offsets, total: y }
}

function firstRowBelow(geo: WindowGeometry, rowCount: number, y: number): number {
  let lo = 0
  let hi = rowCount
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (geo.offsets[mid + 1] > y) hi = mid
    else lo = mid + 1
  }
  return lo
}

function firstRowAtOrBelow(geo: WindowGeometry, rowCount: number, y: number): number {
  let lo = 0
  let hi = rowCount
  while (lo < hi) {
    const mid = (lo + hi) >> 1
    if (geo.offsets[mid] >= y) hi = mid
    else lo = mid + 1
  }
  return lo
}

export function computeWindowRange(
  geo: WindowGeometry,
  rowCount: number,
  scrollTop: number,
  viewportHeight: number,
  opts: WindowOptions = {},
): WindowRange {
  if (rowCount <= 0) return { start: 0, end: 0, tailStart: 0, tailEnd: 0 }

  const overscan = Math.max(0, opts.overscanPx ?? 400)
  const byRows = rowCount - Math.max(0, Math.min(opts.residentTail ?? 0, rowCount))
  const byCap = opts.residentMaxRows ? rowCount - Math.max(0, opts.residentMaxRows) : 0
  const tailStart = Math.max(0, Math.min(rowCount, Math.max(opts.residentTailStart ?? byRows, byCap)))

  const from = Math.max(0, scrollTop - overscan)
  const to = scrollTop + Math.max(0, viewportHeight) + overscan

  const start = firstRowBelow(geo, rowCount, from)
  let end = firstRowAtOrBelow(geo, rowCount, to)
  if (end <= start) end = Math.min(rowCount, start + 1)

  const tailEnd = rowCount

  return { start, end, tailStart, tailEnd }
}

export function toSegments(range: WindowRange): RenderSegment[] {
  const raw = [
    { start: range.start, end: range.end },
    { start: range.tailStart, end: range.tailEnd },
  ]
    .filter(s => s.end > s.start)
    .sort((a, b) => a.start - b.start)

  const segs: RenderSegment[] = []
  for (const s of raw) {
    const last = segs[segs.length - 1]
    if (last && s.start <= last.end) last.end = Math.max(last.end, s.end)
    else segs.push({ ...s })
  }
  return segs
}

export function rangeRowCount(range: WindowRange): number {
  return (range.end - range.start) + Math.max(0, range.tailEnd - range.tailStart)
}

export function coversViewport(
  geo: WindowGeometry,
  range: WindowRange,
  scrollTop: number,
  viewportHeight: number,
): boolean {
  if (range.end <= range.start) return true
  const top = geo.offsets[range.start] ?? 0
  const bottom = geo.offsets[range.end] ?? geo.total
  return top <= scrollTop + 1 && bottom >= scrollTop + Math.max(0, viewportHeight) - 1
}

export function keysInRange(keys: readonly string[], range: WindowRange): string[] {
  const out: string[] = []
  for (const seg of toSegments(range)) out.push(...keys.slice(seg.start, seg.end))
  return out
}
