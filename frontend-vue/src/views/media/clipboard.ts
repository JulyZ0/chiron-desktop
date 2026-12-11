export interface ClipboardPayload {
  mode: 'copy' | 'cut'
  ids: string[]
  fromParentId: string
}

export const EMPTY_CLIPBOARD: ClipboardPayload = { mode: 'copy', ids: [], fromParentId: '' }

export function clipboardStorageKey(tenantId: string, userId: string): string {
  return `chiron.media.clipboard:${tenantId || '-'}:${userId || '-'}`
}

export function serializeClipboard(payload: ClipboardPayload): string {
  return JSON.stringify({ mode: payload.mode, ids: payload.ids, fromParentId: payload.fromParentId })
}

export function parseClipboard(raw: string | null | undefined): ClipboardPayload {
  if (!raw) return EMPTY_CLIPBOARD
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return EMPTY_CLIPBOARD
  }
  if (!parsed || typeof parsed !== 'object') return EMPTY_CLIPBOARD
  const obj = parsed as Record<string, unknown>
  const mode = obj.mode === 'cut' ? 'cut' : obj.mode === 'copy' ? 'copy' : null
  const fromParentId = typeof obj.fromParentId === 'string' ? obj.fromParentId : null
  const ids = Array.isArray(obj.ids)
    ? obj.ids.filter((v): v is string => typeof v === 'string' && v !== '')
    : null
  if (!mode || fromParentId === null || ids === null || ids.length === 0) {
    return EMPTY_CLIPBOARD
  }
  return { mode, ids, fromParentId }
}

export function pruneClipboard(
  payload: ClipboardPayload,
  aliveIds: ReadonlySet<string>,
): ClipboardPayload {
  const alive = payload.ids.filter((id) => aliveIds.has(id))
  if (alive.length === payload.ids.length) return payload
  if (alive.length === 0) return EMPTY_CLIPBOARD
  return { ...payload, ids: alive }
}

export function uniqueName(name: string, taken: ReadonlySet<string>): string {
  if (!taken.has(name)) return name

  const { stem, ext } = splitExt(name)
  for (let n = 2; n < 10_000; n += 1) {
    const candidate = `${stem} (${n})${ext}`
    if (!taken.has(candidate)) return candidate
  }
  return `${stem} (${Date.now()})${ext}`
}

export function splitExt(name: string): { stem: string; ext: string } {
  const dot = name.lastIndexOf('.')
  if (dot <= 0 || dot === name.length - 1) return { stem: name, ext: '' }
  return { stem: name.slice(0, dot), ext: name.slice(dot) }
}

export type ConflictChoice = 'replace' | 'skip' | 'keep-both'

export interface Conflict {
  id: string
  name: string
}

export interface PastePlanItem {
  id: string
  sourceName: string
  choice: ConflictChoice
  finalName: string
}

export function pasteBlockedReason(
  payload: ClipboardPayload,
  targetParentId: string,
): 'empty' | 'same-directory' | null {
  if (payload.ids.length === 0) return 'empty'
  if (payload.mode === 'cut' && payload.fromParentId === targetParentId) return 'same-directory'
  return null
}
