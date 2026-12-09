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

export function detectConflicts(
  sources: readonly { id: string; name: string }[],
  existingNames: ReadonlySet<string>,
): Conflict[] {
  return sources
    .filter((s) => existingNames.has(s.name))
    .map((s) => ({ id: s.id, name: s.name }))
}

export interface PastePlanItem {
  id: string
  sourceName: string
  choice: ConflictChoice
  finalName: string
}

export function planPaste(
  sources: readonly { id: string; name: string }[],
  existingNames: ReadonlySet<string>,
  choices: ReadonlyMap<string, ConflictChoice>,
): PastePlanItem[] {
  const taken = new Set(existingNames)
  const plan: PastePlanItem[] = []

  for (const source of sources) {
    const conflicted = existingNames.has(source.name)
    const choice: ConflictChoice = conflicted ? (choices.get(source.id) ?? 'skip') : 'replace'

    if (choice === 'skip') {
      continue
    }
    if (choice === 'keep-both') {
      const finalName = uniqueName(source.name, taken)
      taken.add(finalName)
      plan.push({ id: source.id, sourceName: source.name, choice, finalName })
      continue
    }
    plan.push({ id: source.id, sourceName: source.name, choice, finalName: source.name })
  }
  return plan
}

export function pasteBlockedReason(
  payload: ClipboardPayload,
  targetParentId: string,
): 'empty' | 'same-directory' | null {
  if (payload.ids.length === 0) return 'empty'
  if (payload.mode === 'cut' && payload.fromParentId === targetParentId) return 'same-directory'
  return null
}
