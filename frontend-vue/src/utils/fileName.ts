const TAIL_KEEP = 10

export interface SplitName {
  head: string
  tail: string
}

export function splitFileName(name: string): SplitName {
  const raw = String(name ?? '')
  const dot = raw.lastIndexOf('.')
  const hasExt = dot > 0 && dot < raw.length - 1
  const ext = hasExt ? raw.slice(dot) : ''
  const stem = hasExt ? raw.slice(0, dot) : raw
  if (stem.length <= TAIL_KEEP) return { head: '', tail: raw }
  return {
    head: stem.slice(0, stem.length - TAIL_KEEP),
    tail: stem.slice(stem.length - TAIL_KEEP) + ext,
  }
}

export function fileTypeBadge(name: string): string {
  const raw = String(name ?? '')
  const dot = raw.lastIndexOf('.')
  const ext = dot > 0 && dot < raw.length - 1 ? raw.slice(dot + 1) : ''
  return ext ? ext.slice(0, 4).toUpperCase() : 'FILE'
}
