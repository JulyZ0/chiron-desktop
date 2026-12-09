export interface RowRect {
  key: string
  top: number
  bottom: number
}

export interface CapturedAnchor {
  key: string
  delta: number
}

export function captureAnchor(rows: RowRect[], tolerance = 1): CapturedAnchor | null {
  for (const r of rows) {
    if (r.bottom > tolerance) return { key: r.key, delta: r.top }
  }
  return null
}

export function resolveRestoreOffset(
  anchor: CapturedAnchor,
  rows: RowRect[],
  currentScrollTop: number,
): number | null {
  const row = rows.find(r => r.key === anchor.key)
  if (!row) return null
  const shift = row.top - anchor.delta
  if (Math.abs(shift) <= 1) return null
  return currentScrollTop + shift
}
