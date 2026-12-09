export interface DroppedEntry {
  file: File
  dirs: string[]
}

const IGNORED_NAMES = new Set(['.ds_store', 'thumbs.db', 'desktop.ini', '.localized'])

const IGNORED_DIRS = new Set(['__macosx'])

export const MAX_DROP_DEPTH = 16

export function dirKey(dirs: readonly string[]): string {
  return dirs.join('/')
}

export interface ExistingFolder {
  id: string
  name: string
  parent_id: string
}

export function folderIdOf(
  existing: readonly ExistingFolder[],
  dirs: readonly string[],
  baseParentId = '',
): string | null {
  if (dirs.length === 0) return baseParentId || null
  let parent = baseParentId
  let found: string | null = null
  for (const name of dirs) {
    const hit = existing.find(
      (f) => (f.parent_id || '') === parent && f.name === name,
    )
    if (!hit) return null
    parent = hit.id
    found = hit.id
  }
  return found
}

export function isIgnoredDropName(name: string): boolean {
  return IGNORED_NAMES.has(name.trim().toLowerCase())
}

export function isIgnoredDropDir(name: string): boolean {
  return IGNORED_DIRS.has(name.trim().toLowerCase())
}

export function planDrop(
  entries: readonly DroppedEntry[],
  baseDepth = 0,
): { entries: DroppedEntry[]; folders: string[][]; droppedDeep: number } {
  const kept: DroppedEntry[] = []
  let droppedDeep = 0
  for (const entry of entries) {
    if (baseDepth + entry.dirs.length > MAX_DROP_DEPTH) {
      droppedDeep++
      continue
    }
    kept.push(entry)
  }
  return { entries: kept, folders: planFolderCreation(kept), droppedDeep }
}

export async function ensureDropFolders(
  folders: readonly string[][],
  existing: readonly ExistingFolder[],
  create: (
    name: string,
    parentId: string,
  ) => Promise<ExistingFolder | null>,
  baseParentId = '',
): Promise<{ ids: Map<string, string>; failed: string[] }> {
  const known: ExistingFolder[] = [...existing]
  const ids = new Map<string, string>()
  const failed: string[] = []
  const broken = new Set<string>()

  for (const dirs of folders) {
    const key = dirKey(dirs)
    if (broken.has(key)) {
      failed.push(key)
      continue
    }
    const hit = folderIdOf(known, dirs, baseParentId)
    if (hit !== null) {
      ids.set(key, hit)
      continue
    }
    const parentId = dirs.length > 1
      ? ids.get(dirKey(dirs.slice(0, -1)))
      : baseParentId
    if (parentId === undefined) {
      broken.add(key)
      failed.push(key)
      continue
    }
    const created = await create(dirs[dirs.length - 1], parentId)
    if (!created) {
      broken.add(key)
      failed.push(key)
      continue
    }
    known.push(created)
    ids.set(key, created.id)
  }
  return { ids, failed }
}

export function planFolderCreation(entries: readonly DroppedEntry[]): string[][] {
  const seen = new Set<string>()
  const all: string[][] = []
  for (const entry of entries) {
    for (let depth = 1; depth <= entry.dirs.length; depth++) {
      const prefix = entry.dirs.slice(0, depth)
      const key = dirKey(prefix)
      if (seen.has(key)) continue
      seen.add(key)
      all.push(prefix)
    }
  }
  return all.sort((a, b) => a.length - b.length)
}

function readAllEntries(reader: FileSystemDirectoryReader): Promise<FileSystemEntry[]> {
  const out: FileSystemEntry[] = []
  return new Promise((resolve, reject) => {
    const step = () => {
      reader.readEntries((batch) => {
        if (batch.length === 0) {
          resolve(out)
          return
        }
        out.push(...batch)
        step()
      }, reject)
    }
    step()
  })
}

function fileOf(entry: FileSystemFileEntry): Promise<File | null> {
  return new Promise((resolve) => {
    entry.file((f) => resolve(f), () => resolve(null))
  })
}

async function collectDirectory(
  entry: FileSystemDirectoryEntry,
  parent: string[],
  out: DroppedEntry[],
): Promise<void> {
  if (isIgnoredDropDir(entry.name)) return
  const dirs = [...parent, entry.name]
  let children: FileSystemEntry[]
  try {
    children = await readAllEntries(entry.createReader())
  } catch {
    return
  }
  for (const child of children) {
    if (child.isDirectory) {
      await collectDirectory(child as FileSystemDirectoryEntry, dirs, out)
    } else if (child.isFile) {
      const file = await fileOf(child as FileSystemFileEntry)
      if (!file || isIgnoredDropName(file.name)) continue
      out.push({ file, dirs })
    }
  }
}

export async function collectDroppedEntries(dt: DataTransfer): Promise<DroppedEntry[]> {
  const items = dt.items ? Array.from(dt.items) : []
  const roots: Array<FileSystemEntry | null> = items.map((it) =>
    typeof it.webkitGetAsEntry === 'function' ? it.webkitGetAsEntry() : null,
  )

  if (roots.every((r) => r === null)) {
    return Array.from(dt.files || [])
      .filter((f) => !isIgnoredDropName(f.name))
      .map((file) => ({ file, dirs: [] }))
  }

  const out: DroppedEntry[] = []
  for (const root of roots) {
    if (!root) continue
    if (root.isDirectory) {
      await collectDirectory(root as FileSystemDirectoryEntry, [], out)
    } else if (root.isFile) {
      const file = await fileOf(root as FileSystemFileEntry)
      if (!file || isIgnoredDropName(file.name)) continue
      out.push({ file, dirs: [] })
    }
  }
  return out
}

export function dragHasFiles(dt: DataTransfer | null | undefined): boolean {
  if (!dt) return false
  const types = dt.types ? Array.from(dt.types as ArrayLike<string>) : []
  return types.includes('Files')
}

export async function runWithConcurrency<T, R>(
  items: readonly T[],
  limit: number,
  worker: (item: T, index: number) => Promise<R>,
): Promise<Array<{ ok: true; value: R } | { ok: false; error: unknown }>> {
  const results = new Array<{ ok: true; value: R } | { ok: false; error: unknown }>(items.length)
  let cursor = 0
  const width = Math.max(1, Math.min(limit, items.length))
  const run = async () => {
    while (true) {
      const i = cursor++
      if (i >= items.length) return
      try {
        results[i] = { ok: true, value: await worker(items[i], i) }
      } catch (error) {
        results[i] = { ok: false, error }
      }
    }
  }
  await Promise.all(Array.from({ length: width }, run))
  return results
}
