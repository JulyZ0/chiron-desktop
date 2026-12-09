import type { FoldKey } from './transcriptProjection'

const STORAGE_KEY = 'chiron:transcript-folds:v1'
const MAX_FOLDS_PER_SESSION = 100

type SessionFolds = Record<string, boolean>
type FoldStore = Record<string, SessionFolds>

function storage(): Storage | null {
  try {
    return typeof localStorage === 'undefined' ? null : localStorage
  } catch {
    return null
  }
}

function readStore(): FoldStore {
  const target = storage()
  if (!target) return {}
  try {
    const raw = target.getItem(STORAGE_KEY)
    if (!raw) return {}
    const parsed: unknown = JSON.parse(raw)
    return parsed && typeof parsed === 'object' ? (parsed as FoldStore) : {}
  } catch {
    return {}
  }
}

function writeStore(store: FoldStore): void {
  const target = storage()
  if (!target) return
  try {
    target.setItem(STORAGE_KEY, JSON.stringify(store))
  } catch {
  }
}

export function readFolds(sessionKey: string): Map<FoldKey, boolean> {
  const folds = new Map<FoldKey, boolean>()
  const per = readStore()[sessionKey]
  if (!per) return folds
  for (const [key, open] of Object.entries(per)) folds.set(key, open === true)
  return folds
}

export function writeFold(sessionKey: string, fold: FoldKey, open: boolean): void {
  const store = readStore()
  const per: SessionFolds = { ...(store[sessionKey] ?? {}) }
  delete per[fold]
  per[fold] = open
  const keys = Object.keys(per)
  if (keys.length > MAX_FOLDS_PER_SESSION) {
    for (const stale of keys.slice(0, keys.length - MAX_FOLDS_PER_SESSION)) delete per[stale]
  }
  store[sessionKey] = per
  writeStore(store)
}

export function replaceFolds(sessionKey: string, folds: ReadonlyMap<FoldKey, boolean>): void {
  const per: SessionFolds = {}
  for (const [key, open] of folds) per[key] = open
  const store = readStore()
  store[sessionKey] = per
  writeStore(store)
}

export function clearFolds(sessionKey: string): void {
  const store = readStore()
  delete store[sessionKey]
  writeStore(store)
}
