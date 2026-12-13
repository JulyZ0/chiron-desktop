export const UNKNOWN = '—'

function isNum(v: unknown): v is number {
  return typeof v === 'number' && Number.isFinite(v)
}

export function fmtNum(v: number | null | undefined, digits = 0): string {
  if (!isNum(v)) return UNKNOWN
  return v.toLocaleString(undefined, {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  })
}

export function fmtPct(v: number | null | undefined, digits = 1): string {
  return isNum(v) ? `${fmtNum(v, digits)}%` : UNKNOWN
}

export function fmtMs(v: number | null | undefined): string {
  return isNum(v) ? `${fmtNum(v, v >= 100 ? 0 : 1)} ms` : UNKNOWN
}

export function fmtMB(v: number | null | undefined): string {
  if (!isNum(v)) return UNKNOWN
  return v >= 1024 ? `${fmtNum(v / 1024, 2)} GB` : `${fmtNum(v, 1)} MB`
}

export function fmtBytes(v: number | null | undefined): string {
  if (!isNum(v)) return UNKNOWN
  if (v >= 1024 * 1024) return `${fmtNum(v / (1024 * 1024), 2)} MB`
  if (v >= 1024) return `${fmtNum(v / 1024, 1)} KB`
  return `${fmtNum(v)} B`
}

export function fmtDuration(seconds: number | null | undefined): string {
  if (!isNum(seconds)) return UNKNOWN
  const s = Math.max(0, Math.round(seconds))
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  if (m > 0) return `${m}m ${s % 60}s`
  return `${s}s`
}

export function fmtTTL(ms: number | null | undefined): string {
  if (!isNum(ms)) return UNKNOWN
  return fmtDuration(ms / 1000)
}

export function fmtDateTime(iso: string | null | undefined): string {
  if (!iso) return UNKNOWN
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleTimeString()
}

export function seriesOf(values: Array<number | null | undefined>): number[] {
  return values.filter(isNum)
}
